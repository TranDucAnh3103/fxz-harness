package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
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
	// Seed GoogleWorkspace with cid-1 (old-gw-tok) and legacy YouTube with a different cid-yt-legacy.
	if err := v.SetGoogleWorkspaceClient("cid-1", "csec-1"); err != nil {
		t.Fatalf("SetGoogleWorkspaceClient: %v", err)
	}
	if err := v.SetGoogleWorkspaceRefreshToken("old-gw-tok", "old@gmail.com"); err != nil {
		t.Fatalf("SetGoogleWorkspaceRefreshToken: %v", err)
	}
	if err := v.SetYouTubeClient("cid-yt-legacy", "csec-yt"); err != nil {
		t.Fatalf("SetYouTubeClient: %v", err)
	}
	if err := v.SetYouTubeRefreshToken("old-yt-tok", "OldYT"); err != nil {
		t.Fatalf("SetYouTubeRefreshToken: %v", err)
	}

	var mu sync.Mutex
	var revokedTokens []string
	var nextExchangeFail bool
	var nextRefreshToken = "new-gw-tok-1"
	var refreshScopes = strings.Join(googleUnifiedScopes, " ")
	// Track each token's owning client_id and grant-level revocation per Google OAuth semantics:
	// revoking ANY token of client_id invalidates the ENTIRE grant (all tokens) for that client_id!
	tokenOwners := map[string]string{
		"old-gw-tok": "cid-1",
		"old-yt-tok": "cid-yt-legacy",
	}
	revokedClients := map[string]bool{}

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
				cid := vals.Get("client_id")
				mu.Lock()
				revokedClients[cid] = false
				tokenOwners[nextRefreshToken] = cid
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":  "acc-tok-1",
					"refresh_token": nextRefreshToken,
					"scope":         strings.Join(googleUnifiedScopes, " "),
				})
			case "refresh_token":
				rt := vals.Get("refresh_token")
				cid := vals.Get("client_id")
				mu.Lock()
				owner, exists := tokenOwners[rt]
				isRevoked := !exists || owner != cid || revokedClients[cid]
				mu.Unlock()
				if isRevoked || rt == "old-gw-tok" {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"Token has been expired or revoked."}`))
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
			tok := vals.Get("token")
			mu.Lock()
			revokedTokens = append(revokedTokens, tok)
			if owner, ok := tokenOwners[tok]; ok && owner != "" {
				revokedClients[owner] = true
			}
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

	// 2. Start OAuth session via internal API (old-gw-tok invalid -> needsConsent=true).
	reqStart := httptest.NewRequest(http.MethodPost, "/internal/vault/google/oauth-start", bytes.NewBufferString(`{"guild_id":"1578704224639000586","channel_id":"1578704226480295979"}`))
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

	// 5. Same-client re-auth (cid-1 -> cid-1) MUST revoke old legacy YouTube token (different client_id)
	//    but MUST NOT revoke old-gw-tok (same cid-1), otherwise Google would invalidate new-gw-tok-1!
	recCB := httptest.NewRecorder()
	handler.ServeHTTP(recCB, httptest.NewRequest(http.MethodGet, "/oauth/google/callback?state="+state+"&code=good-code-1", nil))
	if recCB.Code != http.StatusFound {
		t.Fatalf("expected 302 redirect after successful callback, got %d (%s)", recCB.Code, recCB.Body.String())
	}

	mu.Lock()
	revCopy := append([]string(nil), revokedTokens...)
	mu.Unlock()
	if len(revCopy) != 1 || revCopy[0] != "old-yt-tok" {
		t.Fatalf("expected only old-yt-tok (different client_id) revoked, got %v", revCopy)
	}
	active, err := v.ListActiveGoogleRefreshTokens()
	if err != nil || len(active) != 1 || active[0] != "new-gw-tok-1" {
		t.Fatalf("expected only new-gw-tok-1 in vault, got %v err=%v", active, err)
	}
	// Verify new-gw-tok-1 immediately works with grant_type=refresh_token (was NOT invalidated!).
	gwNow, err := v.GetGoogleWorkspaceOAuth()
	if err != nil {
		t.Fatalf("GetGoogleWorkspaceOAuth: %v", err)
	}
	if valid, allScopes, reason := checkExistingGoogleToken(context.Background(), mockGoogle.Client(), gwNow); !valid || !allScopes {
		t.Fatalf("new same-client token immediately failed checkExistingGoogleToken: valid=%v scopes=%v reason=%s", valid, allScopes, reason)
	}

	// Status endpoint reflects completion, and completed portal page shows Discord return button.
	recStatus := httptest.NewRecorder()
	handler.ServeHTTP(recStatus, httptest.NewRequest(http.MethodGet, "/oauth/google/status?sid="+sid, nil))
	if recStatus.Code != http.StatusOK || !strings.Contains(recStatus.Body.String(), `"completed":true`) {
		t.Fatalf("unexpected status response: %d %s", recStatus.Code, recStatus.Body.String())
	}
	recDonePage := httptest.NewRecorder()
	handler.ServeHTTP(recDonePage, httptest.NewRequest(http.MethodGet, "/oauth/google?sid="+sid, nil))
	if recDonePage.Code != http.StatusOK ||
		!strings.Contains(recDonePage.Body.String(), "Quay lại kênh Discord") ||
		!strings.Contains(recDonePage.Body.String(), "https://discord.com/channels/1578704224639000586/1578704226480295979") {
		t.Fatalf("completed portal page missing Discord return link: %s", recDonePage.Body.String())
	}

	// 6. Same-client second re-auth (new-gw-tok-1 -> new-gw-tok-2 on cid-1) MUST NOT call /revoke.
	mu.Lock()
	revokedTokens = nil
	mu.Unlock()
	nextRefreshToken = "new-gw-tok-2"
	if _, err := srv.exchangeGoogleWorkspaceCode(context.Background(), "cid-1", "csec-1", "http://localhost", "same-client-code"); err != nil {
		t.Fatalf("same-client exchange failed: %v", err)
	}
	mu.Lock()
	if len(revokedTokens) != 0 {
		t.Fatalf("expected 0 revocations on same-client re-auth, got %v", revokedTokens)
	}
	mu.Unlock()
	gwAfterSame, _ := v.GetGoogleWorkspaceOAuth()
	if valid, allScopes, reason := checkExistingGoogleToken(context.Background(), mockGoogle.Client(), gwAfterSame); !valid || !allScopes {
		t.Fatalf("same-client token invalidated: valid=%v scopes=%v reason=%s", valid, allScopes, reason)
	}

	// 7. Cross-client migration (cid-1 -> cid-new-web): MUST revoke new-gw-tok-2 (owned by cid-1)
	//    while keeping new-gw-tok-web (owned by cid-new-web) completely healthy!
	mu.Lock()
	revokedTokens = nil
	mu.Unlock()
	if err := v.SetGoogleWorkspaceClient("cid-new-web", "csec-new-web"); err != nil {
		t.Fatalf("SetGoogleWorkspaceClient switch: %v", err)
	}
	nextRefreshToken = "new-gw-tok-web"
	resCross, err := srv.exchangeGoogleWorkspaceCode(context.Background(), "cid-new-web", "csec-new-web", "https://google-connect.stephen.id.vn/oauth/google/callback", "cross-client-code")
	if err != nil {
		t.Fatalf("cross-client exchange failed: %v", err)
	}
	if resCross.RevokedOldCount != 1 {
		t.Fatalf("expected RevokedOldCount=1 on cross-client migration, got %d", resCross.RevokedOldCount)
	}
	mu.Lock()
	if len(revokedTokens) != 1 || revokedTokens[0] != "new-gw-tok-2" {
		t.Fatalf("expected old client token new-gw-tok-2 revoked, got %v", revokedTokens)
	}
	mu.Unlock()
	gwWeb, _ := v.GetGoogleWorkspaceOAuth()
	if valid, allScopes, reason := checkExistingGoogleToken(context.Background(), mockGoogle.Client(), gwWeb); !valid || !allScopes {
		t.Fatalf("cross-client new token failed checkExistingGoogleToken: valid=%v scopes=%v reason=%s", valid, allScopes, reason)
	}

	// 8. When current token is healthy and has all 4 scopes, oauth-start returns already_connected with prompt omitted.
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

func TestGoogleOAuthDefaultJSONInstalledAndGoRedirect(t *testing.T) {
	tmp := t.TempDir()
	jsonPath := filepath.Join(tmp, "google-oauth-client.json")
	if err := os.WriteFile(jsonPath, []byte(`{
		"installed": {
			"client_id": "def-installed-cid.apps.googleusercontent.com",
			"client_secret": "def-installed-secret",
			"redirect_uris": ["http://localhost"]
		}
	}`), 0o600); err != nil {
		t.Fatalf("write default json: %v", err)
	}

	t.Setenv("GOOGLE_OAUTH_CLIENT_JSON", jsonPath)
	t.Setenv("GOOGLE_PORTAL_PUBLIC_URL", "https://google-connect.stephen.id.vn")
	// Even when GOOGLE_OAUTH_REDIRECT_URI is set to an HTTPS domain, an "installed" client must use http://localhost.
	t.Setenv("GOOGLE_OAUTH_REDIRECT_URI", "https://google-connect.stephen.id.vn/oauth/google/callback")

	v, err := vault.Open(filepath.Join(tmp, "secrets"))
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}
	srv := NewServer(Config{
		InternalToken: "internal-secret",
		Vault:         v,
	})
	handler := srv.Handler()

	// 1. Empty vault auto-seeds from default installed JSON and sets redirect_uri=http://localhost.
	reqStart := httptest.NewRequest(http.MethodPost, "/internal/vault/google/oauth-start", bytes.NewBufferString(`{"channel_id":"1578735703620198491"}`))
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
	if startResp["client_source"] != "default_json" || startResp["client_type"] != "installed" || startResp["has_default_json"] != true {
		t.Fatalf("expected default_json installed metadata, got %v", startResp)
	}
	if startResp["redirect_uri"] != "http://localhost" {
		t.Fatalf("installed client must resolve redirect_uri=http://localhost, got %v", startResp["redirect_uri"])
	}
	sid, _ := startResp["session_id"].(string)
	loginURL, _ := startResp["login_url"].(string)
	if sid == "" || !strings.HasPrefix(loginURL, "https://google-connect.stephen.id.vn/oauth/google/go?sid=") {
		t.Fatalf("unexpected login_url=%q sid=%q", loginURL, sid)
	}

	// 2. /oauth/google/go?sid=... issues 302 redirect to Google OAuth with redirect_uri=http://localhost.
	recGo := httptest.NewRecorder()
	handler.ServeHTTP(recGo, httptest.NewRequest(http.MethodGet, "/oauth/google/go?sid="+sid, nil))
	if recGo.Code != http.StatusFound {
		t.Fatalf("expected 302 from /oauth/google/go, got %d", recGo.Code)
	}
	loc := recGo.Header().Get("Location")
	if !strings.HasPrefix(loc, "https://accounts.google.com/o/oauth2/v2/auth?") || !strings.Contains(loc, "redirect_uri=http%3A%2F%2Flocalhost") {
		t.Fatalf("unexpected /go redirect Location: %q", loc)
	}

	// 3. /oauth/google/go?sid=...&force=1 includes prompt=consent.
	recGoForce := httptest.NewRecorder()
	handler.ServeHTTP(recGoForce, httptest.NewRequest(http.MethodGet, "/oauth/google/go?sid="+sid+"&force=1", nil))
	if recGoForce.Code != http.StatusFound || !strings.Contains(recGoForce.Header().Get("Location"), "prompt=consent") {
		t.Fatalf("expected 302 with prompt=consent, got %d loc=%q", recGoForce.Code, recGoForce.Header().Get("Location"))
	}

	// 4. Custom client switches client_source to "custom", then use_default=true restores default_json.
	reqCustom := httptest.NewRequest(http.MethodPost, "/internal/vault/google/oauth-start", bytes.NewBufferString(`{"client_id":"custom-cid","client_secret":"custom-sec"}`))
	reqCustom.Header.Set("X-FXZ-Internal-Token", "internal-secret")
	recCustom := httptest.NewRecorder()
	handler.ServeHTTP(recCustom, reqCustom)
	var custResp map[string]any
	_ = json.Unmarshal(recCustom.Body.Bytes(), &custResp)
	if custResp["client_source"] != "custom" || custResp["redirect_uri"] != "https://google-connect.stephen.id.vn/oauth/google/callback" {
		t.Fatalf("expected custom client using HTTPS callback, got %v", custResp)
	}

	reqBack := httptest.NewRequest(http.MethodPost, "/internal/vault/google/oauth-start", bytes.NewBufferString(`{"use_default":true}`))
	reqBack.Header.Set("X-FXZ-Internal-Token", "internal-secret")
	recBack := httptest.NewRecorder()
	handler.ServeHTTP(recBack, reqBack)
	var backResp map[string]any
	_ = json.Unmarshal(recBack.Body.Bytes(), &backResp)
	if backResp["client_source"] != "default_json" || backResp["redirect_uri"] != "http://localhost" {
		t.Fatalf("expected use_default=true to restore default_json, got %v", backResp)
	}
}

func TestGoogleOAuthDefaultWebJSONAndDiscordReturnButton(t *testing.T) {
	tmp := t.TempDir()
	jsonPath := filepath.Join(tmp, "google-oauth-client.json")
	if err := os.WriteFile(jsonPath, []byte(`{
		"web": {
			"client_id": "web-default-cid.apps.googleusercontent.com",
			"project_id": "socalmedia-network",
			"auth_uri": "https://accounts.google.com/o/oauth2/auth",
			"token_uri": "https://oauth2.googleapis.com/token",
			"client_secret": "web-default-secret",
			"redirect_uris": ["https://google-connect.stephen.id.vn/oauth/google/callback"],
			"javascript_origins": ["https://google-connect.stephen.id.vn"]
		}
	}`), 0o600); err != nil {
		t.Fatalf("write web default json: %v", err)
	}

	t.Setenv("GOOGLE_OAUTH_CLIENT_JSON", jsonPath)
	t.Setenv("GOOGLE_PORTAL_PUBLIC_URL", "https://google-connect.stephen.id.vn")
	t.Setenv("GOOGLE_OAUTH_REDIRECT_URI", "")

	mockGoogle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "web-acc-1",
				"refresh_token": "web-rtok-1",
				"scope":         strings.Join(googleUnifiedScopes, " "),
			})
		case "/userinfo":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"email":"stephen@gmail.com"}`))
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

	v, err := vault.Open(filepath.Join(tmp, "secrets"))
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}
	srv := NewServer(Config{
		InternalToken: "internal-secret",
		Vault:         v,
	})
	handler := srv.Handler()

	reqStart := httptest.NewRequest(http.MethodPost, "/internal/vault/google/oauth-start", bytes.NewBufferString(`{"guild_id":"1578704224639000586","channel_id":"1578735703620198491"}`))
	reqStart.Header.Set("X-FXZ-Internal-Token", "internal-secret")
	recStart := httptest.NewRecorder()
	handler.ServeHTTP(recStart, reqStart)
	if recStart.Code != http.StatusOK {
		t.Fatalf("oauth-start status=%d body=%s", recStart.Code, recStart.Body.String())
	}
	var startResp map[string]any
	_ = json.Unmarshal(recStart.Body.Bytes(), &startResp)
	if startResp["client_source"] != "default_json" || startResp["client_type"] != "web" {
		t.Fatalf("expected default_json web metadata, got %v", startResp)
	}
	if startResp["redirect_uri"] != "https://google-connect.stephen.id.vn/oauth/google/callback" {
		t.Fatalf("web json must resolve HTTPS callback redirect_uri, got %v", startResp["redirect_uri"])
	}

	sid, _ := startResp["session_id"].(string)
	au, _ := url.Parse(startResp["auth_url"].(string))
	state := au.Query().Get("state")

	// Pending page wraps manual form inside collapsible <details> for domain redirect URIs.
	recPending := httptest.NewRecorder()
	handler.ServeHTTP(recPending, httptest.NewRequest(http.MethodGet, "/oauth/google?sid="+sid, nil))
	if recPending.Code != http.StatusOK || !strings.Contains(recPending.Body.String(), "<details class=\"box\">") {
		t.Fatalf("expected collapsible fallback details on web domain mode, status=%d", recPending.Code)
	}

	// Callback exchanges code and redirects to completed page with Discord return button.
	recCB := httptest.NewRecorder()
	handler.ServeHTTP(recCB, httptest.NewRequest(http.MethodGet, "/oauth/google/callback?state="+state+"&code=web-code-1", nil))
	if recCB.Code != http.StatusFound {
		t.Fatalf("expected 302 callback redirect, got %d body=%s", recCB.Code, recCB.Body.String())
	}

	recDone := httptest.NewRecorder()
	handler.ServeHTTP(recDone, httptest.NewRequest(http.MethodGet, "/oauth/google?sid="+sid, nil))
	if recDone.Code != http.StatusOK ||
		!strings.Contains(recDone.Body.String(), "Quay lại kênh Discord") ||
		!strings.Contains(recDone.Body.String(), "https://discord.com/channels/1578704224639000586/1578735703620198491") {
		t.Fatalf("completed page missing expected Discord link: %s", recDone.Body.String())
	}
}
