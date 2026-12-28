package mcpeco

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/pkg/httputil"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

const (
	CloudreveWebURL          = "https://cloudreve.stephen.id.vn"
	CloudreveTailscaleURL    = "https://homeserver310306.tail0c1b53.ts.net"
	CloudreveLocalDefaultURL = "http://127.0.0.1:5212"
	CloudreveSensitivePrefix = "/99-Rieng-Tu"
	CloudreveDefaultChunkSz  = int64(25 * 1024 * 1024)
	CloudreveMaxURLBytes     = int64(50 * 1024 * 1024)
	CloudreveFileTypeFolder  = 1
)

var (
	ErrCloudreveSensitivePath = errors.New("thao tác bị chặn đối với thư mục/tệp nhạy cảm (/99-Rieng-Tu hoặc chứa thông tin bảo mật); vui lòng mở trực tiếp trên web Cloudreve")
	cloudreveSensitiveNameRe  = regexp.MustCompile(`(?i)(cccd|cmnd|passport|ho-chieu|password|mat-?khau|secret|master\.key|vault\.enc|recovery-?code|seed-?phrase|private-?key|\.pem$|\.p12$)`)
)

// CloudreveItem represents a normalized file or folder entry returned by Cloudreve v4.
type CloudreveItem struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Path       string `json:"path"`
	URI        string `json:"uri"`
	Type       string `json:"type"` // "file" | "folder"
	Size       int64  `json:"size"`
	Shared     bool   `json:"shared,omitempty"`
	Sensitive  bool   `json:"sensitive,omitempty"`
	UpdatedAt  string `json:"updated_at,omitempty"`
	CreatedAt  string `json:"created_at,omitempty"`
	WebURL     string `json:"web_url,omitempty"`
	PreviewMsg string `json:"preview_msg,omitempty"`
}

// CloudreveListResult summarizes a directory listing from Cloudreve v4.
type CloudreveListResult struct {
	Path         string          `json:"path"`
	URI          string          `json:"uri"`
	Count        int             `json:"count"`
	Items        []CloudreveItem `json:"items"`
	WebURL       string          `json:"web_url"`
	TailscaleURL string          `json:"tailscale_url"`
}

// CloudreveShare represents a share link returned by Cloudreve v4.
type CloudreveShare struct {
	ID              string `json:"id"`
	URL             string `json:"url"`
	SourceName      string `json:"source_name,omitempty"`
	IsPrivate       bool   `json:"is_private,omitempty"`
	Password        string `json:"password,omitempty"`
	RemainDownloads int    `json:"remain_downloads,omitempty"`
	Expires         string `json:"expires,omitempty"`
	Note            string `json:"note,omitempty"`
}

// CloudreveCapacity holds user storage quota usage.
type CloudreveCapacity struct {
	Total int64 `json:"total"`
	Used  int64 `json:"used"`
	Free  int64 `json:"free"`
}

// CloudreveTokenPair holds refreshed Cloudreve access/refresh tokens.
type CloudreveTokenPair struct {
	AccessToken    string    `json:"access_token"`
	RefreshToken   string    `json:"refresh_token"`
	AccessExpires  time.Time `json:"access_expires"`
	RefreshExpires time.Time `json:"refresh_expires"`
}

// CloudreveClient communicates with Cloudreve v4 over loopback HTTP with low-RAM streaming uploads.
type CloudreveClient struct {
	vault   *vault.Vault
	http    *http.Client
	mu      sync.Mutex
	token   string
	baseURL string
	expires time.Time
}

// NewCloudreveClient constructs a Cloudreve v4 client backed by the encrypted Vault.
func NewCloudreveClient(v *vault.Vault) *CloudreveClient {
	return &CloudreveClient{
		vault: v,
		http:  httputil.NewLowMemClient(90 * time.Second),
	}
}

// NormalizeCloudreveURI converts a relative or absolute path into canonical `cloudreve://my/...` format.
// It rejects parent directory traversal (`..`) and normalizes separators.
func NormalizeCloudreveURI(raw string) (string, string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "/" || s == "cloudreve://my" || s == "cloudreve://my/" {
		return "/", "cloudreve://my", nil
	}
	if strings.HasPrefix(strings.ToLower(s), "cloudreve://my/") {
		s = s[len("cloudreve://my"):]
	} else if strings.Contains(s, "://") {
		return "", "", fmt.Errorf("chỉ hỗ trợ đường dẫn nội bộ cloudreve://my/...: %q", raw)
	}
	s = strings.ReplaceAll(s, "\\", "/")
	for _, seg := range strings.Split(s, "/") {
		if seg == ".." {
			return "", "", fmt.Errorf("đường dẫn không hợp lệ (chứa '..'): %q", raw)
		}
	}
	cleaned := path.Clean("/" + s)
	if cleaned == "/" {
		return "/", "cloudreve://my", nil
	}
	return cleaned, "cloudreve://my" + cleaned, nil
}

// IsSensitiveCloudrevePath returns true for files inside /99-Rieng-Tu or matching sensitive filenames.
func IsSensitiveCloudrevePath(filePath, name string) bool {
	norm := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(filePath), "\\", "/"))
	normPrefix := strings.ToLower(CloudreveSensitivePrefix)
	if norm == normPrefix || strings.HasPrefix(norm, normPrefix+"/") {
		return true
	}
	if name != "" && cloudreveSensitiveNameRe.MatchString(name) {
		return true
	}
	base := path.Base(norm)
	if base != "/" && base != "." && cloudreveSensitiveNameRe.MatchString(base) {
		return true
	}
	return false
}

// ValidateCloudreveStagingPath verifies localPath is a regular file strictly inside an allowlisted staging directory.
func ValidateCloudreveStagingPath(localPath string) (string, error) {
	raw := strings.TrimSpace(localPath)
	if raw == "" {
		return "", errors.New("local_path is required")
	}
	absPath, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("invalid local_path: %w", err)
	}
	realPath, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return "", fmt.Errorf("không thể truy cập tệp %q: %w", raw, err)
	}
	info, err := os.Stat(realPath)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("local_path %q là thư mục, không phải tệp", raw)
	}

	var allowedRoots []string
	if envRoots := strings.TrimSpace(os.Getenv("FXZ_CLOUDREVE_STAGING_DIRS")); envRoots != "" {
		for _, part := range strings.Split(envRoots, string(os.PathListSeparator)) {
			if p := strings.TrimSpace(part); p != "" {
				allowedRoots = append(allowedRoots, p)
			}
		}
	} else {
		allowedRoots = []string{
			"/opt/harness-agent/data/media",
			"/opt/harness-agent/data/picoclaw-media",
			"/tmp/picoclaw",
			"/tmp/fxz-staging",
			os.TempDir(),
		}
	}

	for _, root := range allowedRoots {
		absRoot, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		realRoot, err := filepath.EvalSymlinks(absRoot)
		if err != nil {
			realRoot = absRoot
		}
		rel, err := filepath.Rel(realRoot, realPath)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return realPath, nil
		}
	}
	return "", fmt.Errorf("local_path %q nằm ngoài thư mục staging cho phép (FXZ_CLOUDREVE_STAGING_DIRS)", raw)
}

func (c *CloudreveClient) baseURLOrDefault() string {
	if c.vault != nil {
		if acc, err := c.vault.GetCloudreveAccount(); err == nil && strings.TrimSpace(acc.BaseURL) != "" {
			return strings.TrimRight(strings.TrimSpace(acc.BaseURL), "/")
		}
	}
	if envURL := strings.TrimRight(strings.TrimSpace(os.Getenv("CLOUDREVE_BASE_URL")), "/"); envURL != "" {
		return envURL
	}
	return CloudreveLocalDefaultURL
}

// Ping checks Cloudreve health via GET /api/v4/site/ping and returns the version string.
func (c *CloudreveClient) Ping(ctx context.Context) (string, error) {
	baseURL := c.baseURLOrDefault()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/v4/site/ping", nil)
	if err != nil {
		return "", err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("cloudreve ping failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("cloudreve ping HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	data, err := unwrapCloudreveEnvelope(raw)
	if err != nil {
		return "", err
	}
	var ver string
	if err := json.Unmarshal(data, &ver); err != nil {
		return strings.Trim(string(data), `"`), nil
	}
	return ver, nil
}

// RefreshTokens calls POST /api/v4/session/token/refresh using refreshToken.
func (c *CloudreveClient) RefreshTokens(ctx context.Context, baseURL, refreshToken string) (CloudreveTokenPair, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = CloudreveLocalDefaultURL
	}
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return CloudreveTokenPair{}, errors.New("refresh_token is required")
	}
	body, _ := json.Marshal(map[string]string{"refresh_token": refreshToken})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v4/session/token/refresh", bytes.NewReader(body))
	if err != nil {
		return CloudreveTokenPair{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return CloudreveTokenPair{}, fmt.Errorf("cloudreve refresh token request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	if err != nil {
		return CloudreveTokenPair{}, err
	}
	if resp.StatusCode >= 300 {
		return CloudreveTokenPair{}, fmt.Errorf("cloudreve refresh HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	data, err := unwrapCloudreveEnvelope(raw)
	if err != nil {
		return CloudreveTokenPair{}, err
	}
	var pair CloudreveTokenPair
	if err := json.Unmarshal(data, &pair); err != nil {
		return CloudreveTokenPair{}, fmt.Errorf("decode cloudreve token pair: %w", err)
	}
	if pair.AccessToken == "" {
		return CloudreveTokenPair{}, errors.New("cloudreve refresh succeeded but access_token missing")
	}
	return pair, nil
}

// ExchangeOAuthCode swaps a Cloudreve v4 OAuth2 authorization code (with optional PKCE code_verifier)
// via POST /api/v4/session/oauth/token and returns the normalized token pair.
func (c *CloudreveClient) ExchangeOAuthCode(ctx context.Context, baseURL, clientID, clientSecret, code, redirectURI, codeVerifier string) (CloudreveTokenPair, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = CloudreveLocalDefaultURL
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("client_id", strings.TrimSpace(clientID))
	if s := strings.TrimSpace(clientSecret); s != "" {
		form.Set("client_secret", s)
	}
	form.Set("code", strings.TrimSpace(code))
	if r := strings.TrimSpace(redirectURI); r != "" {
		form.Set("redirect_uri", r)
	}
	if v := strings.TrimSpace(codeVerifier); v != "" {
		form.Set("code_verifier", v)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v4/session/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return CloudreveTokenPair{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return CloudreveTokenPair{}, fmt.Errorf("cloudreve oauth token exchange: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	if err != nil {
		return CloudreveTokenPair{}, err
	}
	if resp.StatusCode >= 300 {
		return CloudreveTokenPair{}, fmt.Errorf("cloudreve oauth HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	payload := raw
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 {
		var env struct {
			Code *int            `json:"code"`
			Msg  string          `json:"msg"`
			Data json.RawMessage `json:"data"`
		}
		if json.Unmarshal(trimmed, &env) == nil && env.Code != nil {
			if *env.Code != 0 {
				return CloudreveTokenPair{}, fmt.Errorf("cloudreve oauth lỗi (%d): %s", *env.Code, env.Msg)
			}
			if len(env.Data) > 0 {
				payload = env.Data
			}
		}
	}

	var out struct {
		AccessToken           string `json:"access_token"`
		RefreshToken          string `json:"refresh_token"`
		ExpiresIn             int64  `json:"expires_in"`
		RefreshTokenExpiresIn int64  `json:"refresh_token_expires_in"`
		AccessExpires         string `json:"access_expires"`
		RefreshExpires        string `json:"refresh_expires"`
		Error                 string `json:"error"`
		ErrorDescription      string `json:"error_description"`
	}
	if err := json.Unmarshal(payload, &out); err != nil {
		return CloudreveTokenPair{}, fmt.Errorf("decode cloudreve oauth response: %w", err)
	}
	if out.Error != "" {
		return CloudreveTokenPair{}, fmt.Errorf("cloudreve oauth error: %s (%s)", out.Error, out.ErrorDescription)
	}
	if out.AccessToken == "" {
		return CloudreveTokenPair{}, errors.New("cloudreve oauth succeeded but access_token missing")
	}

	now := time.Now().UTC()
	pair := CloudreveTokenPair{
		AccessToken:  out.AccessToken,
		RefreshToken: out.RefreshToken,
	}
	if t, err := time.Parse(time.RFC3339, out.AccessExpires); err == nil {
		pair.AccessExpires = t
	} else if out.ExpiresIn > 0 {
		pair.AccessExpires = now.Add(time.Duration(out.ExpiresIn) * time.Second)
	} else {
		pair.AccessExpires = now.Add(1 * time.Hour)
	}
	if t, err := time.Parse(time.RFC3339, out.RefreshExpires); err == nil {
		pair.RefreshExpires = t
	} else if out.RefreshTokenExpiresIn > 0 {
		pair.RefreshExpires = now.Add(time.Duration(out.RefreshTokenExpiresIn) * time.Second)
	} else if pair.RefreshToken != "" {
		pair.RefreshExpires = now.Add(90 * 24 * time.Hour)
	}
	return pair, nil
}

// VerifyAccessToken checks GET /api/v4/user/me using the provided bearer access token and returns user email.
func (c *CloudreveClient) VerifyAccessToken(ctx context.Context, baseURL, accessToken string) (string, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = CloudreveLocalDefaultURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/v4/user/me", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(accessToken))
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("cloudreve /user/me HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	data, err := unwrapCloudreveEnvelope(raw)
	if err != nil {
		return "", err
	}
	var u struct {
		Email string `json:"email"`
	}
	_ = json.Unmarshal(data, &u)
	return u.Email, nil
}

func (c *CloudreveClient) authToken(ctx context.Context, forceRefresh bool) (string, string, error) {
	if c.vault == nil {
		return "", "", errors.New("vault chưa khởi tạo")
	}
	c.mu.Lock()
	if !forceRefresh && c.token != "" && time.Now().Before(c.expires) {
		tok, bu := c.token, c.baseURL
		c.mu.Unlock()
		return tok, bu, nil
	}
	c.mu.Unlock()

	acc, err := c.vault.GetCloudreveAccount()
	if err != nil {
		return "", "", fmt.Errorf("chưa kết nối Cloudreve (dùng lệnh /cr-connect hoặc /fxz → Kho tài liệu Cloudreve): %w", err)
	}
	baseURL := strings.TrimRight(strings.TrimSpace(acc.BaseURL), "/")
	if baseURL == "" {
		baseURL = CloudreveLocalDefaultURL
	}

	if !forceRefresh && acc.AccessToken != "" {
		if acc.AccessExpires != "" {
			if exp, perr := time.Parse(time.RFC3339, acc.AccessExpires); perr == nil && time.Now().Add(2*time.Minute).Before(exp) {
				c.mu.Lock()
				c.token = acc.AccessToken
				c.baseURL = baseURL
				c.expires = exp.Add(-1 * time.Minute)
				c.mu.Unlock()
				return acc.AccessToken, baseURL, nil
			}
		} else if acc.RefreshToken == "" {
			c.mu.Lock()
			c.token = acc.AccessToken
			c.baseURL = baseURL
			c.expires = time.Now().Add(15 * time.Minute)
			c.mu.Unlock()
			return acc.AccessToken, baseURL, nil
		}
	}

	if acc.RefreshToken == "" {
		if acc.AccessToken != "" && !forceRefresh {
			return acc.AccessToken, baseURL, nil
		}
		return "", baseURL, errors.New("token Cloudreve đã hết hạn và không có refresh_token; vui lòng kết nối lại bằng /cr-connect")
	}

	pair, err := c.RefreshTokens(ctx, baseURL, acc.RefreshToken)
	if err != nil {
		return "", baseURL, err
	}
	expAt := pair.AccessExpires
	if expAt.IsZero() {
		expAt = time.Now().Add(1 * time.Hour)
	}
	rexpStr := ""
	if !pair.RefreshExpires.IsZero() {
		rexpStr = pair.RefreshExpires.UTC().Format(time.RFC3339)
	}
	_ = c.vault.UpdateCloudreveTokens(pair.AccessToken, pair.RefreshToken, expAt.UTC().Format(time.RFC3339), rexpStr)

	c.mu.Lock()
	c.token = pair.AccessToken
	c.baseURL = baseURL
	c.expires = expAt.Add(-1 * time.Minute)
	c.mu.Unlock()
	return pair.AccessToken, baseURL, nil
}

func (c *CloudreveClient) doJSON(ctx context.Context, method, endpoint string, reqBody any) (json.RawMessage, error) {
	var bodyBytes []byte
	if reqBody != nil {
		var err error
		bodyBytes, err = json.Marshal(reqBody)
		if err != nil {
			return nil, fmt.Errorf("marshal cloudreve request: %w", err)
		}
	}

	for attempt := 0; attempt < 2; attempt++ {
		tok, baseURL, err := c.authToken(ctx, attempt > 0)
		if err != nil {
			return nil, err
		}
		var reader io.Reader
		if bodyBytes != nil {
			reader = bytes.NewReader(bodyBytes)
		}
		req, err := http.NewRequestWithContext(ctx, method, baseURL+endpoint, reader)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		if bodyBytes != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, err
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read cloudreve %s %s response: %w", method, endpoint, readErr)
		}
		if resp.StatusCode == http.StatusUnauthorized {
			c.mu.Lock()
			c.token = ""
			c.mu.Unlock()
			if attempt == 0 {
				continue
			}
		}
		if resp.StatusCode >= 300 {
			return nil, fmt.Errorf("cloudreve %s %s HTTP %d: %s", method, endpoint, resp.StatusCode, strings.TrimSpace(string(raw)))
		}
		// Cloudreve v4 uses HTTP 200 with code=401 (CodeCheckLogin) or 40100+ for expired/invalid tokens.
		var env struct {
			Code int             `json:"code"`
			Data json.RawMessage `json:"data"`
			Msg  string          `json:"msg"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			return nil, fmt.Errorf("decode cloudreve envelope: %w", err)
		}
		if (env.Code == 401 || env.Code == 40100) && attempt == 0 {
			c.mu.Lock()
			c.token = ""
			c.mu.Unlock()
			continue
		}
		if env.Code != 0 {
			return nil, fmt.Errorf("cloudreve API error (%d): %s", env.Code, env.Msg)
		}
		return env.Data, nil
	}
	return nil, fmt.Errorf("cloudreve %s %s exceeded retry attempts", method, endpoint)
}

func unwrapCloudreveEnvelope(raw []byte) (json.RawMessage, error) {
	var env struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
		Msg  string          `json:"msg"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("decode cloudreve response: %w", err)
	}
	if env.Code != 0 {
		return nil, fmt.Errorf("cloudreve API error (%d): %s", env.Code, env.Msg)
	}
	return env.Data, nil
}

// GetCapacity returns Cloudreve user storage quota usage.
func (c *CloudreveClient) GetCapacity(ctx context.Context) (CloudreveCapacity, error) {
	data, err := c.doJSON(ctx, http.MethodGet, "/api/v4/user/capacity", nil)
	if err != nil {
		return CloudreveCapacity{}, err
	}
	var capRes CloudreveCapacity
	if err := json.Unmarshal(data, &capRes); err != nil {
		return CloudreveCapacity{}, err
	}
	if capRes.Total >= capRes.Used {
		capRes.Free = capRes.Total - capRes.Used
	}
	return capRes, nil
}

// ListStoragePools returns isolated storage pools (admin scope required).
func (c *CloudreveClient) ListStoragePools(ctx context.Context) (json.RawMessage, error) {
	return c.doJSON(ctx, http.MethodGet, "/api/v4/admin/storage-pools", nil)
}

// ListDir lists files and folders at dirPath.
func (c *CloudreveClient) ListDir(ctx context.Context, dirPath string, page, pageSize int, orderBy, orderDir string) (CloudreveListResult, error) {
	normPath, uri, err := NormalizeCloudreveURI(dirPath)
	if err != nil {
		return CloudreveListResult{}, err
	}
	if page < 0 {
		page = 0
	}
	if pageSize <= 0 || pageSize > 50 {
		pageSize = 30
	}
	q := url.Values{}
	q.Set("uri", uri)
	q.Set("page", fmt.Sprintf("%d", page))
	q.Set("page_size", fmt.Sprintf("%d", pageSize))
	if strings.TrimSpace(orderBy) != "" {
		q.Set("order_by", strings.TrimSpace(orderBy))
	}
	if strings.TrimSpace(orderDir) != "" {
		q.Set("order_direction", strings.TrimSpace(orderDir))
	}
	data, err := c.doJSON(ctx, http.MethodGet, "/api/v4/file?"+q.Encode(), nil)
	if err != nil {
		return CloudreveListResult{}, err
	}
	var rawResp struct {
		Files []struct {
			ID        string    `json:"id"`
			Name      string    `json:"name"`
			Type      int       `json:"type"`
			Size      int64     `json:"size"`
			Path      string    `json:"path"`
			Shared    bool      `json:"shared"`
			CreatedAt time.Time `json:"created_at"`
			UpdatedAt time.Time `json:"updated_at"`
		} `json:"files"`
	}
	if err := json.Unmarshal(data, &rawResp); err != nil {
		return CloudreveListResult{}, fmt.Errorf("decode cloudreve list response: %w", err)
	}

	items := make([]CloudreveItem, 0, len(rawResp.Files))
	for _, f := range rawResp.Files {
		itemPath := path.Join(normPath, f.Name)
		if normPath == "/" {
			itemPath = "/" + f.Name
		}
		if f.Path != "" {
			if p, _, perr := NormalizeCloudreveURI(f.Path); perr == nil {
				if p == "/" {
					itemPath = "/" + f.Name
				} else if !strings.HasSuffix(p, "/"+f.Name) {
					itemPath = path.Join(p, f.Name)
				} else {
					itemPath = p
				}
			}
		}
		_, itemURI, _ := NormalizeCloudreveURI(itemPath)
		kind := "file"
		if f.Type == CloudreveFileTypeFolder {
			kind = "folder"
		}
		sens := IsSensitiveCloudrevePath(itemPath, f.Name)
		item := CloudreveItem{
			ID:        f.ID,
			Name:      f.Name,
			Path:      itemPath,
			URI:       itemURI,
			Type:      kind,
			Size:      f.Size,
			Shared:    f.Shared,
			Sensitive: sens,
			WebURL:    CloudreveWebURL + "/home?path=" + url.QueryEscape(itemPath),
		}
		if !f.UpdatedAt.IsZero() {
			item.UpdatedAt = f.UpdatedAt.UTC().Format(time.RFC3339)
		}
		if !f.CreatedAt.IsZero() {
			item.CreatedAt = f.CreatedAt.UTC().Format(time.RFC3339)
		}
		if sens {
			item.PreviewMsg = "[ĐƯỜNG DẪN NHẠY CẢM - Mở trực tiếp trên Cloudreve Web qua Cloudflare Access]"
		}
		items = append(items, item)
	}

	return CloudreveListResult{
		Path:         normPath,
		URI:          uri,
		Count:        len(items),
		Items:        items,
		WebURL:       CloudreveWebURL + "/home?path=" + url.QueryEscape(normPath),
		TailscaleURL: CloudreveTailscaleURL + "/home?path=" + url.QueryEscape(normPath),
	}, nil
}

// SearchFiles tries Cloudreve's full-text search first and falls back to bounded BFS name matching if FTS is disabled.
func (c *CloudreveClient) SearchFiles(ctx context.Context, query string, offset int) ([]CloudreveItem, string, error) {
	kw := strings.TrimSpace(query)
	if kw == "" {
		return nil, "", errors.New("query is required")
	}
	if offset < 0 {
		offset = 0
	}
	q := url.Values{}
	q.Set("query", kw)
	q.Set("offset", fmt.Sprintf("%d", offset))
	data, err := c.doJSON(ctx, http.MethodGet, "/api/v4/file/search?"+q.Encode(), nil)
	if err == nil {
		var fts struct {
			Hits []struct {
				File struct {
					ID        string    `json:"id"`
					Name      string    `json:"name"`
					Type      int       `json:"type"`
					Size      int64     `json:"size"`
					Path      string    `json:"path"`
					Shared    bool      `json:"shared"`
					UpdatedAt time.Time `json:"updated_at"`
				} `json:"file"`
				Content string `json:"content"`
			} `json:"hits"`
		}
		if json.Unmarshal(data, &fts) == nil {
			out := make([]CloudreveItem, 0, len(fts.Hits))
			for _, h := range fts.Hits {
				itemPath := h.File.Path
				if itemPath == "" {
					itemPath = "/" + h.File.Name
				}
				p, uri, _ := NormalizeCloudreveURI(itemPath)
				kind := "file"
				if h.File.Type == CloudreveFileTypeFolder {
					kind = "folder"
				}
				sens := IsSensitiveCloudrevePath(p, h.File.Name)
				preview := h.Content
				if sens {
					preview = "[ĐÃ ẨN - Dữ liệu nhạy cảm]"
				} else if r := []rune(preview); len(r) > 160 {
					preview = string(r[:160]) + "..."
				}
				it := CloudreveItem{
					ID:         h.File.ID,
					Name:       h.File.Name,
					Path:       p,
					URI:        uri,
					Type:       kind,
					Size:       h.File.Size,
					Shared:     h.File.Shared,
					Sensitive:  sens,
					WebURL:     CloudreveWebURL + "/home?path=" + url.QueryEscape(p),
					PreviewMsg: preview,
				}
				if !h.File.UpdatedAt.IsZero() {
					it.UpdatedAt = h.File.UpdatedAt.UTC().Format(time.RFC3339)
				}
				out = append(out, it)
			}
			return out, "fts", nil
		}
	}

	// Bounded BFS fallback by filename when FTS is disabled on low-RAM server.
	kwLower := strings.ToLower(kw)
	queue := []string{"/"}
	var matched []CloudreveItem
	visited := 0
	const maxDirs = 20
	for len(queue) > 0 && visited < maxDirs && len(matched) < 30 {
		dir := queue[0]
		queue = queue[1:]
		if IsSensitiveCloudrevePath(dir, "") {
			continue
		}
		visited++
		res, lerr := c.ListDir(ctx, dir, 0, 50, "", "")
		if lerr != nil {
			continue
		}
		for _, it := range res.Items {
			if strings.Contains(strings.ToLower(it.Name), kwLower) {
				matched = append(matched, it)
				if len(matched) >= 30 {
					break
				}
			}
			if it.Type == "folder" && !it.Sensitive && len(queue)+visited < maxDirs*2 {
				queue = append(queue, it.Path)
			}
		}
	}
	return matched, "bfs_name_scan", nil
}

// GetFileInfo retrieves extended file/folder metadata by path.
func (c *CloudreveClient) GetFileInfo(ctx context.Context, filePath string) (json.RawMessage, error) {
	normPath, uri, err := NormalizeCloudreveURI(filePath)
	if err != nil {
		return nil, err
	}
	if IsSensitiveCloudrevePath(normPath, "") {
		return nil, ErrCloudreveSensitivePath
	}
	q := url.Values{}
	q.Set("uri", uri)
	q.Set("extended", "true")
	q.Set("folder_summary", "true")
	return c.doJSON(ctx, http.MethodGet, "/api/v4/file/info?"+q.Encode(), nil)
}

// CreateFolder creates a folder at folderPath (idempotent if it already exists).
func (c *CloudreveClient) CreateFolder(ctx context.Context, folderPath string) (CloudreveItem, error) {
	normPath, uri, err := NormalizeCloudreveURI(folderPath)
	if err != nil {
		return CloudreveItem{}, err
	}
	if normPath == "/" {
		return CloudreveItem{}, errors.New("không thể tạo thư mục gốc '/'")
	}
	data, err := c.doJSON(ctx, http.MethodPost, "/api/v4/file/create", map[string]any{
		"uri":             uri,
		"type":            "folder",
		"err_on_conflict": false,
	})
	if err != nil {
		return CloudreveItem{}, err
	}
	var f struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	_ = json.Unmarshal(data, &f)
	if f.Name == "" {
		f.Name = path.Base(normPath)
	}
	return CloudreveItem{
		ID:     f.ID,
		Name:   f.Name,
		Path:   normPath,
		URI:    uri,
		Type:   "folder",
		WebURL: CloudreveWebURL + "/home?path=" + url.QueryEscape(normPath),
	}, nil
}

// RenameFile renames a file or folder.
func (c *CloudreveClient) RenameFile(ctx context.Context, filePath, newName string) (CloudreveItem, error) {
	normPath, uri, err := NormalizeCloudreveURI(filePath)
	if err != nil {
		return CloudreveItem{}, err
	}
	newName = strings.TrimSpace(newName)
	if newName == "" || strings.ContainsAny(newName, `/\`) || newName == ".." {
		return CloudreveItem{}, fmt.Errorf("tên mới không hợp lệ: %q", newName)
	}
	if normPath == "/" {
		return CloudreveItem{}, errors.New("không thể đổi tên thư mục gốc '/'")
	}
	data, err := c.doJSON(ctx, http.MethodPost, "/api/v4/file/rename", map[string]any{
		"uri":      uri,
		"new_name": newName,
	})
	if err != nil {
		return CloudreveItem{}, err
	}
	var f struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	_ = json.Unmarshal(data, &f)
	newPath := path.Join(path.Dir(normPath), newName)
	_, newURI, _ := NormalizeCloudreveURI(newPath)
	return CloudreveItem{ID: f.ID, Name: newName, Path: newPath, URI: newURI}, nil
}

// MoveOrCopy moves or copies one or more files/folders into dstDir.
func (c *CloudreveClient) MoveOrCopy(ctx context.Context, srcPaths []string, dstDir string, isCopy bool) error {
	if len(srcPaths) == 0 {
		return errors.New("cần ít nhất 1 đường dẫn nguồn")
	}
	_, dstURI, err := NormalizeCloudreveURI(dstDir)
	if err != nil {
		return err
	}
	uris := make([]string, 0, len(srcPaths))
	for _, p := range srcPaths {
		normP, uri, perr := NormalizeCloudreveURI(p)
		if perr != nil {
			return perr
		}
		if normP == "/" {
			return errors.New("không thể di chuyển thư mục gốc '/'")
		}
		uris = append(uris, uri)
	}
	_, err = c.doJSON(ctx, http.MethodPost, "/api/v4/file/move", map[string]any{
		"uris": uris,
		"dst":  dstURI,
		"copy": isCopy,
	})
	return err
}

// GetDownloadURL returns a temporary signed preview/download URL (blocked for sensitive paths).
func (c *CloudreveClient) GetDownloadURL(ctx context.Context, filePath string, asDownload bool) (string, string, error) {
	normPath, uri, err := NormalizeCloudreveURI(filePath)
	if err != nil {
		return "", "", err
	}
	if IsSensitiveCloudrevePath(normPath, "") {
		return "", "", ErrCloudreveSensitivePath
	}
	data, err := c.doJSON(ctx, http.MethodPost, "/api/v4/file/url", map[string]any{
		"uris":     []string{uri},
		"download": asDownload,
	})
	if err != nil {
		return "", "", err
	}
	var resp struct {
		URLs []struct {
			URL string `json:"url"`
		} `json:"urls"`
		Expires string `json:"expires"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return "", "", err
	}
	if len(resp.URLs) == 0 || resp.URLs[0].URL == "" {
		return "", "", errors.New("không nhận được URL tải từ Cloudreve")
	}
	return resp.URLs[0].URL, resp.Expires, nil
}

// UploadFromLocal streams a local allowlisted staging file to Cloudreve using sequential chunked uploads.
func (c *CloudreveClient) UploadFromLocal(ctx context.Context, localPath, dstDir, targetName string) (CloudreveItem, error) {
	safePath, err := ValidateCloudreveStagingPath(localPath)
	if err != nil {
		return CloudreveItem{}, err
	}
	info, err := os.Stat(safePath)
	if err != nil {
		return CloudreveItem{}, err
	}
	fileName := strings.TrimSpace(targetName)
	if fileName == "" {
		fileName = filepath.Base(safePath)
	}
	fileName = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(fileName, "/", "_"), "\\", "_"))
	if fileName == "" || fileName == "." || fileName == ".." {
		return CloudreveItem{}, errors.New("tên tệp không hợp lệ")
	}
	normDir, _, err := NormalizeCloudreveURI(dstDir)
	if err != nil {
		return CloudreveItem{}, err
	}
	dstPath := path.Join(normDir, fileName)
	if normDir == "/" {
		dstPath = "/" + fileName
	}
	_, dstURI, err := NormalizeCloudreveURI(dstPath)
	if err != nil {
		return CloudreveItem{}, err
	}

	// Ensure destination parent folder exists.
	if normDir != "/" {
		_, _ = c.CreateFolder(ctx, normDir)
	}

	// Handle zero-byte files cleanly.
	if info.Size() == 0 {
		data, err := c.doJSON(ctx, http.MethodPost, "/api/v4/file/create", map[string]any{
			"uri":             dstURI,
			"type":            "file",
			"err_on_conflict": false,
		})
		if err != nil {
			return CloudreveItem{}, err
		}
		var f struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(data, &f)
		return CloudreveItem{
			ID:     f.ID,
			Name:   fileName,
			Path:   dstPath,
			URI:    dstURI,
			Type:   "file",
			Size:   0,
			WebURL: CloudreveWebURL + "/home?path=" + url.QueryEscape(normDir),
		}, nil
	}

	mimeType := mime.TypeByExtension(strings.ToLower(filepath.Ext(fileName)))
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}

	// 1. Create upload session.
	sessData, err := c.doJSON(ctx, http.MethodPut, "/api/v4/file/upload", map[string]any{
		"uri":       dstURI,
		"size":      info.Size(),
		"mime_type": mimeType,
	})
	if err != nil {
		return CloudreveItem{}, fmt.Errorf("create upload session: %w", err)
	}
	var sess struct {
		SessionID string `json:"session_id"`
		ChunkSize int64  `json:"chunk_size"`
	}
	if err := json.Unmarshal(sessData, &sess); err != nil {
		return CloudreveItem{}, fmt.Errorf("decode upload session: %w", err)
	}
	if sess.SessionID == "" {
		return CloudreveItem{}, errors.New("cloudreve không trả về session_id")
	}
	chunkSize := sess.ChunkSize
	if chunkSize <= 0 {
		chunkSize = info.Size()
	}

	f, err := os.Open(safePath)
	if err != nil {
		return CloudreveItem{}, err
	}
	defer func() { _ = f.Close() }()

	totalSize := info.Size()
	numChunks := int((totalSize + chunkSize - 1) / chunkSize)
	tok, baseURL, err := c.authToken(ctx, false)
	if err != nil {
		return CloudreveItem{}, err
	}

	// 2. Upload chunks sequentially (concurrency = 1 for P6200 RAM safety).
	for idx := 0; idx < numChunks; idx++ {
		offset := int64(idx) * chunkSize
		partLen := chunkSize
		if offset+partLen > totalSize {
			partLen = totalSize - offset
		}
		endpoint := fmt.Sprintf("%s/api/v4/file/upload/%s/%d", baseURL, url.PathEscape(sess.SessionID), idx)
		if err := c.uploadChunkWithRetry(ctx, endpoint, tok, f, offset, partLen); err != nil {
			// Best-effort cancel session on failure.
			_, _ = c.doJSON(ctx, http.MethodDelete, "/api/v4/file/upload", map[string]any{
				"id":  sess.SessionID,
				"uri": dstURI,
			})
			return CloudreveItem{}, fmt.Errorf("upload chunk %d/%d: %w", idx+1, numChunks, err)
		}
	}

	return CloudreveItem{
		Name:   fileName,
		Path:   dstPath,
		URI:    dstURI,
		Type:   "file",
		Size:   totalSize,
		WebURL: CloudreveWebURL + "/home?path=" + url.QueryEscape(normDir),
	}, nil
}

func (c *CloudreveClient) uploadChunkWithRetry(ctx context.Context, endpoint, tok string, f *os.File, offset, partLen int64) error {
	for attempt := 0; attempt < 2; attempt++ {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return err
		}
		body := io.LimitReader(f, partLen)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, body)
		if err != nil {
			return err
		}
		req.ContentLength = partLen
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/octet-stream")
		resp, err := c.http.Do(req)
		if err != nil {
			return err
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			newTok, _, rerr := c.authToken(ctx, true)
			if rerr == nil {
				tok = newTok
				continue
			}
		}
		if resp.StatusCode >= 300 {
			return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
		}
		if _, err := unwrapCloudreveEnvelope(raw); err != nil {
			return err
		}
		return nil
	}
	return errors.New("exceeded retry attempts")
}

// UploadFromURL safely fetches an external HTTP(S) file into a bounded temp file and streams it into Cloudreve.
func (c *CloudreveClient) UploadFromURL(ctx context.Context, rawURL, dstDir, targetName string, maxBytes int64) (CloudreveItem, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return CloudreveItem{}, fmt.Errorf("URL không hợp lệ: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return CloudreveItem{}, errors.New("chỉ hỗ trợ URL http/https")
	}
	if isBlockedRemoteHost(ctx, u.Hostname()) {
		return CloudreveItem{}, fmt.Errorf("từ chối tải URL nội bộ/riêng tư (SSRF guard): %s", u.Hostname())
	}
	if maxBytes <= 0 || maxBytes > CloudreveMaxURLBytes {
		maxBytes = CloudreveMaxURLBytes
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return CloudreveItem{}, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return CloudreveItem{}, fmt.Errorf("tải URL thất bại: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return CloudreveItem{}, fmt.Errorf("tải URL HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > maxBytes {
		return CloudreveItem{}, fmt.Errorf("tệp quá lớn (%d bytes, giới hạn %d bytes)", resp.ContentLength, maxBytes)
	}

	tmp, err := os.CreateTemp("", "fxz-cr-url-*")
	if err != nil {
		return CloudreveItem{}, err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()

	written, err := io.Copy(tmp, io.LimitReader(resp.Body, maxBytes+1))
	_ = tmp.Close()
	if err != nil {
		return CloudreveItem{}, err
	}
	if written > maxBytes {
		return CloudreveItem{}, fmt.Errorf("tệp vượt giới hạn dung lượng (%d bytes)", maxBytes)
	}
	fileName := strings.TrimSpace(targetName)
	if fileName == "" {
		base := path.Base(u.Path)
		if base == "" || base == "/" || base == "." {
			base = "download.bin"
		}
		fileName = base
	}
	return c.UploadFromLocal(ctx, tmpPath, dstDir, fileName)
}

func isBlockedRemoteHost(ctx context.Context, host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return isPrivateIP(ip)
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, h)
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		if isPrivateIP(addr.IP) {
			return true
		}
	}
	return false
}

func isPrivateIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
		return true
	}
	return false
}

// CreateShare creates a Cloudreve share link (blocked for sensitive paths).
func (c *CloudreveClient) CreateShare(ctx context.Context, filePath, password string, expireSeconds, maxDownloads int, note string) (string, error) {
	normPath, uri, err := NormalizeCloudreveURI(filePath)
	if err != nil {
		return "", err
	}
	if IsSensitiveCloudrevePath(normPath, "") {
		return "", ErrCloudreveSensitivePath
	}
	payload := map[string]any{
		"uri":        uri,
		"is_private": strings.TrimSpace(password) != "",
		"share_view": true,
	}
	if pw := strings.TrimSpace(password); pw != "" {
		payload["password"] = pw
	}
	if expireSeconds > 0 {
		payload["expire"] = expireSeconds
	}
	if maxDownloads > 0 {
		payload["downloads"] = maxDownloads
	}
	if n := strings.TrimSpace(note); n != "" {
		if r := []rune(n); len(r) > 100 {
			n = string(r[:100])
		}
		payload["note"] = n
	}
	data, err := c.doJSON(ctx, http.MethodPut, "/api/v4/share", payload)
	if err != nil {
		return "", err
	}
	var link string
	if err := json.Unmarshal(data, &link); err != nil {
		return strings.Trim(string(data), `"`), nil
	}
	return link, nil
}

// ListShares returns active share links for the connected account.
func (c *CloudreveClient) ListShares(ctx context.Context, pageSize int) ([]CloudreveShare, error) {
	if pageSize <= 0 || pageSize > 50 {
		pageSize = 20
	}
	data, err := c.doJSON(ctx, http.MethodGet, fmt.Sprintf("/api/v4/share?page_size=%d", pageSize), nil)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Shares []CloudreveShare `json:"shares"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, err
	}
	return resp.Shares, nil
}

// DeleteShare deletes a share link by hash ID.
func (c *CloudreveClient) DeleteShare(ctx context.Context, shareID string) error {
	id := strings.TrimSpace(shareID)
	if id == "" {
		return errors.New("share_id is required")
	}
	_, err := c.doJSON(ctx, http.MethodDelete, "/api/v4/share/"+url.PathEscape(id), nil)
	return err
}

// DeleteFiles deletes files or folders (soft-delete to Trash by default).
func (c *CloudreveClient) DeleteFiles(ctx context.Context, paths []string, skipSoftDelete bool) error {
	if len(paths) == 0 {
		return errors.New("cần ít nhất 1 đường dẫn để xóa")
	}
	uris := make([]string, 0, len(paths))
	for _, p := range paths {
		normP, uri, err := NormalizeCloudreveURI(p)
		if err != nil {
			return err
		}
		if normP == "/" {
			return errors.New("từ chối xóa thư mục gốc '/'")
		}
		uris = append(uris, uri)
	}
	_, err := c.doJSON(ctx, http.MethodDelete, "/api/v4/file", map[string]any{
		"uris":             uris,
		"skip_soft_delete": skipSoftDelete,
	})
	return err
}

// RestoreFiles restores soft-deleted items from Cloudreve Trash.
func (c *CloudreveClient) RestoreFiles(ctx context.Context, paths []string) error {
	if len(paths) == 0 {
		return errors.New("cần ít nhất 1 đường dẫn để khôi phục")
	}
	uris := make([]string, 0, len(paths))
	for _, p := range paths {
		_, uri, err := NormalizeCloudreveURI(p)
		if err != nil {
			return err
		}
		uris = append(uris, uri)
	}
	_, err := c.doJSON(ctx, http.MethodPost, "/api/v4/file/restore", map[string]any{
		"uris": uris,
	})
	return err
}

// EmptyTrash permanently deletes all items in the user's Trash bin.
func (c *CloudreveClient) EmptyTrash(ctx context.Context) error {
	_, err := c.doJSON(ctx, http.MethodDelete, "/api/v4/file/trash", nil)
	return err
}
