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

	"github.com/tranducanh3103/harness-agent/internal/pkg/httputil"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

const WaveLinkFrontendURL = "https://wavelink-audio-app.zhost.education/home"

var wavelinkRateLimitBackoff = 7 * time.Second

// WaveLinkImportResult summarizes the result of calling WaveLink's import-youtube API.
type WaveLinkImportResult struct {
	Duplicate    bool     `json:"duplicate"`
	Message      string   `json:"message,omitempty"`
	AudioID      int64    `json:"audio_id"`
	Title        string   `json:"title"`
	Author       string   `json:"author"`
	Duration     string   `json:"duration,omitempty"`
	CategoryName string   `json:"category_name,omitempty"`
	Tags         []string `json:"tags,omitempty"`
	WebURL       string   `json:"web_url"`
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
		http:  httputil.NewLowMemClient(45 * time.Second),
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
	var bodyBytes []byte
	if body != nil {
		var err error
		bodyBytes, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}

	refreshedAuth := false
	retriedRateLimit := false
	for attempt := 0; attempt < 3; attempt++ {
		baseURL := "http://127.0.0.1:8080"
		var tok string
		if needAuth {
			var err error
			tok, baseURL, err = c.auth(ctx)
			if err != nil {
				return nil, err
			}
		} else if c.vault != nil {
			if acc, err := c.vault.GetWaveLinkAccount(); err == nil && acc.BaseURL != "" {
				baseURL = acc.BaseURL
			}
		}

		var reader io.Reader
		if bodyBytes != nil {
			reader = bytes.NewReader(bodyBytes)
		}
		req, err := http.NewRequestWithContext(ctx, method, baseURL+path, reader)
		if err != nil {
			return nil, err
		}
		if bodyBytes != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, err
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		_ = resp.Body.Close()

		if resp.StatusCode == http.StatusUnauthorized && needAuth && !refreshedAuth {
			c.mu.Lock()
			c.token = ""
			c.mu.Unlock()
			refreshedAuth = true
			continue
		}
		if resp.StatusCode == http.StatusTooManyRequests && !retriedRateLimit {
			retriedRateLimit = true
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(wavelinkRateLimitBackoff):
			}
			continue
		}
		if resp.StatusCode >= 300 {
			return nil, fmt.Errorf("wavelink %s %s HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(raw)))
		}
		return raw, nil
	}
	return nil, fmt.Errorf("wavelink %s %s exceeded retry attempts", method, path)
}

// ImportYouTube imports a YouTube video URL into WaveLink via /api/v1/audios/import-youtube
// with WaveLink's built-in autoClassify story/tag classifier always enabled.
func (c *WaveLinkClient) ImportYouTube(ctx context.Context, youtubeURL string, categoryID uint, tags []string) (WaveLinkImportResult, error) {
	payload := map[string]any{
		"url":          strings.TrimSpace(youtubeURL),
		"autoClassify": true,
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
	res.CategoryName = extractCategoryName(audioMap)
	res.Tags = extractTagNames(audioMap)
	if res.AudioID > 0 {
		res.WebURL = fmt.Sprintf("https://wavelink-audio-app.zhost.education/player/%d", res.AudioID)
	}
	// Fallback: if WaveLink returned an imported audio without tags, invoke its built-in reclassify endpoint.
	if !res.Duplicate && res.AudioID > 0 && len(res.Tags) == 0 {
		if recls, reErr := c.ReclassifyAudio(ctx, res.AudioID); reErr == nil {
			if recls.CategoryName != "" {
				res.CategoryName = recls.CategoryName
			}
			if len(recls.Tags) > 0 {
				res.Tags = recls.Tags
			}
		}
	}
	return res, nil
}

// ReclassifyAudio invokes WaveLink's built-in story classifier to assign category and tags to an audio.
func (c *WaveLinkClient) ReclassifyAudio(ctx context.Context, audioID int64) (WaveLinkImportResult, error) {
	if audioID <= 0 {
		return WaveLinkImportResult{}, errors.New("audio_id must be positive")
	}
	payload := map[string]any{
		"applyCategory": true,
		"applyTags":     true,
		"mergeExisting": false,
	}
	raw, err := c.doRequest(ctx, http.MethodPost, fmt.Sprintf("/api/v1/audios/%d/reclassify", audioID), payload, true)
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
	audioMap, _ := data["audio"].(map[string]any)
	if audioMap == nil {
		audioMap = data
	}
	res := WaveLinkImportResult{
		AudioID:      audioID,
		CategoryName: extractCategoryName(audioMap),
		Tags:         extractTagNames(audioMap),
		WebURL:       fmt.Sprintf("https://wavelink-audio-app.zhost.education/player/%d", audioID),
	}
	res.Title, _ = audioMap["title"].(string)
	res.Author, _ = audioMap["author"].(string)
	return res, nil
}

func extractCategoryName(audioMap map[string]any) string {
	if v, ok := audioMap["categoryName"].(string); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	if v, ok := audioMap["category_name"].(string); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	if cat, ok := audioMap["category"].(map[string]any); ok {
		if v, ok := cat["name"].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func extractTagNames(audioMap map[string]any) []string {
	var out []string
	seen := make(map[string]bool)
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !seen[strings.ToLower(s)] {
			seen[strings.ToLower(s)] = true
			out = append(out, s)
		}
	}
	for _, key := range []string{"tagNames", "tag_names"} {
		if arr, ok := audioMap[key].([]any); ok {
			for _, it := range arr {
				if s, ok := it.(string); ok {
					add(s)
				}
			}
		}
	}
	if arr, ok := audioMap["tags"].([]any); ok {
		for _, it := range arr {
			switch v := it.(type) {
			case string:
				add(v)
			case map[string]any:
				if name, ok := v["name"].(string); ok {
					add(name)
				}
			}
		}
	}
	return out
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

// CompactWaveLinkAudioListJSON trims bulky and non-essential fields from WaveLink
// audio list responses so large catalogs (30+ items) fit inline without spilling.
func CompactWaveLinkAudioListJSON(raw json.RawMessage) string {
	var top any
	if err := json.Unmarshal(raw, &top); err != nil {
		return string(raw)
	}

	allowedKeys := map[string]bool{
		"id":                   true,
		"title":                true,
		"youtube_id":           true,
		"youtube_video_id":     true,
		"youtubevideoid":       true,
		"youtubeurl":           true,
		"author":               true,
		"authorname":           true,
		"category":             true,
		"category_name":        true,
		"categoryname":         true,
		"tags":                 true,
		"tagnames":             true,
		"duration":             true,
		"formattedduration":    true,
		"totaldurationseconds": true,
		"totalepisodes":        true,
		"status":               true,
		"streamstatus":         true,
		"isviponly":            true,
		"viewcount":            true,
		"web_url":              true,
		"created_at":           true,
		"createdat":            true,
	}

	compactItem := func(m map[string]any) map[string]any {
		keep := make(map[string]any, len(allowedKeys))
		for k, v := range m {
			lk := strings.ToLower(k)
			if !allowedKeys[lk] || v == nil {
				continue
			}
			if lk == "category" {
				if cm, ok := v.(map[string]any); ok {
					compactCat := map[string]any{}
					if cid, ok := cm["id"]; ok && cid != nil {
						compactCat["id"] = cid
					}
					if cname, ok := cm["name"].(string); ok && strings.TrimSpace(cname) != "" {
						compactCat["name"] = strings.TrimSpace(cname)
					}
					if len(compactCat) > 0 {
						keep[k] = compactCat
					}
					continue
				}
			}
			if lk == "tags" {
				if arr, ok := v.([]any); ok {
					if len(arr) == 0 {
						continue
					}
					var tagNames []any
					for _, item := range arr {
						switch tv := item.(type) {
						case string:
							if s := strings.TrimSpace(tv); s != "" {
								tagNames = append(tagNames, s)
							}
						case map[string]any:
							if name, ok := tv["name"].(string); ok && strings.TrimSpace(name) != "" {
								tagNames = append(tagNames, strings.TrimSpace(name))
							}
						}
					}
					if len(tagNames) > 0 {
						keep[k] = tagNames
					}
					continue
				}
			}
			if s, ok := v.(string); ok {
				trimmed := strings.TrimSpace(s)
				if trimmed == "" {
					continue
				}
				keep[k] = trimmed
				continue
			}
			if arr, ok := v.([]any); ok && len(arr) == 0 {
				continue
			}
			keep[k] = v
		}
		return keep
	}

	compactSlice := func(items []any) []any {
		out := make([]any, 0, len(items))
		for _, it := range items {
			if m, ok := it.(map[string]any); ok {
				out = append(out, compactItem(m))
			} else {
				out = append(out, it)
			}
		}
		return out
	}

	switch v := top.(type) {
	case []any:
		top = compactSlice(v)
	case map[string]any:
		for _, key := range []string{"data", "audios", "items"} {
			if arr, ok := v[key].([]any); ok {
				v[key] = compactSlice(arr)
			}
		}
		top = v
	default:
		return string(raw)
	}

	b, err := json.Marshal(top)
	if err != nil {
		return string(raw)
	}
	return string(b)
}

// ListAllYouTubeVideoIDs queries WaveLink's lightweight catalog endpoint and returns video_id -> audio_id.
func (c *WaveLinkClient) ListAllYouTubeVideoIDs(ctx context.Context) (map[string]int64, error) {
	raw, err := c.doRequest(ctx, http.MethodGet, "/api/v1/audios?all=true&fields=catalog", nil, false)
	if err != nil && c.vault != nil {
		if _, accErr := c.vault.GetWaveLinkAccount(); accErr == nil {
			raw, err = c.doRequest(ctx, http.MethodGet, "/api/v1/audios?all=true&fields=catalog", nil, true)
		}
	}
	if err != nil {
		return nil, err
	}
	out := make(map[string]int64)
	var top any
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, fmt.Errorf("decode wavelink catalog: %w", err)
	}
	var items []any
	switch v := top.(type) {
	case []any:
		items = v
	case map[string]any:
		switch d := v["data"].(type) {
		case []any:
			items = d
		case map[string]any:
			if arr, ok := d["audios"].([]any); ok {
				items = arr
			} else if arr, ok := d["items"].([]any); ok {
				items = arr
			}
		}
		if len(items) == 0 {
			if arr, ok := v["audios"].([]any); ok {
				items = arr
			}
		}
	}
	if items == nil {
		return nil, fmt.Errorf("unrecognized WaveLink catalog")
	}
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("invalid WaveLink catalog entry")
		}
		vid, _ := m["youtubeVideoId"].(string)
		if strings.TrimSpace(vid) == "" {
			vid, _ = m["youtube_video_id"].(string)
		}
		vid = strings.TrimSpace(vid)
		if vid == "" {
			continue
		}
		var aid int64
		if idFloat, ok := m["id"].(float64); ok {
			aid = int64(idFloat)
		}
		out[vid] = aid
	}
	return out, nil
}

// GetStats returns WaveLink library stats from /api/v1/stats.
func (c *WaveLinkClient) GetStats(ctx context.Context) (json.RawMessage, error) {
	raw, err := c.doRequest(ctx, http.MethodGet, "/api/v1/stats", nil, false)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}
