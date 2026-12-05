package mcpeco

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/vault"
)

const MemoStackFrontendURL = "https://notestephen.vercel.app"

var (
	sensitiveTagSet = map[string]bool{
		"secret": true, "private": true, "password": true, "matkhau": true,
		"credential": true, "credentials": true, "token": true, "key": true,
		"pin": true, "bao-mat": true, "baomat": true, "nhay-cam": true,
	}
	sensitiveKeyRegex = regexp.MustCompile(`(?i)\b(password|passwd|pwd|mật khẩu|mat khau|secret|api[_-]?key|access[_-]?token|refresh[_-]?token|private[_-]?key|pin|otp|cvv|cccd|seed phrase)\b`)
	secretTokenRegex  = regexp.MustCompile(`(GOCSPX-[A-Za-z0-9_-]{8,}|ghp_[A-Za-z0-9]{12,}|gho_[A-Za-z0-9]{12,}|ATATT3[A-Za-z0-9_=:-]{12,}|sk-[A-Za-z0-9]{16,}|-----BEGIN [A-Z ]*PRIVATE KEY-----)`)
)

// MemoNote represents a normalized note returned by MemoStack.
type MemoNote struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Content    string   `json:"content"`
	Tags       []string `json:"tags,omitempty"`
	Folder     string   `json:"folder,omitempty"`
	UpdatedAt  string   `json:"updated_at,omitempty"`
	WebURL     string   `json:"web_url"`
	HasSecrets bool     `json:"has_secrets,omitempty"`
}

// MaskSensitiveMemo redacts passwords, tokens, API keys, and notes tagged as sensitive BEFORE returning to LLM/Discord.
func MaskSensitiveMemo(title, content string, tags []string) (string, bool) {
	lowerTitle := strings.ToLower(title)
	for _, t := range tags {
		if sensitiveTagSet[strings.ToLower(strings.TrimSpace(t))] {
			return fmt.Sprintf("[DỮ LIỆU NHẠY CẢM ĐÃ ẨN - Vui lòng đăng nhập MemoStack để xem: %s]", MemoStackFrontendURL), true
		}
	}
	if strings.Contains(lowerTitle, "mật khẩu") || strings.Contains(lowerTitle, "mat khau") ||
		strings.Contains(lowerTitle, "password") || strings.Contains(lowerTitle, "secret") ||
		strings.Contains(lowerTitle, "credential") || strings.Contains(lowerTitle, "tài khoản") && strings.Contains(lowerTitle, "key") {
		return fmt.Sprintf("[GHI CHÚ NHẠY CẢM ĐÃ ẨN - Vui lòng đăng nhập MemoStack để xem: %s]", MemoStackFrontendURL), true
	}

	lines := strings.Split(content, "\n")
	hadSecrets := false
	for i, line := range lines {
		if secretTokenRegex.MatchString(line) || sensitiveKeyRegex.MatchString(line) {
			hadSecrets = true
			if idx := strings.IndexAny(line, ":="); idx >= 0 {
				lines[i] = strings.TrimSpace(line[:idx+1]) + " [ĐÃ ẨN - XEM TRÊN MEMOSTACK]"
			} else {
				lines[i] = "[DÒNG NHẠY CẢM ĐÃ ẨN - XEM TRÊN MEMOSTACK]"
			}
		}
	}
	masked := strings.Join(lines, "\n")
	if hadSecrets {
		masked += fmt.Sprintf("\nLink mở MemoStack (cần đăng nhập): %s", MemoStackFrontendURL)
	}
	return masked, hadSecrets
}

// MemoClient communicates with MemoStack backend via loopback HTTP and caches JWTs per alias.
type MemoClient struct {
	vault  *vault.Vault
	http   *http.Client
	mu     sync.Mutex
	tokens map[string]cachedJWT
}

type cachedJWT struct {
	token   string
	baseURL string
	expires time.Time
}

// NewMemoClient constructs a MemoStack client backed by the encrypted Vault.
func NewMemoClient(v *vault.Vault) *MemoClient {
	return &MemoClient{
		vault:  v,
		http:   &http.Client{Timeout: 15 * time.Second},
		tokens: make(map[string]cachedJWT),
	}
}

// Authenticate verifies credentials directly against baseURL and returns a JWT token.
func (c *MemoClient) Authenticate(ctx context.Context, baseURL, email, password string) (string, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = "http://127.0.0.1:8088"
	}
	body, _ := json.Marshal(map[string]string{
		"email":    strings.TrimSpace(email),
		"password": password,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/auth/login", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("memostack login request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("memostack login HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	tok := extractTokenFromJSON(raw)
	if tok == "" {
		return "", errors.New("memostack login succeeded but no JWT token found in response")
	}
	return tok, nil
}

func (c *MemoClient) authFor(ctx context.Context, accountSelector string) (token string, baseURL string, alias string, err error) {
	acc, err := c.vault.GetMemoAccount(accountSelector)
	if err != nil {
		return "", "", "", fmt.Errorf("chưa kết nối tài khoản MemoStack (dùng lệnh /memo-connect): %w", err)
	}
	c.mu.Lock()
	cached, ok := c.tokens[acc.Alias]
	c.mu.Unlock()
	if ok && time.Now().Before(cached.expires) {
		return cached.token, cached.baseURL, acc.Alias, nil
	}
	tok, err := c.Authenticate(ctx, acc.BaseURL, acc.Email, acc.Password)
	if err != nil {
		return "", "", "", err
	}
	c.mu.Lock()
	c.tokens[acc.Alias] = cachedJWT{token: tok, baseURL: acc.BaseURL, expires: time.Now().Add(12 * time.Minute)}
	c.mu.Unlock()
	return tok, acc.BaseURL, acc.Alias, nil
}

func (c *MemoClient) doJSON(ctx context.Context, accountSelector, method, path string, reqBody any) ([]byte, string, error) {
	tok, baseURL, alias, err := c.authFor(ctx, accountSelector)
	if err != nil {
		return nil, "", err
	}
	var bodyReader io.Reader
	if reqBody != nil {
		b, _ := json.Marshal(reqBody)
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, bodyReader)
	if err != nil {
		return nil, alias, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, alias, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if resp.StatusCode == http.StatusUnauthorized {
		c.mu.Lock()
		delete(c.tokens, alias)
		c.mu.Unlock()
	}
	if resp.StatusCode >= 300 {
		return nil, alias, fmt.Errorf("memostack %s %s HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return raw, alias, nil
}

// ListNotes retrieves recent or keyword-matched notes with automatic secret masking.
func (c *MemoClient) ListNotes(ctx context.Context, account, query, tag string, limit int) ([]MemoNote, string, error) {
	if limit <= 0 || limit > 30 {
		limit = 10
	}
	q := url.Values{}
	q.Set("limit", fmt.Sprintf("%d", limit))
	if strings.TrimSpace(query) != "" {
		q.Set("search", strings.TrimSpace(query))
	}
	if strings.TrimSpace(tag) != "" {
		q.Set("tag", strings.TrimSpace(tag))
	}
	raw, alias, err := c.doJSON(ctx, account, http.MethodGet, "/api/notes?"+q.Encode(), nil)
	if err != nil {
		return nil, alias, err
	}
	notes := parseMemoNoteList(raw)
	for i := range notes {
		notes[i].Content, notes[i].HasSecrets = MaskSensitiveMemo(notes[i].Title, notes[i].Content, notes[i].Tags)
		if len([]rune(notes[i].Content)) > 220 {
			notes[i].Content = string([]rune(notes[i].Content)[:220]) + "..."
		}
	}
	return notes, alias, nil
}

// SearchSemantic queries MemoStack's semantic search endpoint first, falling back to keyword list search.
func (c *MemoClient) SearchNotes(ctx context.Context, account, query, mode string, limit int) ([]MemoNote, string, error) {
	if limit <= 0 || limit > 20 {
		limit = 8
	}
	if strings.EqualFold(strings.TrimSpace(mode), "semantic") {
		raw, alias, err := c.doJSON(ctx, account, http.MethodPost, "/api/ai/search", map[string]any{
			"query": query,
			"limit": limit,
		})
		if err == nil {
			notes := parseMemoNoteList(raw)
			for i := range notes {
				notes[i].Content, notes[i].HasSecrets = MaskSensitiveMemo(notes[i].Title, notes[i].Content, notes[i].Tags)
			}
			return notes, alias, nil
		}
	}
	return c.ListNotes(ctx, account, query, "", limit)
}

// GetNote fetches a single note by ID with full content (sensitive data redacted).
func (c *MemoClient) GetNote(ctx context.Context, account, noteID string) (MemoNote, string, error) {
	raw, alias, err := c.doJSON(ctx, account, http.MethodGet, "/api/notes/"+url.PathEscape(strings.TrimSpace(noteID)), nil)
	if err != nil {
		return MemoNote{}, alias, err
	}
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		return MemoNote{}, alias, err
	}
	node := env
	if d, ok := env["data"].(map[string]any); ok {
		node = d
	} else if n, ok := env["note"].(map[string]any); ok {
		node = n
	}
	note := mapToMemoNote(node)
	note.Content, note.HasSecrets = MaskSensitiveMemo(note.Title, note.Content, note.Tags)
	return note, alias, nil
}

// CreateNote creates a new note in MemoStack and returns normalized masked note metadata.
func (c *MemoClient) CreateNote(ctx context.Context, account, title, content string, tags []string) (MemoNote, string, error) {
	payload := map[string]any{
		"title":   strings.TrimSpace(title),
		"content": content,
	}
	if len(tags) > 0 {
		payload["tags"] = tags
	}
	raw, alias, err := c.doJSON(ctx, account, http.MethodPost, "/api/notes", payload)
	if err != nil {
		return MemoNote{}, alias, err
	}
	var env map[string]any
	_ = json.Unmarshal(raw, &env)
	node := env
	if d, ok := env["data"].(map[string]any); ok {
		node = d
	}
	note := mapToMemoNote(node)
	note.Content, note.HasSecrets = MaskSensitiveMemo(note.Title, note.Content, note.Tags)
	return note, alias, nil
}

func extractTokenFromJSON(raw []byte) string {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	for _, k := range []string{"token", "accessToken", "access_token", "jwt"} {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	if data, ok := m["data"].(map[string]any); ok {
		for _, k := range []string{"token", "accessToken", "access_token", "jwt"} {
			if s, ok := data[k].(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

func parseMemoNoteList(raw []byte) []MemoNote {
	var env any
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil
	}
	var arr []any
	switch x := env.(type) {
	case []any:
		arr = x
	case map[string]any:
		if a, ok := x["data"].([]any); ok {
			arr = a
		} else if a, ok := x["notes"].([]any); ok {
			arr = a
		} else if dm, ok := x["data"].(map[string]any); ok {
			if a, ok := dm["notes"].([]any); ok {
				arr = a
			} else if a, ok := dm["items"].([]any); ok {
				arr = a
			} else if a, ok := dm["results"].([]any); ok {
				arr = a
			}
		}
	}
	out := make([]MemoNote, 0, len(arr))
	for _, item := range arr {
		if mp, ok := item.(map[string]any); ok {
			// semantic search sometimes returns {note: {...}, score: ...}
			if inner, ok := mp["note"].(map[string]any); ok {
				mp = inner
			}
			out = append(out, mapToMemoNote(mp))
		}
	}
	return out
}

func mapToMemoNote(m map[string]any) MemoNote {
	id, _ := m["_id"].(string)
	if id == "" {
		id, _ = m["id"].(string)
	}
	title, _ := m["title"].(string)
	content, _ := m["content"].(string)
	updatedAt, _ := m["updatedAt"].(string)
	if updatedAt == "" {
		updatedAt, _ = m["updated_at"].(string)
	}
	var tags []string
	if rawTags, ok := m["tags"].([]any); ok {
		for _, t := range rawTags {
			if ts, ok := t.(string); ok && ts != "" {
				tags = append(tags, ts)
			}
		}
	}
	var folder string
	if fm, ok := m["folderId"].(map[string]any); ok {
		folder, _ = fm["name"].(string)
	}
	webURL := MemoStackFrontendURL
	if id != "" {
		webURL = fmt.Sprintf("%s/notes/%s", MemoStackFrontendURL, id)
	}
	return MemoNote{
		ID:        id,
		Title:     title,
		Content:   content,
		Tags:      tags,
		Folder:    folder,
		UpdatedAt: updatedAt,
		WebURL:    webURL,
	}
}
