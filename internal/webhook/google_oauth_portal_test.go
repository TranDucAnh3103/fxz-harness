package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tranducanh3103/harness-agent/internal/vault"
)

func TestBuildGoogleWorkspaceConsentURL_ScopesAndSmartPrompt(t *testing.T) {
	noPrompt := buildGoogleWorkspaceConsentURL("cid-123", "https://google-connect.stephen.id.vn/oauth/google/callback", "st-1", false)
	u1, err := url.Parse(noPrompt)
	if err != nil {
		t.Fatalf("parse noPrompt URL: %v", err)
	}
	q1 := u1.Query()
	for _, sc := range googleUnifiedScopes {
		if !strings.Contains(q1.Get("scope"), sc) {
			t.Fatalf("expected scope %q in %q", sc, q1.Get("scope"))
		}
	}
	if q1.Get("prompt") != "" {
		t.Fatalf("expected prompt omitted when forceConsent=false, got %q", q1.Get("prompt"))
	}
	if q1.Get("state") != "st-1" || q1.Get("redirect_uri") != "https://google-connect.stephen.id.vn/oauth/google/callback" {
		t.Fatalf("unexpected state/redirect_uri in %v", q1)
	}

	withPrompt := buildGoogleWorkspaceConsentURL("cid-123", "http://localhost", "st-2", true)
	u2, err := url.Parse(withPrompt)
	if err != nil {
		t.Fatalf("parse withPrompt URL: %v", err)
	}
	if u2.Query().Get("prompt") != "consent" {
		t.Fatalf("expected prompt=consent when forceConsent=true, got %q", u2.Query().Get("prompt"))
	}
}

func TestGoogleOAuthAnti100TokenRevokeAndPortalFlow(t *testing.T) {
	t.Setenv("GOOGLE_PORTAL_PUBLIC_URL", "https://google-connect.stephen.id.vn")
	t.Setenv("GOOGLE_OAUTH_REDIRECT_URI", "https://google-connect.stephen.id.vn/oauth/google/callback")

	v, err := vault.Open(filepath.Join(t.TempDir(), "secrets"))
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}
	// Seed both GoogleWorkspace and legacy YouTube tokens to verify full revocation + cleanup.
	if err := v.SetGoogleWorkspaceClient("cid-1", "csec-1"); err != nil {
		t.Fatalf("SetGoogleWorkspaceClient: %v", err)
	}
	if err := v.SetGoogleWorkspaceRefreshToken("old-gw-tok", "old@gmail.com"); err != nil {
		t.Fatalf("SetGoogleWorkspaceRefreshToken: %v", err)
	}
	if err := v.SetYouTubeClient("cid-1", "csec-1"); err != nil {
		t.Fatalf("SetYouTubeClient: %v", err)
	}
	if err := v.SetYouTubeRefreshToken("old-yt-tok", "OldYT"); err != nil {
		t.Fatalf("SetYouTubeRefreshToken: %v", err)
	}

	var mu sync.Mutex
	var revokedTokens []string
	var nextExchangeFail bool
	var nextRefreshToken = "new-gw-tok-1"
	var refreshTokenValid = false
	var refreshScopes = strings.Join(googleUnifiedScopes, " ")

	mockGoogle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/token":
			vals, _ := url.ParseQuery(string(raw))
			switch vals.Get("grant_type") {
			case "authorization_code":
				if nextExchangeFail {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":  "acc-tok-1",
					"refresh_token": nextRefreshToken,
					"scope":         strings.Join(googleUnifiedScopes, " "),
				})
			case "refresh_token":
				if !refreshTokenValid {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token": "acc-check-1",
					"scope":        refreshScopes,
				})
			default:
				w.WriteHeader(http.StatusBadRequest)
			}
		case "/revoke":
			vals, _ := url.ParseQuery(string(raw))
			mu.Lock()
			revokedTokens = append(revokedTokens, vals.Get("token"))
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case "/userinfo":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"email":"stephen@gmail.com"}`))
		case "/tokeninfo":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"scope": refreshScopes})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockGoogle.Close()

	oldTok, oldRev, oldUI, oldTI := googleOAuthTokenURL, googleOAuthRevokeURL, googleOAuthUserInfoURL, googleOAuthTokenInfoURL
	googleOAuthTokenURL = mockGoogle.URL + "/token"
	googleOAuthRevokeURL = mockGoogle.URL + "/revoke"
	googleOAuthUserInfoURL = mockGoogle.URL + "/userinfo"
	googleOAuthTokenInfoURL = mockGoogle.URL + "/tokeninfo"
	defer func() {
		googleOAuthTokenURL, googleOAuthRevokeURL, googleOAuthUserInfoURL, googleOAuthTokenInfoURL = oldTok, oldRev, oldUI, oldTI
	}()

	srv := NewServer(Config{
		InternalToken: "internal-secret",
		Vault:         v,
	})
	handler := srv.Handler()

	// 1. Failed code exchange must NEVER revoke old tokens.
	nextExchangeFail = true
	if _, err := srv.exchangeGoogleWorkspaceCode(context.Background(), "cid-1", "csec-1", "http://localhost", "bad-code"); err == nil {
		t.Fatal("expected error for failed code exchange")
	}
	mu.Lock()
	if len(revokedTokens) != 0 {
		t.Fatalf("expected 0 revocations on failed exchange, got %v", revokedTokens)
	}
	mu.Unlock()
	nextExchangeFail = false

	// 2. Start OAuth session via internal API (old token invalid -> needsConsent=true).
	reqStart := httptest.NewRequest(http.MethodPost, "/internal/vault/google/oauth-start", bytes.NewBufferString(`{"channel_id":"1578704226480295979"}`))
	reqStart.Header.Set("X-FXZ-Internal-Token", "internal-secret")
	recStart := httptest.NewRecorder()
	handler.ServeHTTP(recStart, reqStart)
	if recStart.Code != http.StatusOK {
		t.Fatalf("oauth-start status=%d body=%s", recStart.Code, recStart.Body.String())
	}
	var startResp map[string]any
	if err := json.Unmarshal(recStart.Body.Bytes(), &startResp); err != nil {
		t.Fatalf("decode startResp: %v", err)
	}
	if startResp["stage"] != "need_consent" || startResp["needs_consent"] != true {
		t.Fatalf("expected need_consent, got %v", startResp)
	}
	portalURLStr, _ := startResp["portal_url"].(string)
	if !strings.HasPrefix(portalURLStr, "https://google-connect.stephen.id.vn/oauth/google?sid=") {
		t.Fatalf("unexpected portal_url: %q", portalURLStr)
	}
	pu, _ := url.Parse(portalURLStr)
	sid := pu.Query().Get("sid")
	authURLStr, _ := startResp["auth_url"].(string)
	au, _ := url.Parse(authURLStr)
	state := au.Query().Get("state")
	if state == "" {
		t.Fatal("expected non-empty state in auth_url")
	}

	// 3. Render Web UI Portal page.
	recPage := httptest.NewRecorder()
	handler.ServeHTTP(recPage, httptest.NewRequest(http.MethodGet, "/oauth/google?sid="+sid, nil))
	if recPage.Code != http.StatusOK || !strings.Contains(recPage.Body.String(), "Đăng nhập bằng Google") {
		t.Fatalf("unexpected portal HTML status=%d", recPage.Code)
	}

	// 4. Invalid state callback must fail with 400 and not revoke anything.
	recBadCB := httptest.NewRecorder()
	handler.ServeHTTP(recBadCB, httptest.NewRequest(http.MethodGet, "/oauth/google/callback?state=wrong&code=abc", nil))
	if recBadCB.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid state callback, got %d", recBadCB.Code)
	}

	// 5. Valid callback exchanges code, revokes both old tokens, and saves unified token.
	recCB := httptest.NewRecorder()
	handler.ServeHTTP(recCB, httptest.NewRequest(http.MethodGet, "/oauth/google/callback?state="+state+"&code=good-code-1", nil))
	if recCB.Code != http.StatusFound {
		t.Fatalf("expected 302 redirect after successful callback, got %d (%s)", recCB.Code, recCB.Body.String())
	}

	mu.Lock()
	revCopy := append([]string(nil), revokedTokens...)
	mu.Unlock()
	if len(revCopy) != 2 {
		t.Fatalf("expected 2 old refresh tokens revoked (old-gw-tok & old-yt-tok), got %v", revCopy)
	}
	active, err := v.ListActiveGoogleRefreshTokens()
	if err != nil || len(active) != 1 || active[0] != "new-gw-tok-1" {
		t.Fatalf("expected only new-gw-tok-1 in vault, got %v err=%v", active, err)
	}

	// Status endpoint reflects completion.
	recStatus := httptest.NewRecorder()
	handler.ServeHTTP(recStatus, httptest.NewRequest(http.MethodGet, "/oauth/google/status?sid="+sid, nil))
	if recStatus.Code != http.StatusOK || !strings.Contains(recStatus.Body.String(), `"completed":true`) {
		t.Fatalf("unexpected status response: %d %s", recStatus.Code, recStatus.Body.String())
	}

	// 6. When newRefreshToken == current token, /revoke must NOT be called.
	mu.Lock()
	revokedTokens = nil
	mu.Unlock()
	nextRefreshToken = "new-gw-tok-1"
	if _, err := srv.exchangeGoogleWorkspaceCode(context.Background(), "cid-1", "csec-1", "http://localhost", "same-code"); err != nil {
		t.Fatalf("same-token exchange failed: %v", err)
	}
	mu.Lock()
	if len(revokedTokens) != 0 {
		t.Fatalf("expected 0 revocations when new token equals current token, got %v", revokedTokens)
	}
	mu.Unlock()

	// 7. When current token is healthy and has all 4 scopes, oauth-start returns already_connected with prompt omitted.
	refreshTokenValid = true
	reqHealthy := httptest.NewRequest(http.MethodPost, "/internal/vault/google/oauth-start", bytes.NewBufferString(`{}`))
	reqHealthy.Header.Set("X-FXZ-Internal-Token", "internal-secret")
	recHealthy := httptest.NewRecorder()
	handler.ServeHTTP(recHealthy, reqHealthy)
	if recHealthy.Code != http.StatusOK {
		t.Fatalf("healthy oauth-start failed: %d %s", recHealthy.Code, recHealthy.Body.String())
	}
	var hResp map[string]any
	_ = json.Unmarshal(recHealthy.Body.Bytes(), &hResp)
	if hResp["stage"] != "already_connected" || hResp["already_healthy"] != true || hResp["needs_consent"] != false {
		t.Fatalf("expected already_connected without prompt=consent, got %v", hResp)
	}
	hAuthURL, _ := hResp["auth_url"].(string)
	if strings.Contains(hAuthURL, "prompt=consent") {
		t.Fatalf("healthy auth_url must omit prompt=consent, got %q", hAuthURL)
	}
}
