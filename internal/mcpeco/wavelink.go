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
	"strings"
	"sync"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/vault"
)

const WaveLinkFrontendURL = "https://wavelink-audio-app.zhost.education/home"

// WaveLinkImportResult summarizes the result of calling WaveLink's import-youtube API.
type WaveLinkImportResult struct {
	Duplicate bool   `json:"duplicate"`
	Message   string `json:"message,omitempty"`
	AudioID   int64  `json:"audio_id"`
	Title     string `json:"title"`
	Author    string `json:"author"`
	Duration  string `json:"duration,omitempty"`
	WebURL    string `json:"web_url"`
}

// WaveLinkClient communicates with WaveLink Go backend on 127.0.0.1:8080.
type WaveLinkClient struct {
	vault   *vault.Vault
	http    *http.Client
	mu      sync.Mutex
	token   string
	baseURL string
	expires time.Time
}

// NewWaveLinkClient creates a WaveLink HTTP client backed by Vault.
func NewWaveLinkClient(v *vault.Vault) *WaveLinkClient {
	return &WaveLinkClient{
		vault: v,
		http:  &http.Client{Timeout: 30 * time.Second},
	}
}

// Authenticate verifies credentials directly against WaveLink /api/v1/auth/login.
func (c *WaveLinkClient) Authenticate(ctx context.Context, baseURL, username, password string) (string, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = "http://127.0.0.1:8080"
	}
	b, _ := json.Marshal(map[string]string{
		"username": strings.TrimSpace(username),
		"password": password,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/auth/login", bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("wavelink login request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("wavelink login HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	tok := extractTokenFromJSON(raw)
	if tok == "" {
		return "", errors.New("wavelink login succeeded but token missing")
	}
	return tok, nil
}

func (c *WaveLinkClient) auth(ctx context.Context) (string, string, error) {
	c.mu.Lock()
	if c.token != "" && time.Now().Before(c.expires) {
		tok, bu := c.token, c.baseURL
		c.mu.Unlock()
		return tok, bu, nil
	}
	c.mu.Unlock()

	acc, err := c.vault.GetWaveLinkAccount()
	if err != nil {
		return "", "", fmt.Errorf("chưa kết nối tài khoản WaveLink (dùng /wl-connect): %w", err)
	}
	tok, err := c.Authenticate(ctx, acc.BaseURL, acc.Username, acc.Password)
	if err != nil {
		return "", "", err
	}
	c.mu.Lock()
	c.token = tok
	c.baseURL = acc.BaseURL
	c.expires = time.Now().Add(30 * time.Minute)
	c.mu.Unlock()
	return tok, acc.BaseURL, nil
}

func (c *WaveLinkClient) doRequest(ctx context.Context, method, path string, body any, needAuth bool) ([]byte, error) {
	baseURL := "http://127.0.0.1:8080"
	var tok string
	if needAuth {
		var err error
		tok, baseURL, err = c.auth(ctx)
		if err != nil {
			return nil, err
		}
	} else if acc, err := c.vault.GetWaveLinkAccount(); err == nil && acc.BaseURL != "" {
		baseURL = acc.BaseURL
	}

	var reader io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if resp.StatusCode == http.StatusUnauthorized && needAuth {
		c.mu.Lock()
		c.token = ""
		c.mu.Unlock()
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("wavelink %s %s HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return raw, nil
}

// ImportYouTube imports a YouTube video URL into WaveLink via /api/v1/audios/import-youtube.
func (c *WaveLinkClient) ImportYouTube(ctx context.Context, youtubeURL string, categoryID uint, tags []string) (WaveLinkImportResult, error) {
	payload := map[string]any{
		"url": strings.TrimSpace(youtubeURL),
	}
	if categoryID > 0 {
		payload["categoryId"] = categoryID
	}
	if len(tags) > 0 {
		payload["tags"] = tags
	}
	raw, err := c.doRequest(ctx, http.MethodPost, "/api/v1/audios/import-youtube", payload, true)
	if err != nil {
		return WaveLinkImportResult{}, err
	}
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		return WaveLinkImportResult{}, err
	}
	data, _ := env["data"].(map[string]any)
	if data == nil {
		data = env
	}
	dup, _ := data["duplicate"].(bool)
	msg, _ := data["message"].(string)
	audioMap, _ := data["audio"].(map[string]any)
	if audioMap == nil {
		audioMap = data
	}
	res := WaveLinkImportResult{
		Duplicate: dup,
		Message:   msg,
		WebURL:    WaveLinkFrontendURL,
	}
	if idFloat, ok := audioMap["id"].(float64); ok {
		res.AudioID = int64(idFloat)
	}
	res.Title, _ = audioMap["title"].(string)
	res.Author, _ = audioMap["author"].(string)
	res.Duration, _ = audioMap["formattedDuration"].(string)
	if res.Duration == "" {
		res.Duration, _ = audioMap["formatted_duration"].(string)
	}
	return res, nil
}

// ListAudios lists audios in WaveLink filtered by optional search query and limit.
func (c *WaveLinkClient) ListAudios(ctx context.Context, search string, limit int) (json.RawMessage, error) {
	if limit <= 0 || limit > 30 {
		limit = 12
	}
	q := url.Values{}
	q.Set("limit", fmt.Sprintf("%d", limit))
	if strings.TrimSpace(search) != "" {
		q.Set("search", strings.TrimSpace(search))
	}
	raw, err := c.doRequest(ctx, http.MethodGet, "/api/v1/audios?"+q.Encode(), nil, false)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// GetStats returns WaveLink library stats from /api/v1/stats.
func (c *WaveLinkClient) GetStats(ctx context.Context) (json.RawMessage, error) {
	raw, err := c.doRequest(ctx, http.MethodGet, "/api/v1/stats", nil, false)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}
