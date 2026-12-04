package lark

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/pkg/httputil"
)

// TokenManager caches and refreshes Lark tenant_access_token safely across goroutines.
type TokenManager struct {
	baseURL    string
	appID      string
	appSecret  string
	httpClient *http.Client

	mu        sync.Mutex
	token     string
	expiresAt time.Time
}

// NewTokenManager constructs a Lark tenant token manager.
func NewTokenManager(baseURL, appID, appSecret string, httpClient *http.Client) *TokenManager {
	if baseURL == "" {
		baseURL = "https://open.larksuite.com"
	}
	if httpClient == nil {
		httpClient = httputil.NewLowMemClient(15 * time.Second)
	}
	return &TokenManager{
		baseURL:    strings.TrimRight(baseURL, "/"),
		appID:      appID,
		appSecret:  appSecret,
		httpClient: httpClient,
	}
}

// GetToken returns a valid tenant_access_token, refreshing 5 minutes prior to expiry.
func (tm *TokenManager) GetToken(ctx context.Context) (string, error) {
	tm.mu.Lock()
	defer tm.mu.Unlock()

	if tm.token != "" && time.Now().Add(5*time.Minute).Before(tm.expiresAt) {
		return tm.token, nil
	}
	if tm.appID == "" || tm.appSecret == "" {
		return "", errors.New("LARK_APP_ID and LARK_APP_SECRET are required")
	}

	payload, err := json.Marshal(map[string]string{
		"app_id":     tm.appID,
		"app_secret": tm.appSecret,
	})
	if err != nil {
		return "", fmt.Errorf("marshal lark auth payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tm.baseURL+"/open-apis/auth/v3/tenant_access_token/internal", bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("create lark auth request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := tm.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("execute lark auth request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := httputil.ReadBounded(resp.Body, 256*1024)
	if err != nil {
		return "", fmt.Errorf("read lark auth response: %w", err)
	}

	var out struct {
		Code              int    `json:"code"`
		Msg               string `json:"msg"`
		TenantAccessToken string `json:"tenant_access_token"`
		Expire            int    `json:"expire"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("decode lark auth response: %w", err)
	}
	if resp.StatusCode != http.StatusOK || out.Code != 0 || out.TenantAccessToken == "" {
		return "", fmt.Errorf("lark auth failed (status=%d code=%d): %s", resp.StatusCode, out.Code, out.Msg)
	}

	tm.token = out.TenantAccessToken
	tm.expiresAt = time.Now().Add(time.Duration(out.Expire) * time.Second)
	return tm.token, nil
}
