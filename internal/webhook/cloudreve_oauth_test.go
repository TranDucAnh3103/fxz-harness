package webhook

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/tranducanh3103/harness-agent/internal/vault"
)

func TestCloudreveOAuthStartAndCallbackFlow(t *testing.T) {
	var gotGrant, gotClientID, gotClientSecret, gotCode, gotVerifier string
	mockCR := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v4/session/oauth/token":
			if err := r.ParseForm(); err != nil {
				t.Fatalf("parse form: %v", err)
			}
			gotGrant = r.FormValue("grant_type")
			gotClientID = r.FormValue("client_id")
			gotClientSecret = r.FormValue("client_secret")
			gotCode = r.FormValue("code")
			gotVerifier = r.FormValue("code_verifier")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":             "cr-access-123",
				"token_type":               "Bearer",
				"expires_in":               3600,
				"refresh_token":            "cr-refresh-456",
				"refresh_token_expires_in": 7776000,
			})
		case "/api/v4/user/me":
			if r.Header.Get("Authorization") != "Bearer cr-access-123" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"email": "owner@stephen.id.vn"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockCR.Close()

	t.Setenv("CLOUDREVE_OAUTH_CLIENT_ID", "test-client-id")
	t.Setenv("CLOUDREVE_OAUTH_CLIENT_SECRET", "test-client-secret")
	t.Setenv("CLOUDREVE_OAUTH_AUTHORIZE_BASE", "https://homeserver310306.tail0c1b53.ts.net")
	t.Setenv("CLOUDREVE_BASE_URL", mockCR.URL)
	t.Setenv("LINK_PORTAL_PUBLIC_URL", "http://100.123.94.61:8091")

	v, err := vault.Open(t.TempDir())
	if err != nil {
		t.Fatalf("vault.Open: %v", err)
	}
	srv := &Server{vault: v}
	lp := NewLinkPortal(srv)
	srv.linkPortal = lp
	handler := lp.Handler()

	// 1. /link/cloudreve displays direct OAuth button.
	recPage := httptest.NewRecorder()
	handler.ServeHTTP(recPage, httptest.NewRequest(http.MethodGet, "/link/cloudreve", nil))
	if recPage.Code != http.StatusOK || !strings.Contains(recPage.Body.String(), "/link/cloudreve/start") {
		t.Fatalf("expected OAuth login button on /link/cloudreve, got %d %s", recPage.Code, recPage.Body.String())
	}

	// 2. /link/cloudreve/start redirects straight to Cloudreve /session/authorize with PKCE + state.
	recStart := httptest.NewRecorder()
	handler.ServeHTTP(recStart, httptest.NewRequest(http.MethodGet, "/link/cloudreve/start", nil))
	if recStart.Code != http.StatusFound {
		t.Fatalf("expected 302 from /start, got %d", recStart.Code)
	}
	loc, err := url.Parse(recStart.Header().Get("Location"))
	if err != nil {
		t.Fatalf("bad redirect location: %v", err)
	}
	if loc.Path != "/session/authorize" || loc.Query().Get("code_challenge_method") != "S256" || loc.Query().Get("client_id") != "test-client-id" {
		t.Fatalf("unexpected authorize URL: %s", loc.String())
	}
	state := loc.Query().Get("state")
	if state == "" {
		t.Fatal("missing state parameter")
	}

	// 3. Callback exchanges code + PKCE verifier, stores encrypted OAuth account in Vault.
	recCB := httptest.NewRecorder()
	handler.ServeHTTP(recCB, httptest.NewRequest(http.MethodGet, "/link/cloudreve/callback?code=auth-code-99&state="+url.QueryEscape(state), nil))
	if recCB.Code != http.StatusOK {
		t.Fatalf("expected 200 from callback, got %d: %s", recCB.Code, recCB.Body.String())
	}
	if gotGrant != "authorization_code" || gotClientID != "test-client-id" || gotClientSecret != "test-client-secret" || gotCode != "auth-code-99" || gotVerifier == "" {
		t.Fatalf("unexpected token exchange params: grant=%q cid=%q secret=%q code=%q verifier=%q", gotGrant, gotClientID, gotClientSecret, gotCode, gotVerifier)
	}
	acc, err := v.GetCloudreveAccount()
	if err != nil {
		t.Fatalf("vault missing cloudreve account: %v", err)
	}
	if acc.Email != "owner@stephen.id.vn" || acc.AuthMode != "oauth2" || acc.RefreshToken != "cr-refresh-456" {
		t.Fatalf("unexpected saved account: %+v", acc)
	}

	// 4. Replayed state is rejected.
	recReplay := httptest.NewRecorder()
	handler.ServeHTTP(recReplay, httptest.NewRequest(http.MethodGet, "/link/cloudreve/callback?code=auth-code-99&state="+url.QueryEscape(state), nil))
	if recReplay.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on replayed state, got %d", recReplay.Code)
	}

	// 5. Cloudreve error query displays cancellation cleanly.
	recErr := httptest.NewRecorder()
	handler.ServeHTTP(recErr, httptest.NewRequest(http.MethodGet, "/link/cloudreve/callback?error=access_denied&error_description=cancelled", nil))
	if recErr.Code != http.StatusBadRequest || !strings.Contains(recErr.Body.String(), "access_denied") {
		t.Fatalf("expected 400 error page, got %d: %s", recErr.Code, recErr.Body.String())
	}
}
