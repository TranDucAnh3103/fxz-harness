package mcpeco

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/seccrypto"
)

const NineRouterTailscaleURL = "http://100.123.94.61:20128"

// NineRouterConnection is a sanitized summary of a configured 9router-go connection.
type NineRouterConnection struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Name     string `json:"name"`
	Email    string `json:"email,omitempty"`
	AuthType string `json:"auth_type,omitempty"`
	IsActive bool   `json:"is_active"`
	Status   string `json:"status,omitempty"`
}

// NineRouterOAuthStart holds the state returned when starting a provider OAuth flow.
type NineRouterOAuthStart struct {
	Provider     string `json:"provider"`
	FlowType     string `json:"flow_type"` // google | authcode | pkce | device | cline
	AuthURL      string `json:"auth_url"`
	RedirectURI  string `json:"redirect_uri,omitempty"`
	State        string `json:"state,omitempty"`
	CodeVerifier string `json:"code_verifier,omitempty"`
	DeviceCode   string `json:"device_code,omitempty"`
	UserCode     string `json:"user_code,omitempty"`
	IntervalSec  int    `json:"interval_sec,omitempty"`
	ExpiresInSec int    `json:"expires_in_sec,omitempty"`
	PortalURL    string `json:"portal_url,omitempty"`
	DashboardURL string `json:"dashboard_url"`
}

func (c *NineRouterClient) loginClient(ctx context.Context) (*http.Client, error) {
	pw, err := readInitialPassword(c.envFile)
	if err != nil {
		return nil, err
	}
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Timeout: 20 * time.Second, Jar: jar}

	loginBody, _ := json.Marshal(map[string]string{"password": pw})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/auth/login", bytes.NewReader(loginBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("9router login: %w", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("9router login HTTP %d", resp.StatusCode)
	}
	return client, nil
}

func (c *NineRouterClient) doAuthJSON(ctx context.Context, method, path string, body any) ([]byte, int, error) {
	client, err := c.loginClient(ctx)
	if err != nil {
		return nil, 0, err
	}
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rdr)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	return raw, resp.StatusCode, nil
}

// ListConnections returns all provider connections currently configured in 9router-go.
func (c *NineRouterClient) ListConnections(ctx context.Context) ([]NineRouterConnection, error) {
	raw, status, err := c.doAuthJSON(ctx, http.MethodGet, "/api/connections", nil)
	if err != nil {
		return nil, err
	}
	if status >= 300 {
		return nil, fmt.Errorf("9router list connections HTTP %d: %s", status, strings.TrimSpace(string(raw)))
	}
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err != nil {
		var env map[string]any
		if e2 := json.Unmarshal(raw, &env); e2 == nil {
			if list, ok := env["connections"].([]any); ok {
				for _, it := range list {
					if m, ok := it.(map[string]any); ok {
						rows = append(rows, m)
					}
				}
			}
		} else {
			return nil, err
		}
	}
	out := make([]NineRouterConnection, 0, len(rows))
	for _, m := range rows {
		id, _ := m["id"].(string)
		if id == "" {
			continue
		}
		conn := NineRouterConnection{
			ID:       id,
			Provider: strField(m, "provider"),
			Name:     strField(m, "name"),
			Email:    strField(m, "email"),
			AuthType: strField(m, "authType"),
			Status:   strField(m, "testStatus"),
			IsActive: true,
		}
		switch v := m["isActive"].(type) {
		case bool:
			conn.IsActive = v
		case float64:
			conn.IsActive = v != 0
		}
		out = append(out, conn)
	}
	return out, nil
}

// AddAPIKeyConnection creates a new API-key provider connection in 9router-go.
func (c *NineRouterClient) AddAPIKeyConnection(ctx context.Context, provider, name, apiKey string) (map[string]any, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	apiKey = strings.TrimSpace(apiKey)
	if provider == "" || apiKey == "" {
		return nil, errors.New("provider và api_key là bắt buộc")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = provider + "-discord"
	}
	payload := map[string]any{
		"provider": provider,
		"name":     name,
		"apiKey":   apiKey,
		"authType": "apikey",
		"isActive": true,
	}
	raw, status, err := c.doAuthJSON(ctx, http.MethodPost, "/api/connections", payload)
	if err != nil {
		return nil, err
	}
	if status >= 300 {
		return nil, fmt.Errorf("9router create connection HTTP %d: %s", status, strings.TrimSpace(string(raw)))
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out, nil
}

// ManageConnection tests, enables, disables, or deletes a 9router-go connection by ID.
func (c *NineRouterClient) ManageConnection(ctx context.Context, connID, action string) (map[string]any, error) {
	connID = strings.TrimSpace(connID)
	action = strings.ToLower(strings.TrimSpace(action))
	if connID == "" {
		return nil, errors.New("connection_id là bắt buộc")
	}
	var (
		raw    []byte
		status int
		err    error
	)
	switch action {
	case "test":
		raw, status, err = c.doAuthJSON(ctx, http.MethodPost, "/api/connections/"+url.PathEscape(connID)+"/test", map[string]any{})
	case "enable":
		raw, status, err = c.doAuthJSON(ctx, http.MethodPut, "/api/connections/"+url.PathEscape(connID), map[string]any{"isActive": true})
	case "disable":
		raw, status, err = c.doAuthJSON(ctx, http.MethodPut, "/api/connections/"+url.PathEscape(connID), map[string]any{"isActive": false})
	case "delete":
		raw, status, err = c.doAuthJSON(ctx, http.MethodDelete, "/api/connections/"+url.PathEscape(connID), nil)
	default:
		return nil, fmt.Errorf("action %q không hợp lệ (chọn: test, enable, disable, delete)", action)
	}
	if err != nil {
		return nil, err
	}
	if status >= 300 {
		return nil, fmt.Errorf("9router %s %s HTTP %d: %s", action, connID, status, strings.TrimSpace(string(raw)))
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		out = map[string]any{"ok": true}
	}
	out["connection_id"] = connID
	out["action"] = action
	return out, nil
}

// StartOAuth initiates an OAuth or Device-Code flow in 9router-go for the requested provider.
func (c *NineRouterClient) StartOAuth(ctx context.Context, provider string) (NineRouterOAuthStart, error) {
	p := normalizeRouterOAuthProvider(provider)
	if p == "" {
		return NineRouterOAuthStart{}, errors.New("provider là bắt buộc (vd: antigravity, gemini-cli, claude, codex, github, kiro, kimi, qoder)")
	}
	redirectURI := "http://localhost:20128/callback"
	out := NineRouterOAuthStart{
		Provider:     p,
		RedirectURI:  redirectURI,
		DashboardURL: NineRouterTailscaleURL,
	}

	switch p {
	case "antigravity", "agy-acp":
		out.FlowType = "google"
		path := fmt.Sprintf("/api/oauth/%s/authorize?redirect_uri=%s", url.PathEscape(p), url.QueryEscape(redirectURI))
		raw, status, err := c.doAuthJSON(ctx, http.MethodGet, path, nil)
		if err != nil {
			return out, err
		}
		if status >= 300 {
			return out, fmt.Errorf("9router authorize %s HTTP %d: %s", p, status, strings.TrimSpace(string(raw)))
		}
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		out.AuthURL = firstNonEmptyStr(strField(m, "authUrl"), strField(m, "url"), strField(m, "redirectUrl"))
		out.State = strField(m, "state")
		if r := strField(m, "redirectUri"); r != "" {
			out.RedirectURI = r
		}
		return out, nil

	case "cline":
		out.FlowType = "cline"
		path := fmt.Sprintf("/api/oauth/cline/authorize?redirect_uri=%s", url.QueryEscape(redirectURI))
		raw, status, err := c.doAuthJSON(ctx, http.MethodGet, path, nil)
		if err != nil {
			return out, err
		}
		if status >= 300 {
			return out, fmt.Errorf("9router authorize cline HTTP %d: %s", status, strings.TrimSpace(string(raw)))
		}
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		out.AuthURL = firstNonEmptyStr(strField(m, "authUrl"), strField(m, "url"))
		out.State = strField(m, "state")
		return out, nil

	case "gemini-cli", "iflow":
		out.FlowType = "authcode"
		path := fmt.Sprintf("/api/oauth/authcode/authorize?provider=%s&redirect_uri=%s", url.QueryEscape(p), url.QueryEscape(redirectURI))
		raw, status, err := c.doAuthJSON(ctx, http.MethodGet, path, nil)
		if err != nil {
			return out, err
		}
		if status >= 300 {
			return out, fmt.Errorf("9router authcode %s HTTP %d: %s", p, status, strings.TrimSpace(string(raw)))
		}
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		out.AuthURL = firstNonEmptyStr(strField(m, "authUrl"), strField(m, "url"))
		out.State = strField(m, "state")
		if r := strField(m, "redirectUri"); r != "" {
			out.RedirectURI = r
		}
		return out, nil

	case "claude", "codex", "xai", "gitlab":
		out.FlowType = "pkce"
		path := fmt.Sprintf("/api/oauth/pkce/authorize?provider=%s&redirect_uri=%s", url.QueryEscape(p), url.QueryEscape(redirectURI))
		raw, status, err := c.doAuthJSON(ctx, http.MethodGet, path, nil)
		if err != nil {
			return out, err
		}
		if status >= 300 {
			return out, fmt.Errorf("9router pkce %s HTTP %d: %s", p, status, strings.TrimSpace(string(raw)))
		}
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		out.AuthURL = firstNonEmptyStr(strField(m, "authUrl"), strField(m, "url"))
		out.State = strField(m, "state")
		out.CodeVerifier = strField(m, "codeVerifier")
		if r := strField(m, "redirectUri"); r != "" {
			out.RedirectURI = r
		}
		return out, nil

	case "github", "qoder", "qoder-cn", "qoder-team", "kilocode", "grok-cli", "kiro", "kimi", "kimi-coding", "minimax-code", "minimax-code-global", "nous", "glm", "zcode":
		out.FlowType = "device"
		raw, status, err := c.doAuthJSON(ctx, http.MethodPost, "/api/oauth/device/start", map[string]any{"provider": p})
		if err != nil {
			return out, err
		}
		if status >= 300 {
			return out, fmt.Errorf("9router device start %s HTTP %d: %s", p, status, strings.TrimSpace(string(raw)))
		}
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		out.AuthURL = firstNonEmptyStr(
			strField(m, "verification_uri_complete"),
			strField(m, "verificationUriComplete"),
			strField(m, "verification_uri"),
			strField(m, "verificationUri"),
			strField(m, "authUrl"),
		)
		out.UserCode = firstNonEmptyStr(strField(m, "user_code"), strField(m, "userCode"))
		out.DeviceCode = firstNonEmptyStr(strField(m, "device_code"), strField(m, "deviceCode"))
		if v, ok := m["interval"].(float64); ok && v > 0 {
			out.IntervalSec = int(v)
		} else {
			out.IntervalSec = 5
		}
		if v, ok := m["expires_in"].(float64); ok && v > 0 {
			out.ExpiresInSec = int(v)
		} else {
			out.ExpiresInSec = 600
		}
		return out, nil

	default:
		return out, fmt.Errorf("provider OAuth %q chưa được hỗ trợ tự động; các provider OAuth hỗ trợ: antigravity, agy-acp, gemini-cli, claude, codex, xai, cline, github, kiro, kimi, qoder, glm, minimax-code, nous (hoặc dùng /router-add-key cho API key như groq, openrouter, gemini, openai, deepseek)", p)
	}
}

// CompleteOAuth exchanges an authorization code or full redirected callback URL in 9router-go.
func (c *NineRouterClient) CompleteOAuth(ctx context.Context, provider, flowType, codeOrURL, redirectURI, codeVerifier, state string) (map[string]any, error) {
	p := normalizeRouterOAuthProvider(provider)
	code, extractedState, err := extractRouterOAuthCode(codeOrURL)
	if err != nil {
		return nil, err
	}
	if state == "" {
		state = extractedState
	}
	if redirectURI == "" {
		redirectURI = "http://localhost:20128/callback"
	}

	var (
		path    string
		payload map[string]any
	)
	switch {
	case flowType == "google" || p == "antigravity" || p == "agy-acp":
		path = fmt.Sprintf("/api/oauth/%s/exchange", url.PathEscape(p))
		payload = map[string]any{"code": code, "redirectUri": redirectURI}
	case flowType == "cline" || p == "cline":
		path = "/api/oauth/cline/exchange"
		payload = map[string]any{"code": code, "redirectUri": redirectURI, "state": state}
	case flowType == "authcode" || p == "gemini-cli" || p == "iflow":
		path = "/api/oauth/authcode/exchange"
		payload = map[string]any{"provider": p, "code": code, "redirectUri": redirectURI, "state": state}
	case flowType == "pkce" || p == "claude" || p == "codex" || p == "xai" || p == "gitlab":
		path = "/api/oauth/pkce/exchange"
		payload = map[string]any{
			"provider":     p,
			"code":         code,
			"redirectUri":  redirectURI,
			"codeVerifier": codeVerifier,
			"state":        state,
		}
	default:
		return nil, fmt.Errorf("không rõ kiểu OAuth cho provider %q", p)
	}

	raw, status, err := c.doAuthJSON(ctx, http.MethodPost, path, payload)
	if err != nil {
		return nil, err
	}
	if status >= 300 {
		return nil, fmt.Errorf("9router exchange %s HTTP %d: %s", p, status, strings.TrimSpace(string(raw)))
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		out = map[string]any{"ok": true}
	}
	return out, nil
}

// PollDeviceOAuth performs a single poll call for a 9router-go device-code login.
func (c *NineRouterClient) PollDeviceOAuth(ctx context.Context, provider, deviceCode string) (done bool, pending bool, data map[string]any, err error) {
	raw, status, reqErr := c.doAuthJSON(ctx, http.MethodPost, "/api/oauth/device/poll", map[string]any{
		"provider":    provider,
		"deviceCode":  deviceCode,
		"device_code": deviceCode,
	})
	if reqErr != nil {
		return false, true, nil, reqErr
	}
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	if status == http.StatusOK {
		st := strings.ToLower(strField(m, "status"))
		if st == "pending" || st == "authorization_pending" || st == "slow_down" || m["pending"] == true {
			return false, true, m, nil
		}
		if strField(m, "error") == "authorization_pending" || strField(m, "error") == "slow_down" {
			return false, true, m, nil
		}
		return true, false, m, nil
	}
	if status == http.StatusAccepted || strings.Contains(strings.ToLower(string(raw)), "pending") {
		return false, true, m, nil
	}
	return false, false, m, fmt.Errorf("9router device poll HTTP %d: %s", status, strings.TrimSpace(string(raw)))
}

// CheckCallbackResult checks if 9router-go's /callback page captured an OAuth redirect for state.
func (c *NineRouterClient) CheckCallbackResult(ctx context.Context, state string) (rawCallback string, found bool, errMsg string) {
	if strings.TrimSpace(state) == "" {
		return "", false, ""
	}
	raw, status, err := c.doAuthJSON(ctx, http.MethodGet, "/api/oauth/callback-result?state="+url.QueryEscape(state), nil)
	if err != nil || status >= 300 {
		return "", false, ""
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return "", false, ""
	}
	if ok, _ := m["found"].(bool); !ok {
		return "", false, ""
	}
	if ec := strField(m, "error"); ec != "" {
		return "", true, ec + ": " + strField(m, "errorDesc")
	}
	return strField(m, "raw"), true, ""
}

func normalizeRouterOAuthProvider(raw string) string {
	p := strings.ToLower(strings.TrimSpace(raw))
	switch p {
	case "ag", "agy", "antigravity":
		return "antigravity"
	case "gemini", "geminicli", "gemini-cli":
		return "gemini-cli"
	case "anthropic", "claude":
		return "claude"
	case "openai", "chatgpt", "codex":
		return "codex"
	case "copilot", "github-copilot", "github":
		return "github"
	default:
		return p
	}
}

func extractRouterOAuthCode(raw string) (code string, state string, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", errors.New("thiếu mã code hoặc URL callback")
	}
	if strings.Contains(s, "://") || strings.Contains(s, "code=") {
		if !strings.Contains(s, "://") {
			s = "http://localhost/?" + strings.TrimPrefix(s, "?")
		}
		u, parseErr := url.Parse(s)
		if parseErr != nil {
			return "", "", fmt.Errorf("URL callback không hợp lệ: %w", parseErr)
		}
		if e := u.Query().Get("error"); e != "" {
			return "", "", fmt.Errorf("oauth error: %s (%s)", e, u.Query().Get("error_description"))
		}
		code = strings.TrimSpace(u.Query().Get("code"))
		state = strings.TrimSpace(u.Query().Get("state"))
		if code == "" && u.Fragment != "" {
			if frag, ferr := url.ParseQuery(u.Fragment); ferr == nil {
				code = strings.TrimSpace(frag.Get("code"))
				if state == "" {
					state = strings.TrimSpace(frag.Get("state"))
				}
			}
		}
		if code == "" {
			return "", "", errors.New("không tìm thấy tham số ?code= trong URL callback")
		}
		return code, state, nil
	}
	return s, "", nil
}

func strField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func callInternalBridge(ctx context.Context, path string, payload map[string]any) ([]byte, error) {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("FXZ_BRIDGE_URL")), "/")
	if base == "" {
		base = "http://127.0.0.1:8090"
	}
	tok := strings.TrimSpace(os.Getenv("FXZ_INTERNAL_TOKEN"))
	if tok == "" {
		return nil, errors.New("FXZ_INTERNAL_TOKEN not set")
	}
	b, _ := json.Marshal(payload)
	ct := "application/json"
	var ipcKey []byte
	useEnc := false
	if kp := strings.TrimSpace(os.Getenv("FXZ_IPC_KEY_FILE")); kp != "" {
		if k, err := seccrypto.LoadOrCreateKey(kp, false); err == nil {
			if sealed, sErr := seccrypto.Seal(k, b); sErr == nil {
				ipcKey = k
				b = sealed
				ct = seccrypto.ContentTypeEnc
				useEnc = true
			}
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", ct)
	req.Header.Set("X-FXZ-Internal-Token", tok)
	if useEnc {
		req.Header.Set(seccrypto.HeaderEncrypted, seccrypto.HeaderValueAESV1)
	}
	hc := &http.Client{Timeout: 25 * time.Second}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if useEnc && strings.EqualFold(strings.TrimSpace(resp.Header.Get(seccrypto.HeaderEncrypted)), seccrypto.HeaderValueAESV1) {
		if plain, dErr := seccrypto.Open(ipcKey, raw, nil); dErr == nil {
			raw = plain
		}
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("bridge %s HTTP %d: %s", path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return raw, nil
}
