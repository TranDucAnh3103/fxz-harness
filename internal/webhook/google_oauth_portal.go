package webhook

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpeco"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

var (
	googleOAuthTokenURL     = "https://oauth2.googleapis.com/token"
	googleOAuthRevokeURL    = "https://oauth2.googleapis.com/revoke"
	googleOAuthUserInfoURL  = "https://www.googleapis.com/oauth2/v2/userinfo"
	googleOAuthTokenInfoURL = "https://oauth2.googleapis.com/tokeninfo"
)

var googleUnifiedScopes = []string{
	"https://www.googleapis.com/auth/gmail.modify",
	"https://www.googleapis.com/auth/calendar",
	"https://www.googleapis.com/auth/userinfo.email",
	"https://www.googleapis.com/auth/youtube.readonly",
}

type pendingGoogleOAuth struct {
	WatchChannel, LikeNonce string
	YouTubeAuth             *vault.YouTubeOAuth
	Exchanging              bool
	SessionID               string
	State                   string
	RedirectURI             string
	AuthURL                 string
	ForceConsentURL         string
	GuildID                 string
	ChannelID               string
	ExistingEmail           string
	AlreadyHealthy          bool
	NeedsConsent            bool
	Completed               bool
	Email                   string
	RevokedOldCount         int
	ReusedExisting          bool
	ResultMsg               string
	ExpiresAt               time.Time
}

type googleExchangeResult struct {
	Email           string
	RevokedOldCount int
	ReusedExisting  bool
}

const defaultGoogleClientJSONPath = "/opt/harness-agent/secrets/google-oauth-client.json"

type googleClientJSONEntry struct {
	ClientID     string   `json:"client_id"`
	ClientSecret string   `json:"client_secret"`
	RedirectURIs []string `json:"redirect_uris"`
}

type googleClientJSONFile struct {
	Web       *googleClientJSONEntry `json:"web"`
	Installed *googleClientJSONEntry `json:"installed"`
}

func loadDefaultGoogleClientJSON() (clientID, clientSecret, clientType string, redirectURIs []string, ok bool) {
	path := strings.TrimSpace(os.Getenv("GOOGLE_OAUTH_CLIENT_JSON"))
	if path == "" {
		path = defaultGoogleClientJSONPath
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", "", "", nil, false
	}
	var cfg googleClientJSONFile
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return "", "", "", nil, false
	}
	if cfg.Web != nil && strings.TrimSpace(cfg.Web.ClientID) != "" && strings.TrimSpace(cfg.Web.ClientSecret) != "" {
		return strings.TrimSpace(cfg.Web.ClientID), strings.TrimSpace(cfg.Web.ClientSecret), "web", cfg.Web.RedirectURIs, true
	}
	if cfg.Installed != nil && strings.TrimSpace(cfg.Installed.ClientID) != "" && strings.TrimSpace(cfg.Installed.ClientSecret) != "" {
		return strings.TrimSpace(cfg.Installed.ClientID), strings.TrimSpace(cfg.Installed.ClientSecret), "installed", cfg.Installed.RedirectURIs, true
	}
	return "", "", "", nil, false
}

func resolveGooglePortalBase(lp *LinkPortal) string {
	if pub := strings.TrimRight(strings.TrimSpace(os.Getenv("GOOGLE_PORTAL_PUBLIC_URL")), "/"); pub != "" {
		return pub
	}
	if lp != nil {
		return lp.portalPublicBase()
	}
	return "http://100.123.94.61:8091"
}

func resolveGoogleRedirectURI() string {
	if r := strings.TrimSpace(os.Getenv("GOOGLE_OAUTH_REDIRECT_URI")); r != "" {
		return r
	}
	return "http://localhost"
}

func resolveGoogleRedirectURIForClient(clientID string) string {
	envRedir := strings.TrimSpace(os.Getenv("GOOGLE_OAUTH_REDIRECT_URI"))
	defID, _, defType, defURIs, hasDef := loadDefaultGoogleClientJSON()
	if hasDef && strings.TrimSpace(clientID) == defID {
		if defType == "installed" {
			if envRedir != "" {
				for _, u := range defURIs {
					if strings.TrimSpace(u) == envRedir {
						return envRedir
					}
				}
			}
			return "http://localhost"
		}
		if defType == "web" {
			if envRedir != "" {
				return envRedir
			}
			for _, u := range defURIs {
				if t := strings.TrimSpace(u); strings.HasPrefix(strings.ToLower(t), "https://") {
					return t
				}
			}
		}
	}
	if envRedir != "" {
		return envRedir
	}
	return "http://localhost"
}

func isDomainRedirectURI(uri string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(uri)), "https://")
}

func buildGoogleWorkspaceConsentURL(clientID, redirectURI, state string, forceConsent bool) string {
	redir := strings.TrimSpace(redirectURI)
	if redir == "" {
		redir = "http://localhost"
	}
	v := url.Values{}
	v.Set("client_id", strings.TrimSpace(clientID))
	v.Set("redirect_uri", redir)
	v.Set("response_type", "code")
	v.Set("scope", strings.Join(googleUnifiedScopes, " "))
	v.Set("access_type", "offline")
	v.Set("include_granted_scopes", "true")
	if st := strings.TrimSpace(state); st != "" {
		v.Set("state", st)
	}
	if forceConsent {
		v.Set("prompt", "consent")
	}
	return "https://accounts.google.com/o/oauth2/v2/auth?" + v.Encode()
}

func hasAllGoogleScopes(scopeStr string) bool {
	fields := strings.Fields(scopeStr)
	if len(fields) == 0 {
		return false
	}
	granted := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		granted[strings.TrimSpace(f)] = struct{}{}
	}
	for _, req := range googleUnifiedScopes {
		if _, ok := granted[req]; !ok {
			return false
		}
	}
	return true
}

func (s *Server) googleHTTPClient() *http.Client {
	return &http.Client{Timeout: 20 * time.Second}
}

// checkExistingGoogleToken verifies whether the stored refresh_token is still accepted by Google
// (using grant_type=refresh_token, which consumes 0 refresh-token slots) and has all 4 unified scopes.
func checkExistingGoogleToken(ctx context.Context, hc *http.Client, gwCfg *vault.GoogleWorkspaceOAuth) (valid bool, hasAllScopes bool, reason string) {
	if gwCfg == nil || strings.TrimSpace(gwCfg.RefreshToken) == "" {
		return false, false, "chưa có refresh token trong Vault"
	}
	if strings.TrimSpace(gwCfg.ClientID) == "" || strings.TrimSpace(gwCfg.ClientSecret) == "" {
		return false, false, "thiếu Client ID hoặc Client Secret"
	}
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}

	form := url.Values{}
	form.Set("client_id", gwCfg.ClientID)
	form.Set("client_secret", gwCfg.ClientSecret)
	form.Set("refresh_token", gwCfg.RefreshToken)
	form.Set("grant_type", "refresh_token")

	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, googleOAuthTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return false, false, err.Error()
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := hc.Do(req)
	if err != nil {
		return false, false, err.Error()
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	if resp.StatusCode >= 300 {
		return false, false, fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	var out struct {
		AccessToken string `json:"access_token"`
		Scope       string `json:"scope"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || strings.TrimSpace(out.AccessToken) == "" {
		return false, false, "không nhận được access_token khi kiểm tra"
	}

	if hasAllGoogleScopes(out.Scope) {
		return true, true, ""
	}
	if strings.TrimSpace(out.Scope) != "" {
		return true, false, "token cũ chưa đủ 4 quyền (thiếu youtube.readonly hoặc scope mới)"
	}

	// Best-effort tokeninfo lookup when /token refresh omits the scope field.
	tiCtx, tiCancel := context.WithTimeout(ctx, 5*time.Second)
	defer tiCancel()
	tiURL := googleOAuthTokenInfoURL + "?access_token=" + url.QueryEscape(out.AccessToken)
	if tiReq, err := http.NewRequestWithContext(tiCtx, http.MethodGet, tiURL, nil); err == nil {
		if tiResp, err := hc.Do(tiReq); err == nil {
			defer func() { _ = tiResp.Body.Close() }()
			if tiResp.StatusCode == http.StatusOK {
				var ti struct {
					Scope string `json:"scope"`
				}
				if json.NewDecoder(io.LimitReader(tiResp.Body, 64*1024)).Decode(&ti) == nil && strings.TrimSpace(ti.Scope) != "" {
					if hasAllGoogleScopes(ti.Scope) {
						return true, true, ""
					}
					return true, false, "token cũ chưa đủ 4 quyền (thiếu youtube.readonly hoặc scope mới)"
				}
			}
		}
	}

	if len(gwCfg.Scopes) > 0 && hasAllGoogleScopes(strings.Join(gwCfg.Scopes, " ")) {
		return true, true, ""
	}
	return true, false, "chưa xác nhận đủ quyền youtube.readonly trên token cũ"
}

func revokeGoogleToken(ctx context.Context, hc *http.Client, token string) error {
	tok := strings.TrimSpace(token)
	if tok == "" {
		return nil
	}
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	revCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	form := url.Values{}
	form.Set("token", tok)
	req, err := http.NewRequestWithContext(revCtx, http.MethodPost, googleOAuthRevokeURL, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		return fmt.Errorf("google revoke HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return nil
}

func (lp *LinkPortal) createGoogleOAuthSession(clientID, guildID, channelID, existingEmail string, alreadyHealthy, needsConsent bool, youtubeAuth *vault.YouTubeOAuth) (entry *pendingGoogleOAuth, portalURL, loginURL, forceLoginURL string, err error) {
	b1 := make([]byte, 16)
	b2 := make([]byte, 16)
	if _, err := rand.Read(b1); err != nil {
		return nil, "", "", "", err
	}
	if _, err := rand.Read(b2); err != nil {
		return nil, "", "", "", err
	}
	sid := hex.EncodeToString(b1)
	state := hex.EncodeToString(b2)
	redir := resolveGoogleRedirectURIForClient(clientID)
	sess := &pendingGoogleOAuth{
		SessionID:       sid,
		State:           state,
		RedirectURI:     redir,
		AuthURL:         buildGoogleWorkspaceConsentURL(clientID, redir, state, needsConsent),
		ForceConsentURL: buildGoogleWorkspaceConsentURL(clientID, redir, state, true),
		GuildID:         strings.TrimSpace(guildID),
		ChannelID:       strings.TrimSpace(channelID),
		ExistingEmail:   strings.TrimSpace(existingEmail),
		AlreadyHealthy:  alreadyHealthy,
		NeedsConsent:    needsConsent,
		ExpiresAt:       time.Now().Add(15 * time.Minute),
	}

	if youtubeAuth != nil {
		sess.YouTubeAuth = youtubeAuth
		u, err := url.Parse(sess.ForceConsentURL)
		if err != nil {
			return nil, "", "", "", err
		}
		q := u.Query()
		q.Set("scope", youtubeWatchScope)
		q.Set("prompt", "select_account consent")
		q.Del("include_granted_scopes")
		u.RawQuery = q.Encode()
		sess.AuthURL, sess.ForceConsentURL = u.String(), u.String()
	}
	lp.mu.Lock()
	now := time.Now()
	for k, v := range lp.googleOAuths {
		if now.After(v.ExpiresAt) {
			delete(lp.googleOAuths, k)
		}
	}
	if lp.googleOAuths == nil {
		lp.googleOAuths = make(map[string]*pendingGoogleOAuth)
	}
	lp.googleOAuths[sid] = sess
	lp.mu.Unlock()

	base := resolveGooglePortalBase(lp)
	portalURL = fmt.Sprintf("%s/oauth/google?sid=%s", base, sid)
	loginURL = fmt.Sprintf("%s/oauth/google/go?sid=%s", base, sid)
	forceLoginURL = loginURL + "&force=1"
	cp := *sess
	return &cp, portalURL, loginURL, forceLoginURL, nil
}

func (lp *LinkPortal) lookupGoogleOAuthBySID(sid string) (*pendingGoogleOAuth, bool) {
	sid = strings.TrimSpace(sid)
	if sid == "" {
		return nil, false
	}
	lp.mu.Lock()
	defer lp.mu.Unlock()
	e, ok := lp.googleOAuths[sid]
	if !ok || time.Now().After(e.ExpiresAt) {
		delete(lp.googleOAuths, sid)
		return nil, false
	}
	cp := *e
	return &cp, true
}

func (lp *LinkPortal) lookupGoogleOAuthByState(state string) (*pendingGoogleOAuth, bool) {
	state = strings.TrimSpace(state)
	if state == "" {
		return nil, false
	}
	lp.mu.Lock()
	defer lp.mu.Unlock()
	now := time.Now()
	for k, e := range lp.googleOAuths {
		if now.After(e.ExpiresAt) {
			delete(lp.googleOAuths, k)
			continue
		}
		if e.State == state {
			cp := *e
			return &cp, true
		}
	}
	return nil, false
}

func (lp *LinkPortal) markGoogleOAuthDone(sid string, res googleExchangeResult, msg string) {
	lp.mu.Lock()
	if e, ok := lp.googleOAuths[sid]; ok {
		e.Completed = true
		e.Email = res.Email
		e.RevokedOldCount = res.RevokedOldCount
		e.ReusedExisting = res.ReusedExisting
		e.ResultMsg = msg
	}
	lp.mu.Unlock()
}

func (lp *LinkPortal) registerGoogleOAuthRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /oauth/google", lp.handleGetGoogleOAuthPortal)
	mux.HandleFunc("GET /oauth/google/go", lp.handleGetGoogleOAuthGo)
	mux.HandleFunc("GET /oauth/google/callback", lp.handleGetGoogleOAuthCallback)
	mux.HandleFunc("POST /oauth/google/watch-like", lp.handleWatchLike)
	mux.HandleFunc("POST /oauth/google/manual", lp.handlePostGoogleOAuthManual)
	mux.HandleFunc("GET /oauth/google/status", lp.handleGetGoogleOAuthStatus)
}

func (lp *LinkPortal) handleGetGoogleOAuthGo(w http.ResponseWriter, r *http.Request) {
	sid := strings.TrimSpace(r.URL.Query().Get("sid"))
	entry, ok := lp.lookupGoogleOAuthBySID(sid)
	if !ok {
		renderGooglePortalHTML(w, http.StatusBadRequest, "Phiên Google OAuth đã hết hạn", `
<div class="badge warn">Phiên không hợp lệ hoặc quá 15 phút</div>
<p class="lead">Phiên đăng nhập Google này đã hết hạn hoặc không tồn tại.</p>
<p>Vui lòng quay lại Discord và chạy lại <code>/google-connect</code> để lấy nút đăng nhập mới.</p>`)
		return
	}
	targetURL := entry.AuthURL
	if strings.TrimSpace(r.URL.Query().Get("force")) == "1" && strings.TrimSpace(entry.ForceConsentURL) != "" {
		targetURL = entry.ForceConsentURL
	}
	http.Redirect(w, r, targetURL, http.StatusFound)
}

func (s *Server) handleVaultGoogleOAuthStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
		AuthCode     string `json:"auth_code"`
		GuildID      string `json:"guild_id"`
		ChannelID    string `json:"channel_id"`
		SessionID    string `json:"session_id"`
		UseDefault   bool   `json:"use_default"`
		Force        bool   `json:"force"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}

	defID, defSecret, defType, _, hasDefaultJSON := loadDefaultGoogleClientJSON()

	if strings.TrimSpace(in.ClientID) != "" && strings.TrimSpace(in.ClientSecret) != "" {
		if err := s.vault.SetGoogleWorkspaceClient(in.ClientID, in.ClientSecret); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	} else if in.UseDefault {
		if !hasDefaultJSON {
			writeJSONError(w, http.StatusBadRequest, "chưa có file cấu hình OAuth mặc định trên server")
			return
		}
		if err := s.vault.SetGoogleWorkspaceClient(defID, defSecret); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	gwCfg, err := s.vault.GetGoogleWorkspaceOAuth()
	if err != nil || gwCfg.ClientID == "" || gwCfg.ClientSecret == "" {
		if hasDefaultJSON {
			if setErr := s.vault.SetGoogleWorkspaceClient(defID, defSecret); setErr == nil {
				gwCfg, err = s.vault.GetGoogleWorkspaceOAuth()
			}
		}
	}
	if err != nil || gwCfg == nil || gwCfg.ClientID == "" || gwCfg.ClientSecret == "" {
		writeJSONError(w, http.StatusBadRequest, "chưa có Google OAuth Client ID & Client Secret; vui lòng bấm nút Tự nhập Client ID & Secret")
		return
	}

	clientSource := "custom"
	clientType := "custom"
	if hasDefaultJSON && strings.TrimSpace(gwCfg.ClientID) == defID {
		clientSource = "default_json"
		clientType = defType
	}

	if strings.TrimSpace(in.AuthCode) != "" {
		var sessEntry *pendingGoogleOAuth
		redir := resolveGoogleRedirectURIForClient(gwCfg.ClientID)
		if sid := strings.TrimSpace(in.SessionID); sid != "" && s.linkPortal != nil {
			if e, ok := s.linkPortal.lookupGoogleOAuthBySID(sid); ok {
				if e.YouTubeAuth != nil {
					writeJSONError(w, http.StatusBadRequest, "hoàn tất liên kết YouTube qua cổng đăng nhập")
					return
				}
				sessEntry = e
				if strings.TrimSpace(e.RedirectURI) != "" {
					redir = e.RedirectURI
				}
			}
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(in.AuthCode)), "http://localhost") {
			redir = "http://localhost"
		}
		res, exErr := s.exchangeGoogleWorkspaceCode(r.Context(), gwCfg.ClientID, gwCfg.ClientSecret, redir, in.AuthCode)
		if exErr != nil {
			writeJSONError(w, http.StatusBadRequest, exErr.Error())
			return
		}
		msg := formatGoogleConnectedMessage(res)
		if sessEntry != nil && s.linkPortal != nil {
			s.linkPortal.markGoogleOAuthDone(sessEntry.SessionID, res, msg)
		}
		writeJSONOK(w, map[string]any{
			"ok":              true,
			"stage":           "connected",
			"email":           res.Email,
			"revoked_old":     res.RevokedOldCount,
			"reused_existing": res.ReusedExisting,
			"scopes":          googleUnifiedScopes,
			"message":         msg,
		})
		return
	}

	valid, hasAllScopes, checkReason := checkExistingGoogleToken(r.Context(), s.googleHTTPClient(), gwCfg)
	alreadyHealthy := valid && hasAllScopes
	needsConsent := !alreadyHealthy || in.Force

	var sessionID, portalURL, loginURL, forceLoginURL, authURL, redirectURI string
	if s.linkPortal != nil {
		entry, pURL, lURL, fURL, sessErr := s.linkPortal.createGoogleOAuthSession(gwCfg.ClientID, in.GuildID, in.ChannelID, gwCfg.Email, alreadyHealthy, needsConsent, nil)
		if sessErr != nil {
			writeJSONError(w, http.StatusInternalServerError, "không thể tạo phiên đăng nhập Google: "+sessErr.Error())
			return
		}
		sessionID = entry.SessionID
		portalURL = pURL
		loginURL = lURL
		forceLoginURL = fURL
		authURL = entry.AuthURL
		redirectURI = entry.RedirectURI
	} else {
		redirectURI = resolveGoogleRedirectURIForClient(gwCfg.ClientID)
		authURL = buildGoogleWorkspaceConsentURL(gwCfg.ClientID, redirectURI, "", needsConsent)
	}

	stage := "need_consent"
	var msg string
	if alreadyHealthy && !in.Force {
		stage = "already_connected"
		acct := gwCfg.Email
		if acct == "" {
			acct = "Google Account"
		}
		msg = fmt.Sprintf(
			"✅ **Google OAuth (`%s`) đang hoạt động tốt với đủ 4 quyền** (Gmail, Calendar, YouTube, Email) — không cần cấp thêm Refresh Token mới (tránh tốn slot trong giới hạn 100 token).\nNếu muốn đổi tài khoản hoặc cấp lại, bấm nút bên dưới (hiệu lực 15 phút).",
			acct,
		)
	} else {
		modeHint := "Sau khi cấp quyền, Google tự động quay về cổng Web UI để hoàn tất."
		if !isDomainRedirectURI(redirectURI) {
			modeHint = fmt.Sprintf("Sau khi cấp quyền, trình duyệt chuyển sang `%s/?code=...`; hãy bấm ngay nút **Dán link fallback / mã code** ở bên dưới để hoàn tất trong 1 chạm.", redirectURI)
		}
		reasonNote := ""
		if valid && !hasAllScopes && checkReason != "" {
			reasonNote = "\n> Lý do cần nâng cấp quyền: " + checkReason
		}
		msg = fmt.Sprintf(
			"🔐 **Cổng Đăng nhập Google OAuth 2.0** (Gmail · Calendar · YouTube)%s\n-# %s",
			reasonNote, modeHint,
		)
	}

	writeJSONOK(w, map[string]any{
		"ok":               true,
		"stage":            stage,
		"session_id":       sessionID,
		"already_healthy":  alreadyHealthy,
		"needs_consent":    needsConsent,
		"client_source":    clientSource,
		"client_type":      clientType,
		"has_default_json": hasDefaultJSON,
		"existing_email":   strings.TrimSpace(gwCfg.Email),
		"portal_url":       portalURL,
		"login_url":        loginURL,
		"force_login_url":  forceLoginURL,
		"auth_url":         authURL,
		"redirect_uri":     redirectURI,
		"message":          msg,
	})
}

func (s *Server) handleVaultGoogleOAuthFinish(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AuthCode string `json:"auth_code"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	gwCfg, err := s.vault.GetGoogleWorkspaceOAuth()
	if err != nil || gwCfg.ClientID == "" || gwCfg.ClientSecret == "" {
		writeJSONError(w, http.StatusBadRequest, "chưa cấu hình Google OAuth Client ID/Secret")
		return
	}
	redir := resolveGoogleRedirectURIForClient(gwCfg.ClientID)
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(in.AuthCode)), "http://localhost") {
		redir = "http://localhost"
	}
	res, err := s.exchangeGoogleWorkspaceCode(r.Context(), gwCfg.ClientID, gwCfg.ClientSecret, redir, in.AuthCode)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":              true,
		"email":           res.Email,
		"revoked_old":     res.RevokedOldCount,
		"reused_existing": res.ReusedExisting,
		"scopes":          googleUnifiedScopes,
		"message":         formatGoogleConnectedMessage(res),
	})
}

type googleOAuthTokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
}

func exchangeGoogleOAuthCode(ctx context.Context, hc *http.Client, clientID, clientSecret, redirectURI, rawCodeOrURL string) (googleOAuthTokenResponse, error) {
	code, err := mcpeco.ExtractOAuthCode(rawCodeOrURL)
	if err != nil {
		return googleOAuthTokenResponse{}, err
	}
	if strings.TrimSpace(redirectURI) == "" {
		redirectURI = "http://localhost"
	}

	form := url.Values{}
	form.Set("code", code)
	form.Set("client_id", clientID)
	form.Set("client_secret", clientSecret)
	form.Set("redirect_uri", redirectURI)
	form.Set("grant_type", "authorization_code")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, googleOAuthTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return googleOAuthTokenResponse{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := hc.Do(req)
	if err != nil {
		return googleOAuthTokenResponse{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode >= 300 {
		return googleOAuthTokenResponse{}, fmt.Errorf("google token exchange HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	var tokResp googleOAuthTokenResponse
	if err := json.Unmarshal(raw, &tokResp); err != nil {
		return googleOAuthTokenResponse{}, err
	}
	return tokResp, nil
}

func (s *Server) exchangeGoogleWorkspaceCode(ctx context.Context, clientID, clientSecret, redirectURI, rawCodeOrURL string) (googleExchangeResult, error) {
	// Snapshot active refresh tokens and their owning client_id before exchanging.
	oldEntries, _ := s.vault.ListActiveGoogleRefreshTokenEntries()
	trimmedClientID := strings.TrimSpace(clientID)

	hc := s.googleHTTPClient()
	tokResp, err := exchangeGoogleOAuthCode(ctx, hc, clientID, clientSecret, redirectURI, rawCodeOrURL)
	if err != nil {
		return googleExchangeResult{}, err
	}

	email := ""
	if gwExisting, err := s.vault.GetGoogleWorkspaceOAuth(); err == nil && gwExisting != nil {
		email = strings.TrimSpace(gwExisting.Email)
	}
	if tokResp.AccessToken != "" {
		if uReq, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, googleOAuthUserInfoURL, nil); reqErr == nil {
			uReq.Header.Set("Authorization", "Bearer "+tokResp.AccessToken)
			if uResp, err := hc.Do(uReq); err == nil {
				defer func() { _ = uResp.Body.Close() }()
				var ui struct {
					Email string `json:"email"`
				}
				if json.NewDecoder(io.LimitReader(uResp.Body, 64*1024)).Decode(&ui) == nil && strings.TrimSpace(ui.Email) != "" {
					email = strings.TrimSpace(ui.Email)
				}
			}
		}
	}
	if email == "" {
		email = "Google Account"
	}

	grantedScopes := googleUnifiedScopes
	if fields := strings.Fields(tokResp.Scope); len(fields) > 0 {
		grantedScopes = fields
	}

	// If Google reused an existing consent without returning a new refresh_token and Vault already holds one
	// for the same client_id (or legacy unknown client), keep the existing refresh_token intact without revoking it.
	if strings.TrimSpace(tokResp.RefreshToken) == "" {
		for _, oldEntry := range oldEntries {
			if oldEntry.Token != "" && (oldEntry.ClientID == "" || oldEntry.ClientID == trimmedClientID) {
				if err := s.vault.SetGoogleWorkspaceRefreshTokenWithScopes(oldEntry.Token, email, grantedScopes); err != nil {
					return googleExchangeResult{}, err
				}
				return googleExchangeResult{
					Email:          email,
					ReusedExisting: true,
				}, nil
			}
		}
		return googleExchangeResult{}, fmt.Errorf("google không trả về refresh_token (hãy bấm 'Cấp lại token có prompt=consent' trên cổng đăng nhập)")
	}

	// Safe anti-100-token protection:
	// Google OAuth /revoke invalidates the ENTIRE grant for a (client_id, user_account) pair, which would
	// immediately revoke the brand-new refresh_token if called on the same client_id after /token exchange.
	// Therefore only revoke old tokens minted by a DIFFERENT client_id (e.g., migrating Desktop -> Web client
	// or legacy separate YouTube client).
	revokedCount := 0
	for _, oldEntry := range oldEntries {
		if oldEntry.Token == "" || oldEntry.Token == tokResp.RefreshToken {
			continue
		}
		if oldEntry.ClientID == "" || oldEntry.ClientID == trimmedClientID {
			continue
		}
		if revErr := revokeGoogleToken(ctx, hc, oldEntry.Token); revErr != nil {
			if s.logger != nil {
				s.logger.Warn("revoke old google refresh token failed (continuing with new token)", "error", revErr.Error())
			}
			continue
		}
		revokedCount++
	}

	if err := s.vault.SetGoogleWorkspaceRefreshTokenWithScopes(tokResp.RefreshToken, email, grantedScopes); err != nil {
		return googleExchangeResult{}, err
	}
	return googleExchangeResult{
		Email:           email,
		RevokedOldCount: revokedCount,
	}, nil
}

func formatGoogleConnectedMessage(res googleExchangeResult) string {
	var extra []string
	if res.ReusedExisting {
		extra = append(extra, "giữ nguyên Refresh Token hiện tại (không tốn slot)")
	} else if res.RevokedOldCount > 0 {
		extra = append(extra, fmt.Sprintf("đã thu hồi %d Refresh Token cũ (luôn giữ 1 token duy nhất)", res.RevokedOldCount))
	} else {
		extra = append(extra, "đã kích hoạt 1 Refresh Token duy nhất")
	}
	return fmt.Sprintf("Đã kết nối Google (Gmail, Calendar & YouTube) cho **`%s`** thành công (%s).", res.Email, strings.Join(extra, ", "))
}

func (lp *LinkPortal) notifyGoogleConnected(ctx context.Context, channelID string, res googleExchangeResult) {
	if lp == nil || lp.server == nil || lp.server.notifier == nil {
		return
	}
	ch := strings.TrimSpace(channelID)
	if ch == "" {
		ch = strings.TrimSpace(os.Getenv("DISCORD_NOTIFY_CHANNEL_ID"))
	}
	if ch == "" {
		return
	}
	note := "Đã kích hoạt 1 Refresh Token duy nhất."
	if res.ReusedExisting {
		note = "Tái sử dụng Refresh Token hiện tại (0 slot mới)."
	} else if res.RevokedOldCount > 0 {
		note = fmt.Sprintf("Đã tự động thu hồi %d Refresh Token cũ trên Google (luôn giữ tối đa 1 token).", res.RevokedOldCount)
	}
	embed := DiscordEmbed{
		Title:       "✅ Đã kết nối Google OAuth 2.0",
		Description: fmt.Sprintf("Tài khoản **%s** đã sẵn sàng cho **Gmail**, **Lịch Google**, **YouTube** và **OTP Vault**.\n-# %s", res.Email, note),
		Color:       embedColorGreen,
		Fields: []DiscordEmbedField{
			{Name: "Quyền đã cấp", Value: "Gmail · Lịch Google · YouTube · Email", Inline: false},
		},
		Footer:              &DiscordEmbedFooter{Text: "Cổng Google OAuth · FXZ harness"},
		NotificationPreview: fmt.Sprintf("✅ Đã kết nối Google (%s) · Gmail, Calendar & YouTube", res.Email),
		Components: []DiscordActionRow{
			makeActionRow(
				makeCustomButton("Theo dõi YouTube", "ui:go:yt-watch", discordButtonPrimary),
				makeCustomButton("Nguồn đang theo dõi", "ui:go:yt-list", discordButtonSecondary),
				makeCustomButton("Mở Bảng điều khiển", "ui:go:fxz", discordButtonSecondary),
			),
		},
	}
	sendCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_ = lp.server.notifier.SendEmbedToChannel(sendCtx, ch, embed)
}

func (lp *LinkPortal) handleGetGoogleOAuthPortal(w http.ResponseWriter, r *http.Request) {
	sid := strings.TrimSpace(r.URL.Query().Get("sid"))
	if sid == "" {
		renderGooglePortalHTML(w, http.StatusOK, "Cổng Đăng nhập Google OAuth 2.0", `
<div class="badge info">Yêu cầu phiên từ Discord</div>
<p class="lead">Trang này dùng để liên kết tài khoản Google cho <strong>Gmail</strong>, <strong>Google Calendar</strong> và <strong>YouTube</strong> trên <strong>FXZ harness</strong>.</p>
<div class="box">
  <div class="step"><strong>Bước 1:</strong> Mở Discord và chạy lệnh <code>/google-connect</code>.</div>
  <div class="step"><strong>Bước 2:</strong> Mở đường dẫn riêng tư (hiệu lực 15 phút) mà bot trả về để đăng nhập Google tại đây.</div>
</div>
<p class="muted">Để bảo vệ hệ thống, cổng chỉ nhận đăng nhập qua phiên một lần khởi tạo từ Discord.</p>`)
		return
	}

	entry, ok := lp.lookupGoogleOAuthBySID(sid)
	if !ok {
		renderGooglePortalHTML(w, http.StatusBadRequest, "Phiên Google OAuth đã hết hạn", `
<div class="badge warn">Phiên không hợp lệ hoặc quá 15 phút</div>
<p class="lead">Phiên đăng nhập Google này đã hết hạn hoặc không tồn tại.</p>
<p>Vui lòng quay lại Discord và chạy lại <code>/google-connect</code> để nhận liên kết mới.</p>`)
		return
	}

	if entry.YouTubeAuth != nil {
		lp.renderYouTubeConnect(w, entry)
		return
	}

	if entry.Completed {
		revokeInfo := "Đã lưu và tái sử dụng 1 Refresh Token duy nhất (dùng grant_type=refresh_token, không tốn slot mới)."
		if entry.ReusedExisting {
			revokeInfo = "Đã giữ nguyên Refresh Token hiện tại (không tiêu tốn slot mới trong giới hạn 100 token)."
		} else if entry.RevokedOldCount > 0 {
			revokeInfo = fmt.Sprintf("Đã thu hồi %d Refresh Token của OAuth Client cũ trước khi lưu token mới.", entry.RevokedOldCount)
		}
		discordURL := "https://discord.com/app"
		if entry.GuildID != "" && entry.ChannelID != "" {
			discordURL = fmt.Sprintf("https://discord.com/channels/%s/%s", url.PathEscape(entry.GuildID), url.PathEscape(entry.ChannelID))
		}
		renderGooglePortalHTML(w, http.StatusOK, "Kết nối Google thành công!", fmt.Sprintf(`
<div class="badge ok">Đã kết nối · Sẵn sàng</div>
<p class="lead">Tài khoản <strong>%s</strong> đã được liên kết an toàn với <strong>FXZ harness</strong>.</p>
<div class="chips">
  <span>Gmail</span><span>Google Calendar</span><span>YouTube Read-Only</span><span>Email</span>
</div>
<div class="box">
  <div><strong>Chống tràn 100 token:</strong> %s</div>
  <div style="margin-top:6px">Bạn có thể quay lại Discord dùng ngay <code>/yt-my-playlists</code>, <code>/yt-sync</code>, Gmail hoặc Calendar.</div>
</div>
<div class="actions">
  <a class="btn primary" href="%s">Quay lại kênh Discord</a>
</div>`, html.EscapeString(entry.Email), html.EscapeString(revokeInfo), html.EscapeString(discordURL)))
		return
	}

	statusBadge := `<div class="badge warn">Cần cấp quyền / nâng cấp YouTube</div>`
	statusText := "Hệ thống cần cấp quyền đầy đủ 4 scope (Gmail, Google Calendar, YouTube Read-Only, Email)."
	if entry.AlreadyHealthy {
		statusBadge = `<div class="badge ok">Token hiện tại đang hoạt động đủ 4 quyền</div>`
		statusText = fmt.Sprintf("Tài khoản <strong>%s</strong> hiện đang hoạt động bình thường. Nếu không cần đổi tài khoản, bạn có thể đóng trang này để tiết kiệm slot Refresh Token.", html.EscapeString(entry.ExistingEmail))
	} else if entry.ExistingEmail != "" {
		statusText = fmt.Sprintf("Tài khoản hiện tại: <strong>%s</strong>. Cần đăng nhập lại để cập nhật đủ quyền (bao gồm YouTube Read-Only).", html.EscapeString(entry.ExistingEmail))
	}

	modeDesc := fmt.Sprintf("Chế độ tự động: Sau khi bấm cho phép trên Google, trình duyệt sẽ tự quay về <code>%s</code> để hoàn tất không cần copy URL.", html.EscapeString(entry.RedirectURI))
	if !isDomainRedirectURI(entry.RedirectURI) {
		modeDesc = fmt.Sprintf("Chế độ thủ công: Sau khi cấp quyền, Google sẽ chuyển sang <code>%s/?code=...</code> (trình duyệt báo không kết nối được localhost là bình thường). Copy toàn bộ URL đó dán vào ô Bước 2 bên dưới.", html.EscapeString(entry.RedirectURI))
	}

	secondaryBtn := ""
	if entry.AlreadyHealthy {
		secondaryBtn = fmt.Sprintf(`<a class="btn secondary" href="%s">Cấp lại Token mới / Đổi tài khoản (prompt=consent)</a>`, html.EscapeString(entry.ForceConsentURL))
	}

	manualBlock := fmt.Sprintf(`
<div class="box">
  <div><strong>Bước 2 (Dự phòng):</strong> Dán URL callback nếu không tự chuyển trang</div>
  <form method="POST" action="/oauth/google/manual" style="margin-top:10px">
    <input type="hidden" name="sid" value="%s" />
    <input type="text" name="callback_url" required placeholder="Dán URL chứa ?code=... hoặc mã code" />
    <button class="btn primary" type="submit">Hoàn tất kết nối</button>
  </form>
</div>`, html.EscapeString(entry.SessionID))
	if isDomainRedirectURI(entry.RedirectURI) {
		manualBlock = fmt.Sprintf(`
<details class="box">
  <summary style="cursor:pointer;font-weight:600">Dự phòng: Dán URL callback thủ công nếu cần</summary>
  <form method="POST" action="/oauth/google/manual" style="margin-top:10px">
    <input type="hidden" name="sid" value="%s" />
    <input type="text" name="callback_url" required placeholder="Dán URL chứa ?code=... hoặc mã code" />
    <button class="btn secondary" type="submit">Hoàn tất kết nối</button>
  </form>
</details>`, html.EscapeString(entry.SessionID))
	}

	body := fmt.Sprintf(`
%s
<p class="lead">%s</p>
<div class="chips">
  <span>Gmail</span><span>Google Calendar</span><span>YouTube Read-Only</span><span>Email</span>
</div>
<div class="box">
  <div><strong>Bước 1:</strong> Đăng nhập Google &amp; xác nhận quyền</div>
  <div class="actions">
    <a class="btn primary" href="%s">Đăng nhập bằng Google</a>
    %s
  </div>
  <p class="muted" style="margin:10px 0 0">%s</p>
</div>
%s
<p class="muted">Bảo vệ 100 Refresh Token: tái sử dụng token qua <code>refresh_token</code> (0 slot mới) và chỉ thu hồi token khi chuyển sang OAuth Client khác · Phiên hết hạn lúc %s.</p>
<script>setInterval(async()=>{try{const r=await fetch('/oauth/google/status?sid=%s');const d=await r.json();if(d.completed){location.reload();}}catch(e){}},3000);</script>`,
		statusBadge,
		statusText,
		html.EscapeString(entry.AuthURL),
		secondaryBtn,
		modeDesc,
		manualBlock,
		html.EscapeString(entry.ExpiresAt.Local().Format("15:04:05 ICT")),
		html.EscapeString(entry.SessionID),
	)
	renderGooglePortalHTML(w, http.StatusOK, "Kết nối Google OAuth 2.0", body)
}

func (lp *LinkPortal) handleGetGoogleOAuthCallback(w http.ResponseWriter, r *http.Request) {
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	entry, ok := lp.lookupGoogleOAuthByState(state)
	if !ok {
		renderGooglePortalHTML(w, http.StatusBadRequest, "Callback không hợp lệ hoặc đã hết hạn", `
<div class="badge warn">State không khớp hoặc quá 15 phút</div>
<p class="lead">Không tìm thấy phiên đăng nhập Google tương ứng với callback này.</p>
<p>Vui lòng quay lại Discord và chạy lại <code>/google-connect</code> để tạo phiên mới.</p>`)
		return
	}
	if errMsg := strings.TrimSpace(r.URL.Query().Get("error")); errMsg != "" {
		renderGooglePortalHTML(w, http.StatusBadRequest, "Google từ chối cấp quyền", fmt.Sprintf(`
<div class="badge warn">%s</div>
<p class="lead">Quá trình đăng nhập Google chưa hoàn tất.</p>
<p><a class="btn primary" href="/oauth/google?sid=%s">Thử đăng nhập lại</a></p>`,
			html.EscapeString(errMsg), html.EscapeString(entry.SessionID)))
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		renderGooglePortalHTML(w, http.StatusBadRequest, "Thiếu mã xác thực Google", fmt.Sprintf(`
<div class="badge warn">Missing ?code=</div>
<p>Callback từ Google không chứa mã <code>code</code>.</p>
<p><a class="btn primary" href="/oauth/google?sid=%s">Quay lại cổng đăng nhập</a></p>`, html.EscapeString(entry.SessionID)))
		return
	}

	if entry.YouTubeAuth != nil {
		lp.completeYouTubeConnect(w, r, entry, code)
		return
	}

	gwCfg, err := lp.server.vault.GetGoogleWorkspaceOAuth()
	if err != nil || gwCfg.ClientID == "" || gwCfg.ClientSecret == "" {
		renderGooglePortalHTML(w, http.StatusInternalServerError, "Thiếu cấu hình OAuth Client",
			"<p>Vault chưa có Google Client ID/Secret. Vui lòng chạy lại <code>/google-connect</code> trên Discord.</p>")
		return
	}
	res, err := lp.server.exchangeGoogleWorkspaceCode(r.Context(), gwCfg.ClientID, gwCfg.ClientSecret, entry.RedirectURI, code)
	if err != nil {
		renderGooglePortalHTML(w, http.StatusBadRequest, "Đổi mã OAuth thất bại", fmt.Sprintf(`
<div class="badge warn">Lỗi trao đổi token</div>
<p><code>%s</code></p>
<p class="muted">Token cũ (nếu có) vẫn được giữ nguyên an toàn, chưa bị thu hồi.</p>
<p><a class="btn primary" href="/oauth/google?sid=%s">Thử lại</a></p>`,
			html.EscapeString(err.Error()), html.EscapeString(entry.SessionID)))
		return
	}

	msg := formatGoogleConnectedMessage(res)
	lp.markGoogleOAuthDone(entry.SessionID, res, msg)
	lp.notifyGoogleConnected(r.Context(), entry.ChannelID, res)
	http.Redirect(w, r, "/oauth/google?sid="+url.QueryEscape(entry.SessionID), http.StatusFound)
}

func (lp *LinkPortal) handlePostGoogleOAuthManual(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderGooglePortalHTML(w, http.StatusBadRequest, "Lỗi biểu mẫu", "<p>Dữ liệu gửi lên không hợp lệ.</p>")
		return
	}
	sid := strings.TrimSpace(r.FormValue("sid"))
	cbURL := strings.TrimSpace(r.FormValue("callback_url"))
	entry, ok := lp.lookupGoogleOAuthBySID(sid)
	if !ok {
		renderGooglePortalHTML(w, http.StatusBadRequest, "Phiên đã hết hạn",
			"<p>Phiên 15 phút đã hết hạn. Vui lòng chạy lại <code>/google-connect</code> trên Discord.</p>")
		return
	}
	if entry.YouTubeAuth != nil {
		callback, err := url.Parse(cbURL)
		if err != nil || callback.Query().Get("state") != entry.State {
			renderGooglePortalHTML(w, http.StatusBadRequest, "URL xác thực không hợp lệ", "<p>Hãy dán URL đầy đủ sau khi Google xác thực.</p>")
			return
		}
		lp.completeYouTubeConnect(w, r, entry, callback.Query().Get("code"))
		return
	}
	gwCfg, err := lp.server.vault.GetGoogleWorkspaceOAuth()
	if err != nil || gwCfg.ClientID == "" || gwCfg.ClientSecret == "" {
		renderGooglePortalHTML(w, http.StatusInternalServerError, "Thiếu cấu hình OAuth Client",
			"<p>Vault chưa có Google Client ID/Secret.</p>")
		return
	}
	redir := entry.RedirectURI
	if strings.HasPrefix(strings.ToLower(cbURL), "http://localhost") {
		redir = "http://localhost"
	}
	res, err := lp.server.exchangeGoogleWorkspaceCode(r.Context(), gwCfg.ClientID, gwCfg.ClientSecret, redir, cbURL)
	if err != nil {
		renderGooglePortalHTML(w, http.StatusBadRequest, "Trao đổi OAuth thất bại", fmt.Sprintf(`
<div class="badge warn">Không thể đổi mã code</div>
<p><code>%s</code></p>
<p class="muted">Token cũ (nếu có) vẫn được giữ nguyên an toàn.</p>
<p><a class="btn primary" href="/oauth/google?sid=%s">Quay lại dán lại URL</a></p>`,
			html.EscapeString(err.Error()), html.EscapeString(entry.SessionID)))
		return
	}

	msg := formatGoogleConnectedMessage(res)
	lp.markGoogleOAuthDone(entry.SessionID, res, msg)
	lp.notifyGoogleConnected(r.Context(), entry.ChannelID, res)
	http.Redirect(w, r, "/oauth/google?sid="+url.QueryEscape(entry.SessionID), http.StatusFound)
}

func (lp *LinkPortal) handleGetGoogleOAuthStatus(w http.ResponseWriter, r *http.Request) {
	sid := strings.TrimSpace(r.URL.Query().Get("sid"))
	entry, ok := lp.lookupGoogleOAuthBySID(sid)
	w.Header().Set("Content-Type", "application/json")
	if !ok {
		_ = json.NewEncoder(w).Encode(map[string]any{"found": false, "completed": false})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"found":       true,
		"completed":   entry.Completed,
		"email":       entry.Email,
		"revoked_old": entry.RevokedOldCount,
		"message":     entry.ResultMsg,
	})
}

func renderGooglePortalHTML(w http.ResponseWriter, status int, title, bodyHTML string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="vi">
<head>
<meta charset="utf-8"/>
<meta name="viewport" content="width=device-width,initial-scale=1"/>
<title>%s · FXZ Harness</title>
<style>
*{box-sizing:border-box}
body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#020617;color:#e2e8f0;font-family:Inter,system-ui,-apple-system,sans-serif;padding:20px}
.card{max-width:540px;width:100%%;background:#0f172a;border:1px solid #1e293b;border-radius:16px;padding:28px;box-shadow:0 24px 60px rgba(0,0,0,.55)}
.brand{font-size:12px;letter-spacing:.08em;text-transform:uppercase;color:#818cf8;font-weight:700;margin-bottom:8px}
h1{margin:0 0 14px;font-size:22px;color:#f8fafc;line-height:1.3}
.lead{margin:0 0 14px;font-size:14.5px;line-height:1.6;color:#cbd5e1}
.badge{display:inline-block;padding:4px 10px;border-radius:999px;font-size:12px;font-weight:600;margin-bottom:12px}
.badge.ok{background:rgba(34,197,94,.14);color:#34d399;border:1px solid rgba(52,211,153,.3)}
.badge.warn{background:rgba(245,158,11,.14);color:#fbbf24;border:1px solid rgba(251,191,36,.3)}
.badge.info{background:rgba(99,102,241,.16);color:#a5b4fc;border:1px solid rgba(129,140,248,.3)}
.chips{display:flex;flex-wrap:wrap;gap:8px;margin:0 0 16px}
.chips span{background:#1e293b;border:1px solid #334155;color:#cbd5e1;font-size:12px;padding:4px 10px;border-radius:999px}
.box{background:#020617;border:1px solid #1e293b;border-radius:12px;padding:16px;margin:14px 0;font-size:13.5px;line-height:1.6}
.step{margin:6px 0}
.actions{display:flex;flex-direction:column;gap:10px;margin-top:12px}
.btn{display:block;width:100%%;text-align:center;padding:12px 16px;border:0;border-radius:10px;font-size:14.5px;font-weight:600;text-decoration:none;cursor:pointer}
.btn.primary{background:#4f46e5;color:#fff}
.btn.primary:hover{background:#4338ca}
.btn.secondary{background:#1e293b;color:#e2e8f0;border:1px solid #334155}
.btn.secondary:hover{background:#334155}
input[type=text]{width:100%%;padding:11px 12px;border-radius:9px;border:1px solid #334155;background:#0f172a;color:#f8fafc;margin-bottom:10px;font-family:ui-monospace,monospace;font-size:13px}
input[type=text]:focus{outline:2px solid #6366f1;border-color:#6366f1}
code{background:#1e293b;padding:2px 6px;border-radius:5px;color:#93c5fd;font-size:12.5px;word-break:break-all}
.muted{font-size:12.5px;color:#94a3b8;line-height:1.55}
</style>
</head>
<body><div class="card"><div class="brand">FXZ Harness · Google OAuth Portal</div><h1>%s</h1>%s</div></body></html>`,
		html.EscapeString(title), html.EscapeString(title), bodyHTML)
}
