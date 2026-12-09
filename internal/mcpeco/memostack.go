package mcpeco

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/tranducanh3103/harness-agent/internal/pkg/httputil"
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
	secretTokenRegex  = regexp.MustCompile(`(GOCSPX-[A-Za-z0-9_-]{8,}|ghp_[A-Za-z0-9]{12,}|gho_[A-Za-z0-9]{12,}|github_pat_[A-Za-z0-9_]{12,}|glpat-[A-Za-z0-9_-]{12,}|gsk_[A-Za-z0-9_-]{12,}|AIza[A-Za-z0-9_-]{20,}|ATATT3[A-Za-z0-9_=:-]{12,}|sk-[A-Za-z0-9_-]{16,}|Bearer [A-Za-z0-9._-]{16,}|-----BEGIN [A-Z ]*PRIVATE KEY-----)`)
	memoHexColorRegex = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
	memoObjectIDRegex = regexp.MustCompile(`^[0-9a-fA-F]{24}$`)
)

// MemoNote represents a normalized note returned by MemoStack.
type MemoNote struct {
	ID               string   `json:"id"`
	Title            string   `json:"title"`
	Content          string   `json:"content"`
	ContentTruncated bool     `json:"content_truncated,omitempty"`
	Tags             []string `json:"tags,omitempty"`
	Folder           string   `json:"folder,omitempty"`
	FolderID         string   `json:"folder_id,omitempty"`
	Color            string   `json:"color,omitempty"`
	IsPinned         bool     `json:"is_pinned,omitempty"`
	IsArchived       bool     `json:"is_archived,omitempty"`
	UpdatedAt        string   `json:"updated_at,omitempty"`
	WebURL           string   `json:"web_url"`
	HasSecrets       bool     `json:"has_secrets,omitempty"`
}

// MemoListOptions controls optional filters for listing MemoStack notes.
type MemoListOptions struct {
	Query      string
	Tag        string
	FolderID   string
	IsArchived *bool
	IsDeleted  *bool
	Limit      int
}

// MemoNoteWriteOptions captures optional note fields for create/update operations.
type MemoNoteWriteOptions struct {
	Title       string
	Content     string
	AllowShrink bool
	Tags        []string
	FolderID    string
	ClearFolder bool
	Color       string
	ClearColor  bool
	IsPinned    *bool
	IsArchived  *bool
}

// MemoFolder represents a MemoStack folder/category.
type MemoFolder struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Color      string `json:"color,omitempty"`
	Icon       string `json:"icon,omitempty"`
	NotesCount int    `json:"notes_count,omitempty"`
	Order      int    `json:"order,omitempty"`
	UpdatedAt  string `json:"updated_at,omitempty"`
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
		http:   httputil.NewLowMemClient(15 * time.Second),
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

// MemoStackUser describes a MemoStack user found in MongoDB.
type MemoStackUser struct {
	Found     bool   `json:"found"`
	ID        string `json:"id"`
	Email     string `json:"email"`
	Username  string `json:"username"`
	Status    string `json:"status"`
	HasGoogle bool   `json:"has_google"`
}

// ReadEnvFileValue reads KEY=VALUE from a dotenv file safely.
func ReadEnvFileValue(envFile, key string) (string, error) {
	raw, err := os.ReadFile(envFile)
	if err != nil {
		return "", fmt.Errorf("read env file %s: %w", envFile, err)
	}
	prefix := key + "="
	for _, line := range strings.Split(string(raw), "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		if strings.HasPrefix(s, prefix) {
			val := strings.TrimSpace(strings.TrimPrefix(s, prefix))
			val = strings.Trim(val, `"'`)
			if val != "" {
				return val, nil
			}
		}
	}
	return "", fmt.Errorf("%s not found in %s", key, envFile)
}

// SignMemoStackJWT creates a standard HS256 JWT matching MemoStack's jwt.sign({ id }, jwtSecret).
func SignMemoStackJWT(userID, jwtSecret string, ttl time.Duration) (string, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" || jwtSecret == "" {
		return "", errors.New("user_id and jwt_secret are required")
	}
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	now := time.Now().Unix()
	headerB, _ := json.Marshal(map[string]string{"alg": "HS256", "typ": "JWT"})
	payloadB, _ := json.Marshal(map[string]any{"id": userID, "iat": now, "exp": now + int64(ttl.Seconds())})
	unsigned := base64.RawURLEncoding.EncodeToString(headerB) + "." + base64.RawURLEncoding.EncodeToString(payloadB)
	mac := hmac.New(sha256.New, []byte(jwtSecret))
	mac.Write([]byte(unsigned))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return unsigned + "." + sig, nil
}

// LookupMemoStackUserByEmail queries MemoStack MongoDB inside memostack-api container without password.
func LookupMemoStackUserByEmail(ctx context.Context, email string) (MemoStackUser, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" || !strings.Contains(email, "@") {
		return MemoStackUser{}, errors.New("email hợp lệ là bắt buộc")
	}
	script := `const mongoose=require("mongoose");const User=require("./src/models/User");mongoose.connect(process.env.MONGO_URI).then(async()=>{const e=(process.argv[1]||"").trim().toLowerCase();const u=await User.findOne({email:e},{email:1,username:1,status:1,googleId:1}).lean();if(!u){console.log(JSON.stringify({found:false}));process.exit(0);}console.log(JSON.stringify({found:true,id:String(u._id),email:u.email,username:u.username||"",status:u.status||"",has_google:Boolean(u.googleId)}));process.exit(0);}).catch(err=>{console.error(err.message);process.exit(1);});`
	cmdCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cmdCtx, "docker", "exec", "memostack-api", "node", "-e", script, email).CombinedOutput()
	if err != nil {
		return MemoStackUser{}, fmt.Errorf("tra cứu MemoStack DB thất bại: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	var u MemoStackUser
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "{") {
			if err := json.Unmarshal([]byte(line), &u); err == nil {
				return u, nil
			}
		}
	}
	return MemoStackUser{}, fmt.Errorf("không đọc được phản hồi từ MemoStack DB: %s", strings.TrimSpace(string(out)))
}

// VerifyTokenMe calls GET /api/auth/me with token to verify MemoStack accepts it live.
func VerifyTokenMe(ctx context.Context, baseURL, token string) (string, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = "http://127.0.0.1:8088"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/auth/me", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := httputil.NewLowMemClient(10 * time.Second).Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("memostack /api/auth/me HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return strings.TrimSpace(string(raw)), nil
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
	var tok string
	if acc.AuthMode == "local_jwt" || (acc.Password == "" && acc.UserID != "") {
		envFile := strings.TrimSpace(os.Getenv("MEMOSTACK_ENV_FILE"))
		if envFile == "" {
			envFile = "/home/stephen/memostack/.env"
		}
		jwtSecret, err := ReadEnvFileValue(envFile, "JWT_SECRET")
		if err != nil {
			return "", "", "", err
		}
		tok, err = SignMemoStackJWT(acc.UserID, jwtSecret, 20*time.Minute)
		if err != nil {
			return "", "", "", err
		}
	} else {
		tok, err = c.Authenticate(ctx, acc.BaseURL, acc.Email, acc.Password)
		if err != nil {
			return "", "", "", err
		}
	}
	c.mu.Lock()
	c.tokens[acc.Alias] = cachedJWT{token: tok, baseURL: acc.BaseURL, expires: time.Now().Add(12 * time.Minute)}
	c.mu.Unlock()
	return tok, acc.BaseURL, acc.Alias, nil
}

func (c *MemoClient) doJSON(ctx context.Context, accountSelector, method, path string, reqBody any) ([]byte, string, error) {
	var bodyBytes []byte
	if reqBody != nil {
		var err error
		bodyBytes, err = json.Marshal(reqBody)
		if err != nil {
			return nil, "", fmt.Errorf("marshal memostack request: %w", err)
		}
	}

	for attempt := 0; attempt < 2; attempt++ {
		tok, baseURL, alias, err := c.authFor(ctx, accountSelector)
		if err != nil {
			return nil, "", err
		}
		var bodyReader io.Reader
		if bodyBytes != nil {
			bodyReader = bytes.NewReader(bodyBytes)
		}
		req, err := http.NewRequestWithContext(ctx, method, baseURL+path, bodyReader)
		if err != nil {
			return nil, alias, err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		if bodyBytes != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, alias, err
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, alias, fmt.Errorf("read memostack %s %s response: %w", method, path, readErr)
		}
		if resp.StatusCode == http.StatusUnauthorized {
			c.mu.Lock()
			delete(c.tokens, alias)
			c.mu.Unlock()
			if attempt == 0 {
				continue
			}
		}
		if resp.StatusCode >= 300 {
			return nil, alias, fmt.Errorf("memostack %s %s HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(raw)))
		}
		return raw, alias, nil
	}
	return nil, "", fmt.Errorf("memostack %s %s exceeded retry attempts", method, path)
}

// ListNotes retrieves recent or keyword-matched notes with automatic secret masking.
func (c *MemoClient) ListNotes(ctx context.Context, account, query, tag string, limit int) ([]MemoNote, string, error) {
	return c.ListNotesWithOptions(ctx, account, MemoListOptions{
		Query: query,
		Tag:   tag,
		Limit: limit,
	})
}

// ListNotesWithOptions retrieves notes with folder, archive, or trash filters and automatic secret masking.
func (c *MemoClient) ListNotesWithOptions(ctx context.Context, account string, opts MemoListOptions) ([]MemoNote, string, error) {
	limit := opts.Limit
	if limit <= 0 || limit > 30 {
		limit = 10
	}
	q := url.Values{}
	q.Set("limit", fmt.Sprintf("%d", limit))
	if strings.TrimSpace(opts.Query) != "" {
		q.Set("search", strings.TrimSpace(opts.Query))
	}
	if strings.TrimSpace(opts.Tag) != "" {
		q.Set("tag", strings.TrimSpace(opts.Tag))
	}
	if strings.TrimSpace(opts.FolderID) != "" {
		resolvedFolderID, err := c.resolveFolderID(ctx, account, opts.FolderID)
		if err != nil {
			return nil, "", err
		}
		q.Set("folderId", resolvedFolderID)
	}
	if opts.IsArchived != nil {
		q.Set("isArchived", fmt.Sprintf("%t", *opts.IsArchived))
	}
	if opts.IsDeleted != nil {
		q.Set("isDeleted", fmt.Sprintf("%t", *opts.IsDeleted))
	}
	raw, alias, err := c.doJSON(ctx, account, http.MethodGet, "/api/notes?"+q.Encode(), nil)
	if err != nil {
		return nil, alias, err
	}
	notes := parseMemoNoteList(raw)
	for i := range notes {
		notes[i].Content, notes[i].HasSecrets = MaskSensitiveMemo(notes[i].Title, notes[i].Content, notes[i].Tags)
		if r := []rune(notes[i].Content); len(r) > 220 {
			notes[i].Content = string(r[:220]) + "..."
			notes[i].ContentTruncated = true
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
			parsed := parseMemoNoteList(raw)
			notes := make([]MemoNote, 0, len(parsed))
			for _, n := range parsed {
				if strings.TrimSpace(n.ID) == "" && strings.TrimSpace(n.Title) == "" {
					continue
				}
				n.Content, n.HasSecrets = MaskSensitiveMemo(n.Title, n.Content, n.Tags)
				if r := []rune(n.Content); len(r) > 600 {
					n.Content = string(r[:600]) + "..."
					n.ContentTruncated = true
				}
				notes = append(notes, n)
			}
			if len(notes) > 0 {
				return notes, alias, nil
			}
		}
	}
	return c.ListNotes(ctx, account, query, "", limit)
}

// GetNote fetches a single note by ID with full content (sensitive data redacted).
func (c *MemoClient) GetNote(ctx context.Context, account, noteID string) (MemoNote, string, error) {
	id := strings.TrimSpace(noteID)
	if id == "" {
		return MemoNote{}, "", errors.New("note_id is required")
	}
	raw, alias, err := c.doJSON(ctx, account, http.MethodGet, "/api/notes/"+url.PathEscape(id), nil)
	if err != nil {
		return MemoNote{}, alias, err
	}
	note, err := parseMemoSingleNote(raw)
	if err != nil {
		return MemoNote{}, alias, err
	}
	return note, alias, nil
}

// CreateNote creates a new note in MemoStack and returns normalized masked note metadata.
func (c *MemoClient) CreateNote(ctx context.Context, account, title, content string, tags []string) (MemoNote, string, error) {
	return c.CreateNoteWithOptions(ctx, account, MemoNoteWriteOptions{
		Title:   title,
		Content: content,
		Tags:    tags,
	})
}

// CreateNoteWithOptions creates a new note in MemoStack with optional folder and color metadata.
func (c *MemoClient) CreateNoteWithOptions(ctx context.Context, account string, opts MemoNoteWriteOptions) (MemoNote, string, error) {
	title := strings.TrimSpace(opts.Title)
	if title == "" {
		return MemoNote{}, "", errors.New("title is required")
	}
	payload := map[string]any{
		"title":   title,
		"content": opts.Content,
	}
	if len(opts.Tags) > 0 {
		payload["tags"] = opts.Tags
	}
	if fid := strings.TrimSpace(opts.FolderID); fid != "" {
		resolvedFolderID, err := c.resolveFolderID(ctx, account, fid)
		if err != nil {
			return MemoNote{}, "", err
		}
		payload["folderId"] = resolvedFolderID
	}
	if col := strings.TrimSpace(opts.Color); col != "" {
		payload["color"] = col
	}
	raw, alias, err := c.doJSON(ctx, account, http.MethodPost, "/api/notes", payload)
	if err != nil {
		return MemoNote{}, alias, err
	}
	note, err := parseMemoSingleNote(raw)
	if err != nil {
		return MemoNote{}, alias, err
	}
	return note, alias, nil
}

// UpdateNote updates an existing note in MemoStack by ID (PUT /api/notes/:id).
func (c *MemoClient) UpdateNote(ctx context.Context, account, noteID, title, content string, tags []string) (MemoNote, string, error) {
	return c.UpdateNoteWithOptions(ctx, account, noteID, MemoNoteWriteOptions{
		Title:   title,
		Content: content,
		Tags:    tags,
	})
}

// UpdateNoteWithOptions updates an existing note's text and/or folder, color, pin, and archive metadata.
func (c *MemoClient) UpdateNoteWithOptions(ctx context.Context, account, noteID string, opts MemoNoteWriteOptions) (MemoNote, string, error) {
	id := strings.TrimSpace(noteID)
	if id == "" {
		return MemoNote{}, "", errors.New("note_id is required")
	}
	payload := map[string]any{}
	if t := strings.TrimSpace(opts.Title); t != "" {
		payload["title"] = t
	}
	if strings.TrimSpace(opts.Content) != "" {
		if containsMemoRedactionMarker(opts.Content) {
			return MemoNote{}, "", errors.New("refusing to overwrite note content with redacted security placeholders; omit content to update only folder/tags/color/title, or edit sensitive notes directly in MemoStack")
		}
		rawExisting, aliasExisting, getErr := c.doJSON(ctx, account, http.MethodGet, "/api/notes/"+url.PathEscape(id), nil)
		if getErr != nil {
			return MemoNote{}, aliasExisting, fmt.Errorf("failed to inspect existing note before content update: %w", getErr)
		}
		if existingNote, ok := decodeRawMemoNote(rawExisting); ok {
			if _, hasSecrets := MaskSensitiveMemo(existingNote.Title, existingNote.Content, existingNote.Tags); hasSecrets {
				return MemoNote{}, aliasExisting, errors.New("refusing to overwrite content of a secret/credential note via AI tool; omit content to update only folder/tags/color/title")
			}
			existingTrimmed := strings.TrimSpace(existingNote.Content)
			newTrimmed := strings.TrimSpace(opts.Content)
			existingRunes := len([]rune(existingTrimmed))
			newRunes := len([]rune(newTrimmed))
			if existingRunes >= 150 && !opts.AllowShrink {
				if strings.HasSuffix(newTrimmed, "...") && !strings.HasSuffix(existingTrimmed, "...") && newRunes <= 650 {
					return MemoNote{}, aliasExisting, fmt.Errorf("refusing to overwrite full note content (%d chars) with a '...' truncated preview (%d chars); call memo_get_note first, omit content if only changing folder/tags/color/title, or set allow_shrink=true if intentional", existingRunes, newRunes)
				}
				if newRunes*100 < existingRunes*60 {
					return MemoNote{}, aliasExisting, fmt.Errorf("refusing to shrink note content from %d to %d chars (>40%% reduction); omit content if only updating folder/tags/color/title (or use memo_move_notes for folders), or pass allow_shrink=true if intentional", existingRunes, newRunes)
				}
			}
		}
		payload["content"] = opts.Content
	}
	if opts.Tags != nil {
		payload["tags"] = opts.Tags
	}
	if opts.ClearFolder {
		payload["folderId"] = nil
	} else if fid := strings.TrimSpace(opts.FolderID); fid != "" {
		resolvedFolderID, err := c.resolveFolderID(ctx, account, fid)
		if err != nil {
			return MemoNote{}, "", err
		}
		payload["folderId"] = resolvedFolderID
	}
	if opts.ClearColor {
		payload["color"] = nil
	} else if col := strings.TrimSpace(opts.Color); col != "" {
		payload["color"] = col
	}
	if opts.IsPinned != nil {
		payload["isPinned"] = *opts.IsPinned
	}
	if opts.IsArchived != nil {
		payload["isArchived"] = *opts.IsArchived
	}
	if len(payload) == 0 {
		return MemoNote{}, "", errors.New("at least one note field to update is required")
	}
	raw, alias, err := c.doJSON(ctx, account, http.MethodPut, "/api/notes/"+url.PathEscape(id), payload)
	if err != nil {
		return MemoNote{}, alias, err
	}
	note, err := parseMemoSingleNote(raw)
	if err != nil {
		return MemoNote{}, alias, err
	}
	return note, alias, nil
}

// DeleteNote soft-deletes a MemoStack note to Trash (DELETE /api/notes/:id).
// Sensitive/credential notes are refused unless allowSensitive is explicitly true.
func (c *MemoClient) DeleteNote(ctx context.Context, account, noteID string, allowSensitive bool) (MemoNote, string, error) {
	id := strings.TrimSpace(noteID)
	if id == "" {
		return MemoNote{}, "", errors.New("note_id is required")
	}
	note, alias, err := c.GetNote(ctx, account, id)
	if err != nil {
		return MemoNote{}, alias, err
	}
	if note.HasSecrets && !allowSensitive {
		return MemoNote{}, alias, fmt.Errorf("từ chối xóa note nhạy cảm/chứa credentials %q (%s); chỉ xóa khi truyền allow_sensitive=true", note.Title, id)
	}
	if _, delAlias, err := c.doJSON(ctx, account, http.MethodDelete, "/api/notes/"+url.PathEscape(id), nil); err != nil {
		return MemoNote{}, delAlias, err
	} else if delAlias != "" {
		alias = delAlias
	}
	return note, alias, nil
}

// RestoreNote restores a soft-deleted note from MemoStack Trash (PATCH /api/notes/:id/restore).
func (c *MemoClient) RestoreNote(ctx context.Context, account, noteID string) (MemoNote, string, error) {
	id := strings.TrimSpace(noteID)
	if id == "" {
		return MemoNote{}, "", errors.New("note_id is required")
	}
	raw, alias, err := c.doJSON(ctx, account, http.MethodPatch, "/api/notes/"+url.PathEscape(id)+"/restore", nil)
	if err != nil {
		return MemoNote{}, alias, err
	}
	note, err := parseMemoSingleNote(raw)
	if err != nil {
		return MemoNote{}, alias, err
	}
	return note, alias, nil
}

// MoveNotesToFolder moves one or more notes into folderID (or removes from folders when folderID is empty).
func (c *MemoClient) MoveNotesToFolder(ctx context.Context, account string, noteIDs []string, folderID string) (int, string, error) {
	seen := make(map[string]struct{}, len(noteIDs))
	ids := make([]string, 0, len(noteIDs))
	for _, rawID := range noteIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return 0, "", errors.New("at least one valid note_id is required")
	}
	var folderVal any
	if fid := strings.TrimSpace(folderID); fid != "" {
		resolvedFolderID, err := c.resolveFolderID(ctx, account, fid)
		if err != nil {
			return 0, "", err
		}
		folderVal = resolvedFolderID
	}
	raw, alias, err := c.doJSON(ctx, account, http.MethodPatch, "/api/notes/move", map[string]any{
		"noteIds":  ids,
		"folderId": folderVal,
	})
	if err != nil {
		return 0, alias, err
	}
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err == nil {
		if d, ok := env["data"].(map[string]any); ok {
			if cnt, ok := extractJSONInt(d["modifiedCount"]); ok {
				return cnt, alias, nil
			}
		}
		if cnt, ok := extractJSONInt(env["modifiedCount"]); ok {
			return cnt, alias, nil
		}
	}
	return len(ids), alias, nil
}

func (c *MemoClient) resolveFolderID(ctx context.Context, account, folderRef string) (string, error) {
	trimmed := strings.TrimSpace(folderRef)
	if trimmed == "" {
		return "", nil
	}
	if memoObjectIDRegex.MatchString(trimmed) {
		return trimmed, nil
	}
	folders, _, err := c.ListFolders(ctx, account)
	if err != nil {
		return "", fmt.Errorf("failed to resolve folder %q: %w", trimmed, err)
	}
	for _, f := range folders {
		if strings.TrimSpace(f.ID) == trimmed || (strings.EqualFold(strings.TrimSpace(f.Name), trimmed) && strings.TrimSpace(f.ID) != "") {
			return f.ID, nil
		}
	}
	return "", fmt.Errorf("folder %q not found; create it first with memo_create_folder or pass a valid folder_id", trimmed)
}

// ListFolders lists MemoStack folders/categories (GET /api/folders).
func (c *MemoClient) ListFolders(ctx context.Context, account string) ([]MemoFolder, string, error) {
	raw, alias, err := c.doJSON(ctx, account, http.MethodGet, "/api/folders", nil)
	if err != nil {
		return nil, alias, err
	}
	return parseMemoFolderList(raw), alias, nil
}

// CreateFolder creates a MemoStack folder/category (POST /api/folders).
// If a folder with the same name (case-insensitive) already exists, it returns the existing folder cleanly.
func (c *MemoClient) CreateFolder(ctx context.Context, account, name, color, icon string) (MemoFolder, string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return MemoFolder{}, "", errors.New("folder name is required")
	}
	if existing, listAlias, listErr := c.ListFolders(ctx, account); listErr == nil {
		for _, f := range existing {
			if strings.EqualFold(strings.TrimSpace(f.Name), trimmed) && strings.TrimSpace(f.ID) != "" {
				return f, listAlias, nil
			}
		}
	}
	payload := map[string]any{"name": trimmed}
	if col := strings.TrimSpace(color); col != "" {
		if !memoHexColorRegex.MatchString(col) {
			return MemoFolder{}, "", errors.New("color must match hex format #RRGGBB")
		}
		payload["color"] = col
	}
	if ic := strings.TrimSpace(icon); ic != "" {
		payload["icon"] = ic
	}
	raw, alias, err := c.doJSON(ctx, account, http.MethodPost, "/api/folders", payload)
	if err != nil {
		return MemoFolder{}, alias, err
	}
	folder, err := parseMemoSingleFolder(raw)
	if err != nil {
		return MemoFolder{}, alias, err
	}
	return folder, alias, nil
}

// UpdateFolder renames or changes color/icon of a MemoStack folder (PUT /api/folders/:id).
func (c *MemoClient) UpdateFolder(ctx context.Context, account, folderID, name, color, icon string) (MemoFolder, string, error) {
	id := strings.TrimSpace(folderID)
	if id == "" {
		return MemoFolder{}, "", errors.New("folder_id is required")
	}
	payload := map[string]any{}
	if n := strings.TrimSpace(name); n != "" {
		payload["name"] = n
	}
	if col := strings.TrimSpace(color); col != "" {
		if !memoHexColorRegex.MatchString(col) {
			return MemoFolder{}, "", errors.New("color must match hex format #RRGGBB")
		}
		payload["color"] = col
	}
	if ic := strings.TrimSpace(icon); ic != "" {
		payload["icon"] = ic
	}
	if len(payload) == 0 {
		return MemoFolder{}, "", errors.New("at least one of name, color, or icon is required")
	}
	raw, alias, err := c.doJSON(ctx, account, http.MethodPut, "/api/folders/"+url.PathEscape(id), payload)
	if err != nil {
		return MemoFolder{}, alias, err
	}
	folder, err := parseMemoSingleFolder(raw)
	if err != nil {
		return MemoFolder{}, alias, err
	}
	return folder, alias, nil
}

// DeleteFolder deletes a MemoStack folder by ID (DELETE /api/folders/:id).
func (c *MemoClient) DeleteFolder(ctx context.Context, account, folderID string) (string, error) {
	id := strings.TrimSpace(folderID)
	if id == "" {
		return "", errors.New("folder_id is required")
	}
	_, alias, err := c.doJSON(ctx, account, http.MethodDelete, "/api/folders/"+url.PathEscape(id), nil)
	return alias, err
}

// MemoChunkItem represents a compact denormalized note entry inside a MemoStack chunk.
type MemoChunkItem struct {
	NoteID        string   `json:"note_id"`
	Title         string   `json:"title"`
	Tags          []string `json:"tags,omitempty"`
	FolderID      string   `json:"folder_id,omitempty"`
	FolderName    string   `json:"folder_name,omitempty"`
	IsPinned      bool     `json:"is_pinned,omitempty"`
	Order         int      `json:"order,omitempty"`
	ContentLength int      `json:"content_length"`
	Preview       string   `json:"preview,omitempty"`
	HasSecrets    bool     `json:"has_secrets,omitempty"`
	UpdatedAt     string   `json:"updated_at,omitempty"`
}

// MemoChunk represents a 10-note grouped chunk indexed by folder, tag, or similar title in MemoStack.
type MemoChunk struct {
	ChunkType        string          `json:"chunk_type"`
	GroupKey         string          `json:"group_key"`
	Label            string          `json:"label"`
	ChunkIndex       int             `json:"chunk_index"`
	Capacity         int             `json:"capacity"`
	NoteCount        int             `json:"note_count"`
	TotalGroupNotes  int             `json:"total_group_notes"`
	IsFull           bool            `json:"is_full"`
	IsMergeCandidate bool            `json:"is_merge_candidate"`
	Items            []MemoChunkItem `json:"items"`
}

// MemoChunkQuery filters pre-indexed chunks returned by GET /api/notes/chunks.
type MemoChunkQuery struct {
	Type                string
	GroupKey            string
	Query               string
	OnlyMergeCandidates bool
	Sort                string
	Order               string
	Limit               int
}

// MemoMergeOptions controls dry-run preview or execution of POST /api/notes/chunks/merge.
type MemoMergeOptions struct {
	GroupKey         string
	Type             string
	NoteIDs          []string
	TargetNoteID     string
	Title            string
	FolderID         string
	Tags             []string
	ArchiveOriginals bool
	DeleteOriginals  bool
	DryRun           bool
}

func redactChunkItems(items []any) []MemoChunkItem {
	out := make([]MemoChunkItem, 0, len(items))
	for _, rawIt := range items {
		m, ok := rawIt.(map[string]any)
		if !ok {
			continue
		}
		nid, _ := m["noteId"].(string)
		if nid == "" {
			nid, _ = m["note_id"].(string)
		}
		title, _ := m["title"].(string)
		preview, _ := m["preview"].(string)
		var tags []string
		if rawTags, ok := m["tags"].([]any); ok {
			for _, t := range rawTags {
				if ts, ok := t.(string); ok && ts != "" {
					tags = append(tags, ts)
				}
			}
		}
		maskedPrev, hasSec := MaskSensitiveMemo(title, preview, tags)
		fid, _ := m["folderId"].(string)
		fname, _ := m["folderName"].(string)
		pinned, _ := m["isPinned"].(bool)
		orderVal, _ := extractJSONInt(m["order"])
		clen, _ := extractJSONInt(m["contentLength"])
		upd, _ := m["updatedAt"].(string)
		out = append(out, MemoChunkItem{
			NoteID:        nid,
			Title:         title,
			Tags:          tags,
			FolderID:      fid,
			FolderName:    fname,
			IsPinned:      pinned,
			Order:         orderVal,
			ContentLength: clen,
			Preview:       maskedPrev,
			HasSecrets:    hasSec,
			UpdatedAt:     upd,
		})
	}
	return out
}

// GetNoteChunks queries MemoStack's pre-indexed folder/tag/similar-title chunks (GET /api/notes/chunks) with secret redaction.
func (c *MemoClient) GetNoteChunks(ctx context.Context, account string, opts MemoChunkQuery) ([]MemoChunk, string, error) {
	q := url.Values{}
	if t := strings.TrimSpace(opts.Type); t != "" {
		q.Set("type", t)
	}
	if gk := strings.TrimSpace(opts.GroupKey); gk != "" {
		q.Set("groupKey", gk)
	}
	if s := strings.TrimSpace(opts.Query); s != "" {
		q.Set("search", s)
	}
	if opts.OnlyMergeCandidates {
		q.Set("onlyMergeCandidates", "true")
	}
	if opts.Sort != "" {
		q.Set("sort", opts.Sort)
	}
	if opts.Order != "" {
		q.Set("order", opts.Order)
	}
	limit := opts.Limit
	if limit <= 0 || limit > 40 {
		limit = 15
	}
	q.Set("limit", fmt.Sprintf("%d", limit))

	raw, alias, err := c.doJSON(ctx, account, http.MethodGet, "/api/notes/chunks?"+q.Encode(), nil)
	if err != nil {
		return nil, alias, err
	}
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, alias, fmt.Errorf("decode memostack chunks: %w", err)
	}
	data, _ := env["data"].(map[string]any)
	if data == nil {
		data = env
	}
	rawChunks, _ := data["chunks"].([]any)
	out := make([]MemoChunk, 0, len(rawChunks))
	for _, rc := range rawChunks {
		cm, ok := rc.(map[string]any)
		if !ok {
			continue
		}
		ct, _ := cm["chunkType"].(string)
		gk, _ := cm["groupKey"].(string)
		lbl, _ := cm["label"].(string)
		cidx, _ := extractJSONInt(cm["chunkIndex"])
		capVal, _ := extractJSONInt(cm["capacity"])
		ncnt, _ := extractJSONInt(cm["noteCount"])
		tcnt, _ := extractJSONInt(cm["totalGroupNotes"])
		isFull, _ := cm["isFull"].(bool)
		isMerge, _ := cm["isMergeCandidate"].(bool)
		rawItems, _ := cm["items"].([]any)
		out = append(out, MemoChunk{
			ChunkType:        ct,
			GroupKey:         gk,
			Label:            lbl,
			ChunkIndex:       cidx,
			Capacity:         capVal,
			NoteCount:        ncnt,
			TotalGroupNotes:  tcnt,
			IsFull:           isFull,
			IsMergeCandidate: isMerge,
			Items:            redactChunkItems(rawItems),
		})
	}
	return out, alias, nil
}

// RebuildNoteChunks rebuilds MemoStack's folder/tag/similar-title chunks (POST /api/notes/chunks/rebuild).
func (c *MemoClient) RebuildNoteChunks(ctx context.Context, account string, chunkSize int) (map[string]any, string, error) {
	payload := map[string]any{}
	if chunkSize > 0 {
		payload["chunkSize"] = chunkSize
	}
	raw, alias, err := c.doJSON(ctx, account, http.MethodPost, "/api/notes/chunks/rebuild", payload)
	if err != nil {
		return nil, alias, err
	}
	var env map[string]any
	_ = json.Unmarshal(raw, &env)
	if data, ok := env["data"].(map[string]any); ok {
		return data, alias, nil
	}
	return env, alias, nil
}

// SortNoteChunk sorts notes inside a MemoStack chunk and optionally persists order (POST /api/notes/chunks/sort).
func (c *MemoClient) SortNoteChunk(ctx context.Context, account, chunkType, groupKey, sortBy, order string, persistOrder bool) (map[string]any, string, error) {
	if strings.TrimSpace(groupKey) == "" {
		return nil, "", errors.New("group_key is required")
	}
	if strings.TrimSpace(chunkType) == "" {
		chunkType = "folder"
	}
	raw, alias, err := c.doJSON(ctx, account, http.MethodPost, "/api/notes/chunks/sort", map[string]any{
		"type":         chunkType,
		"groupKey":     strings.TrimSpace(groupKey),
		"sortBy":       strings.TrimSpace(sortBy),
		"order":        strings.TrimSpace(order),
		"persistOrder": persistOrder,
	})
	if err != nil {
		return nil, alias, err
	}
	var env map[string]any
	_ = json.Unmarshal(raw, &env)
	data, _ := env["data"].(map[string]any)
	if data == nil {
		data = env
	}
	if rawItems, ok := data["items"].([]any); ok {
		data["items"] = redactChunkItems(rawItems)
	}
	return data, alias, nil
}

// MergeNoteChunk previews (dry_run=true) or executes (dry_run=false) merging notes inside a chunk or list (POST /api/notes/chunks/merge).
func (c *MemoClient) MergeNoteChunk(ctx context.Context, account string, opts MemoMergeOptions) (map[string]any, string, error) {
	if len(opts.NoteIDs) == 0 && strings.TrimSpace(opts.GroupKey) == "" {
		return nil, "", errors.New("either group_key or note_ids (>= 2) is required")
	}
	payload := map[string]any{
		"type":             strings.TrimSpace(opts.Type),
		"groupKey":         strings.TrimSpace(opts.GroupKey),
		"targetNoteId":     strings.TrimSpace(opts.TargetNoteID),
		"title":            strings.TrimSpace(opts.Title),
		"archiveOriginals": opts.ArchiveOriginals,
		"deleteOriginals":  opts.DeleteOriginals,
		"dryRun":           opts.DryRun,
	}
	if len(opts.NoteIDs) > 0 {
		payload["noteIds"] = opts.NoteIDs
	}
	if fid := strings.TrimSpace(opts.FolderID); fid != "" {
		resolvedFolderID, err := c.resolveFolderID(ctx, account, fid)
		if err != nil {
			return nil, "", err
		}
		payload["folderId"] = resolvedFolderID
	}
	if len(opts.Tags) > 0 {
		payload["tags"] = opts.Tags
	}
	raw, alias, err := c.doJSON(ctx, account, http.MethodPost, "/api/notes/chunks/merge", payload)
	if err != nil {
		return nil, alias, err
	}
	var env map[string]any
	_ = json.Unmarshal(raw, &env)
	data, _ := env["data"].(map[string]any)
	if data == nil {
		data = env
	}
	title, _ := data["mergedTitle"].(string)
	tags, _ := data["mergedTags"].([]any)
	var tagStrs []string
	for _, t := range tags {
		if ts, ok := t.(string); ok {
			tagStrs = append(tagStrs, ts)
		}
	}
	if prev, ok := data["mergedContentPreview"].(string); ok {
		masked, hasSec := MaskSensitiveMemo(title, prev, tagStrs)
		data["mergedContentPreview"] = masked
		if hasSec {
			data["has_secrets"] = true
		}
	}
	if nMap, ok := data["note"].(map[string]any); ok {
		mNote := mapToMemoNote(nMap)
		mNote.Content, mNote.HasSecrets = MaskSensitiveMemo(mNote.Title, mNote.Content, mNote.Tags)
		data["note"] = mNote
	}
	return data, alias, nil
}

// FindRelatedNotes checks existing MemoStack notes for close title/content matches
// so callers can ask the user before accidentally creating duplicate notes.
func (c *MemoClient) FindRelatedNotes(ctx context.Context, account, title, content string, limit int) ([]MemoNote, string, error) {
	if limit <= 0 || limit > 10 {
		limit = 3
	}
	query := strings.TrimSpace(title)
	if query == "" {
		r := []rune(strings.TrimSpace(content))
		if len(r) > 80 {
			r = r[:80]
		}
		query = string(r)
	}
	if query == "" {
		return nil, "", nil
	}

	candidates := make(map[string]MemoNote)
	semanticIDs := make(map[string]bool)
	var alias string
	var lastErr error

	if semNotes, a, err := c.SearchNotes(ctx, account, query, "semantic", 5); err == nil {
		if a != "" {
			alias = a
		}
		for _, n := range semNotes {
			if n.ID != "" {
				candidates[n.ID] = n
				semanticIDs[n.ID] = true
			}
		}
	} else {
		lastErr = err
	}

	if listed, a, err := c.ListNotes(ctx, account, "", "", 12); err == nil {
		if alias == "" && a != "" {
			alias = a
		}
		for _, n := range listed {
			if n.ID != "" {
				if _, exists := candidates[n.ID]; !exists {
					candidates[n.ID] = n
				}
			}
		}
	} else if len(candidates) == 0 {
		lastErr = err
	}

	if len(candidates) == 0 {
		return nil, alias, lastErr
	}

	type scoredNote struct {
		note  MemoNote
		score float64
	}
	var scored []scoredNote
	for id, cand := range candidates {
		score, overlap := relatedNoteScore(title, content, cand)
		if semanticIDs[id] && (overlap >= 1 || score >= 0.30) {
			if score < 0.45 {
				score = 0.45
			}
		}
		if score >= 0.35 {
			scored = append(scored, scoredNote{note: cand, score: score})
		}
	}

	sort.Slice(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		return scored[i].note.UpdatedAt > scored[j].note.UpdatedAt
	})

	if len(scored) > limit {
		scored = scored[:limit]
	}
	out := make([]MemoNote, len(scored))
	for i, s := range scored {
		out[i] = s.note
	}
	return out, alias, nil
}

var memoStopWords = map[string]bool{
	"là": true, "của": true, "cho": true, "và": true, "các": true, "một": true,
	"những": true, "này": true, "kia": true, "đó": true, "note": true, "ghi": true,
	"chú": true, "bằng": true, "với": true, "trong": true, "trên": true, "khi": true,
	"the": true, "and": true, "for": true, "with": true, "from": true, "into": true,
}

func tokenizeMemoText(s string) map[string]bool {
	tokens := make(map[string]bool)
	var cur strings.Builder
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		w := cur.String()
		cur.Reset()
		if len([]rune(w)) >= 2 && !memoStopWords[w] {
			tokens[w] = true
		}
	}
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return tokens
}

func countTokenOverlap(a, b map[string]bool) int {
	overlap := 0
	for k := range a {
		if b[k] {
			overlap++
		}
	}
	return overlap
}

func relatedNoteScore(queryTitle, queryContent string, cand MemoNote) (float64, int) {
	qt := strings.ToLower(strings.TrimSpace(queryTitle))
	ct := strings.ToLower(strings.TrimSpace(cand.Title))
	if qt != "" && ct != "" && len([]rune(qt)) >= 4 && len([]rune(ct)) >= 4 {
		if qt == ct {
			return 1.0, 4
		}
		if strings.Contains(qt, ct) || strings.Contains(ct, qt) {
			return 0.85, 3
		}
	}

	qTitleTokens := tokenizeMemoText(queryTitle)
	cTitleTokens := tokenizeMemoText(cand.Title)
	titleOverlap := countTokenOverlap(qTitleTokens, cTitleTokens)
	bestScore := 0.0
	if len(qTitleTokens) > 0 && len(cTitleTokens) > 0 && titleOverlap > 0 {
		minLen := len(qTitleTokens)
		if len(cTitleTokens) < minLen {
			minLen = len(cTitleTokens)
		}
		ratio := float64(titleOverlap) / float64(minLen)
		if ratio >= 0.35 && (titleOverlap >= 2 || len(qTitleTokens) == 1) {
			bestScore = ratio
		}
	}

	qAllTokens := tokenizeMemoText(queryTitle + " " + queryContent)
	cAllTokens := tokenizeMemoText(cand.Title + " " + cand.Content)
	allOverlap := countTokenOverlap(qAllTokens, cAllTokens)
	if len(qAllTokens) > 0 && len(cAllTokens) > 0 && allOverlap >= 2 {
		minAll := len(qAllTokens)
		if len(cAllTokens) < minAll {
			minAll = len(cAllTokens)
		}
		ratio := float64(allOverlap) / float64(minAll)
		if ratio >= 0.35 && ratio > bestScore {
			bestScore = ratio
		}
	}

	maxOverlap := titleOverlap
	if allOverlap > maxOverlap {
		maxOverlap = allOverlap
	}
	return bestScore, maxOverlap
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
	if id == "" {
		id, _ = m["note_id"].(string)
	}
	meta, _ := m["metadata"].(map[string]any)

	title, _ := m["title"].(string)
	if title == "" && meta != nil {
		title, _ = meta["title"].(string)
	}
	content, _ := m["content"].(string)
	contentTruncated := false
	if content == "" {
		if chunk, ok := m["content_chunk"].(string); ok && chunk != "" {
			content = chunk
			contentTruncated = true
		}
	}
	updatedAt, _ := m["updatedAt"].(string)
	if updatedAt == "" {
		updatedAt, _ = m["updated_at"].(string)
	}
	var tags []string
	rawTags, _ := m["tags"].([]any)
	if len(rawTags) == 0 && meta != nil {
		rawTags, _ = meta["tags"].([]any)
	}
	for _, t := range rawTags {
		if ts, ok := t.(string); ok && ts != "" {
			tags = append(tags, ts)
		}
	}
	var folder, folderID string
	switch fv := m["folderId"].(type) {
	case map[string]any:
		folder, _ = fv["name"].(string)
		folderID, _ = fv["_id"].(string)
		if folderID == "" {
			folderID, _ = fv["id"].(string)
		}
	case string:
		folderID = fv
	}
	color, _ := m["color"].(string)
	isPinned, _ := m["isPinned"].(bool)
	isArchived, _ := m["isArchived"].(bool)
	webURL := MemoStackFrontendURL
	if id != "" {
		webURL = fmt.Sprintf("%s/notes/%s", MemoStackFrontendURL, id)
	}
	return MemoNote{
		ID:               id,
		Title:            title,
		Content:          content,
		ContentTruncated: contentTruncated,
		Tags:             tags,
		Folder:           folder,
		FolderID:         folderID,
		Color:            color,
		IsPinned:         isPinned,
		IsArchived:       isArchived,
		UpdatedAt:        updatedAt,
		WebURL:           webURL,
	}
}

func containsMemoRedactionMarker(s string) bool {
	return strings.Contains(s, "[ĐÃ ẨN - XEM TRÊN MEMOSTACK]") ||
		strings.Contains(s, "[DỮ LIỆU NHẠY CẢM ĐÃ ẨN") ||
		strings.Contains(s, "[GHI CHÚ NHẠY CẢM ĐÃ ẨN") ||
		strings.Contains(s, "[DÒNG NHẠY CẢM ĐÃ ẨN")
}

func decodeRawMemoNote(raw []byte) (MemoNote, bool) {
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		return MemoNote{}, false
	}
	node := env
	if d, ok := env["data"].(map[string]any); ok {
		node = d
	} else if n, ok := env["note"].(map[string]any); ok {
		node = n
	} else if _, hasArr := env["data"].([]any); hasArr {
		return MemoNote{}, false
	}
	return mapToMemoNote(node), true
}

func parseMemoSingleNote(raw []byte) (MemoNote, error) {
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		return MemoNote{}, err
	}
	node := env
	if d, ok := env["data"].(map[string]any); ok {
		node = d
	} else if n, ok := env["note"].(map[string]any); ok {
		node = n
	}
	note := mapToMemoNote(node)
	note.Content, note.HasSecrets = MaskSensitiveMemo(note.Title, note.Content, note.Tags)
	return note, nil
}

func extractJSONInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	default:
		return 0, false
	}
}

func parseMemoSingleFolder(raw []byte) (MemoFolder, error) {
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		return MemoFolder{}, err
	}
	node := env
	if d, ok := env["data"].(map[string]any); ok {
		node = d
	} else if f, ok := env["folder"].(map[string]any); ok {
		node = f
	}
	return mapToMemoFolder(node), nil
}

func parseMemoFolderList(raw []byte) []MemoFolder {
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
		} else if a, ok := x["folders"].([]any); ok {
			arr = a
		} else if dm, ok := x["data"].(map[string]any); ok {
			if a, ok := dm["folders"].([]any); ok {
				arr = a
			}
		}
	}
	out := make([]MemoFolder, 0, len(arr))
	for _, item := range arr {
		if mp, ok := item.(map[string]any); ok {
			out = append(out, mapToMemoFolder(mp))
		}
	}
	return out
}

func mapToMemoFolder(m map[string]any) MemoFolder {
	id, _ := m["_id"].(string)
	if id == "" {
		id, _ = m["id"].(string)
	}
	name, _ := m["name"].(string)
	color, _ := m["color"].(string)
	icon, _ := m["icon"].(string)
	updatedAt, _ := m["updatedAt"].(string)
	if updatedAt == "" {
		updatedAt, _ = m["updated_at"].(string)
	}
	notesCount, _ := extractJSONInt(m["notesCount"])
	order, _ := extractJSONInt(m["order"])
	return MemoFolder{
		ID:         id,
		Name:       name,
		Color:      color,
		Icon:       icon,
		NotesCount: notesCount,
		Order:      order,
		UpdatedAt:  updatedAt,
	}
}
