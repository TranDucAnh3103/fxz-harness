package webhook

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpeco"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

type pendingCloudreveOAuth struct {
	State        string
	CodeVerifier string
	RedirectURI  string
	ChannelID    string
	ExpiresAt    time.Time
}

const cloudreveOAuthScopes = "openid profile email offline_access UserInfo.Write Workflow.Write Files.Write Shares.Write"

func cloudreveOAuthCreds() (clientID, clientSecret string, ok bool) {
	clientID = strings.TrimSpace(os.Getenv("CLOUDREVE_OAUTH_CLIENT_ID"))
	clientSecret = strings.TrimSpace(os.Getenv("CLOUDREVE_OAUTH_CLIENT_SECRET"))
	return clientID, clientSecret, clientID != "" && clientSecret != ""
}

func (lp *LinkPortal) cloudrevePortalBase() string {
	if lp != nil {
		return lp.portalPublicBase()
	}
	pub := strings.TrimRight(strings.TrimSpace(os.Getenv("LINK_PORTAL_PUBLIC_URL")), "/")
	if pub == "" {
		pub = "http://100.123.94.61:8091"
	}
	return pub
}

func (lp *LinkPortal) cloudreveOAuthStartURL() string {
	return lp.cloudrevePortalBase() + "/link/cloudreve/start"
}

func (lp *LinkPortal) cloudreveOAuthRedirectURI() string {
	if r := strings.TrimSpace(os.Getenv("CLOUDREVE_OAUTH_REDIRECT_URI")); r != "" {
		return r
	}
	return lp.cloudrevePortalBase() + "/link/cloudreve/callback"
}

func cloudreveLocalBaseURL() string {
	if b := strings.TrimRight(strings.TrimSpace(os.Getenv("CLOUDREVE_BASE_URL")), "/"); b != "" {
		return b
	}
	return mcpeco.CloudreveLocalDefaultURL
}

func cloudreveOAuthAuthorizeBase() string {
	if b := strings.TrimRight(strings.TrimSpace(os.Getenv("CLOUDREVE_OAUTH_AUTHORIZE_BASE")), "/"); b != "" {
		return b
	}
	return mcpeco.CloudreveTailscaleURL
}

func (lp *LinkPortal) createCloudreveOAuthSession(channelID string) (authURL, redirectURI string, expiresAt time.Time, err error) {
	clientID, _, ok := cloudreveOAuthCreds()
	if !ok {
		return "", "", time.Time{}, fmt.Errorf("chưa cấu hình CLOUDREVE_OAUTH_CLIENT_ID / CLOUDREVE_OAUTH_CLIENT_SECRET")
	}
	stateBytes := make([]byte, 24)
	if _, err := rand.Read(stateBytes); err != nil {
		return "", "", time.Time{}, err
	}
	state := hex.EncodeToString(stateBytes)

	verifierBytes := make([]byte, 32)
	if _, err := rand.Read(verifierBytes); err != nil {
		return "", "", time.Time{}, err
	}
	verifier := base64.RawURLEncoding.EncodeToString(verifierBytes)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	redirectURI = lp.cloudreveOAuthRedirectURI()
	ch := strings.TrimSpace(os.Getenv("DISCORD_CLOUDREVE_CHANNEL_ID"))
	if ch == "" {
		ch = strings.TrimSpace(channelID)
	}
	expiresAt = time.Now().Add(10 * time.Minute)

	lp.mu.Lock()
	if lp.cloudreveOAuths == nil {
		lp.cloudreveOAuths = make(map[string]*pendingCloudreveOAuth)
	}
	now := time.Now()
	for k, v := range lp.cloudreveOAuths {
		if now.After(v.ExpiresAt) {
			delete(lp.cloudreveOAuths, k)
		}
	}
	lp.cloudreveOAuths[state] = &pendingCloudreveOAuth{
		State:        state,
		CodeVerifier: verifier,
		RedirectURI:  redirectURI,
		ChannelID:    ch,
		ExpiresAt:    expiresAt,
	}
	lp.mu.Unlock()

	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", cloudreveOAuthScopes)
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	authURL = cloudreveOAuthAuthorizeBase() + "/session/authorize?" + q.Encode()
	return authURL, redirectURI, expiresAt, nil
}

func (lp *LinkPortal) consumeCloudreveOAuth(state string) (*pendingCloudreveOAuth, bool) {
	lp.mu.Lock()
	defer lp.mu.Unlock()
	if lp.cloudreveOAuths == nil {
		return nil, false
	}
	entry, ok := lp.cloudreveOAuths[state]
	if !ok {
		return nil, false
	}
	delete(lp.cloudreveOAuths, state)
	if time.Now().After(entry.ExpiresAt) {
		return nil, false
	}
	return entry, true
}

func (s *Server) registerCloudreveVaultRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /internal/vault/cloudreve/connect", s.withInternalAuth(s.handleVaultCloudreveConnect))
	mux.HandleFunc("POST /internal/vault/cloudreve/oauth-start", s.withInternalAuth(s.handleVaultCloudreveOAuthStart))
}

func (s *Server) handleVaultCloudreveOAuthStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ChannelID string `json:"channel_id"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in)

	lp := s.linkPortal
	if lp == nil {
		lp = NewLinkPortal(s)
	}
	startURL := lp.cloudreveOAuthStartURL()
	_, _, ok := cloudreveOAuthCreds()
	if !ok {
		writeJSONOK(w, map[string]any{
			"ok":               true,
			"oauth_configured": false,
			"login_url":        lp.cloudrevePortalBase() + "/link/cloudreve",
			"fallback_url":     lp.cloudrevePortalBase() + "/link/cloudreve",
			"message":          "Chưa cấu hình OAuth Client Cloudreve; hãy mở cổng liên kết thủ công.",
		})
		return
	}
	authURL, _, exp, err := lp.createCloudreveOAuthSession(in.ChannelID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":               true,
		"oauth_configured": true,
		"login_url":        startURL,
		"auth_url":         authURL,
		"fallback_url":     lp.cloudrevePortalBase() + "/link/cloudreve",
		"expires_at":       exp.UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleVaultCloudreveConnect(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email            string `json:"email"`
		BaseURL          string `json:"base_url"`
		AccessToken      string `json:"access_token"`
		RefreshToken     string `json:"refresh_token"`
		ClientID         string `json:"client_id"`
		DefaultUploadDir string `json:"default_upload_dir"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if strings.TrimSpace(in.BaseURL) == "" {
		in.BaseURL = mcpeco.CloudreveLocalDefaultURL
	}
	if err := validateLocalServiceURL(in.BaseURL); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	in.AccessToken = strings.TrimSpace(in.AccessToken)
	in.RefreshToken = strings.TrimSpace(in.RefreshToken)
	if in.AccessToken == "" && in.RefreshToken == "" {
		writeJSONError(w, http.StatusBadRequest, "cần nhập refresh_token hoặc access_token của Cloudreve")
		return
	}

	cr := mcpeco.NewCloudreveClient(s.vault)
	var accessExp, refreshExp string
	if in.RefreshToken != "" {
		pair, err := cr.RefreshTokens(r.Context(), in.BaseURL, in.RefreshToken)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, "Làm mới token Cloudreve thất bại: "+err.Error())
			return
		}
		in.AccessToken = pair.AccessToken
		if pair.RefreshToken != "" {
			in.RefreshToken = pair.RefreshToken
		}
		if !pair.AccessExpires.IsZero() {
			accessExp = pair.AccessExpires.UTC().Format(time.RFC3339)
		}
		if !pair.RefreshExpires.IsZero() {
			refreshExp = pair.RefreshExpires.UTC().Format(time.RFC3339)
		}
	}

	email, err := cr.VerifyAccessToken(r.Context(), in.BaseURL, in.AccessToken)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "Xác thực Cloudreve thất bại: "+err.Error())
		return
	}
	if strings.TrimSpace(in.Email) == "" {
		in.Email = email
	}
	if err := s.vault.SetCloudreveAccount(vault.CloudreveAccount{
		Email:            in.Email,
		BaseURL:          in.BaseURL,
		TailscaleURL:     mcpeco.CloudreveTailscaleURL,
		ClientID:         in.ClientID,
		AccessToken:      in.AccessToken,
		RefreshToken:     in.RefreshToken,
		AccessExpires:    accessExp,
		RefreshExpires:   refreshExp,
		DefaultUploadDir: in.DefaultUploadDir,
		AuthMode:         "refresh_token",
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSONOK(w, map[string]any{
		"ok":            true,
		"email":         in.Email,
		"web_url":       mcpeco.CloudreveWebURL,
		"tailscale_url": mcpeco.CloudreveTailscaleURL,
		"message":       fmt.Sprintf("Đã kết nối và lưu mã hóa tài khoản Cloudreve **%s** an toàn trên máy chủ.", in.Email),
	})
}

func (lp *LinkPortal) registerCloudreveRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /link/cloudreve", lp.handleGetCloudreveLink)
	mux.HandleFunc("POST /link/cloudreve", lp.handlePostCloudreveLink)
	mux.HandleFunc("GET /link/cloudreve/start", lp.handleCloudreveOAuthStart)
	mux.HandleFunc("GET /link/cloudreve/callback", lp.handleCloudreveOAuthCallback)
}

func (lp *LinkPortal) handleCloudreveOAuthStart(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := cloudreveOAuthCreds(); !ok {
		http.Redirect(w, r, "/link/cloudreve", http.StatusFound)
		return
	}
	authURL, _, _, err := lp.createCloudreveOAuthSession(strings.TrimSpace(os.Getenv("DISCORD_CLOUDREVE_CHANNEL_ID")))
	if err != nil {
		renderPortalHTML(w, http.StatusInternalServerError, "Không thể khởi tạo đăng nhập Cloudreve", "<p>"+html.EscapeString(err.Error())+"</p>")
		return
	}
	http.Redirect(w, r, authURL, http.StatusFound)
}

func (lp *LinkPortal) handleCloudreveOAuthCallback(w http.ResponseWriter, r *http.Request) {
	if oauthErr := strings.TrimSpace(r.URL.Query().Get("error")); oauthErr != "" {
		desc := strings.TrimSpace(r.URL.Query().Get("error_description"))
		renderPortalHTML(w, http.StatusBadRequest, "Đăng nhập Cloudreve bị hủy",
			fmt.Sprintf("<p>Cloudreve trả về: <code>%s</code> %s</p><p><a href=\"/link/cloudreve/start\" style=\"color:#38bdf8\">Thử đăng nhập lại</a></p>",
				html.EscapeString(oauthErr), html.EscapeString(desc)))
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	if code == "" || state == "" {
		renderPortalHTML(w, http.StatusBadRequest, "Thiếu mã xác thực",
			"<p>Không nhận được đủ tham số <code>code</code> / <code>state</code> từ Cloudreve. <a href=\"/link/cloudreve/start\" style=\"color:#38bdf8\">Đăng nhập lại</a>.</p>")
		return
	}
	entry, ok := lp.consumeCloudreveOAuth(state)
	if !ok {
		renderPortalHTML(w, http.StatusBadRequest, "Phiên đăng nhập đã hết hạn",
			"<p>Liên kết xác thực này đã được dùng hoặc quá hạn 10 phút. <a href=\"/link/cloudreve/start\" style=\"color:#38bdf8\">Bấm vào đây để đăng nhập lại</a>.</p>")
		return
	}
	clientID, clientSecret, ok := cloudreveOAuthCreds()
	if !ok {
		renderPortalHTML(w, http.StatusInternalServerError, "Chưa cấu hình OAuth Client",
			"<p>Vui lòng đặt <code>CLOUDREVE_OAUTH_CLIENT_ID</code> và <code>CLOUDREVE_OAUTH_CLIENT_SECRET</code>, hoặc dùng <a href=\"/link/cloudreve\" style=\"color:#38bdf8\">cổng thủ công</a>.</p>")
		return
	}

	baseURL := cloudreveLocalBaseURL()
	cr := mcpeco.NewCloudreveClient(lp.server.vault)
	pair, err := cr.ExchangeOAuthCode(r.Context(), baseURL, clientID, clientSecret, code, entry.RedirectURI, entry.CodeVerifier)
	if err != nil {
		renderPortalHTML(w, http.StatusBadGateway, "Đổi token Cloudreve thất bại",
			"<p>"+html.EscapeString(err.Error())+"</p><p><a href=\"/link/cloudreve/start\" style=\"color:#38bdf8\">Thử đăng nhập lại</a></p>")
		return
	}
	email, err := cr.VerifyAccessToken(r.Context(), baseURL, pair.AccessToken)
	if err != nil {
		renderPortalHTML(w, http.StatusUnauthorized, "Không đọc được thông tin tài khoản", "<p>"+html.EscapeString(err.Error())+"</p>")
		return
	}
	var accessExp, refreshExp string
	if !pair.AccessExpires.IsZero() {
		accessExp = pair.AccessExpires.UTC().Format(time.RFC3339)
	}
	if !pair.RefreshExpires.IsZero() {
		refreshExp = pair.RefreshExpires.UTC().Format(time.RFC3339)
	}
	defDir := "/"
	if old, oerr := lp.server.vault.GetCloudreveAccount(); oerr == nil && strings.TrimSpace(old.DefaultUploadDir) != "" {
		defDir = old.DefaultUploadDir
	}
	if err := lp.server.vault.SetCloudreveAccount(vault.CloudreveAccount{
		Email:            email,
		BaseURL:          baseURL,
		TailscaleURL:     mcpeco.CloudreveTailscaleURL,
		ClientID:         clientID,
		ClientSecret:     clientSecret,
		AccessToken:      pair.AccessToken,
		RefreshToken:     pair.RefreshToken,
		AccessExpires:    accessExp,
		RefreshExpires:   refreshExp,
		DefaultUploadDir: defDir,
		AuthMode:         "oauth2",
	}); err != nil {
		renderPortalHTML(w, http.StatusInternalServerError, "Lỗi lưu Vault", "<p>"+html.EscapeString(err.Error())+"</p>")
		return
	}

	targetCh := strings.TrimSpace(entry.ChannelID)
	if targetCh == "" {
		targetCh = strings.TrimSpace(os.Getenv("DISCORD_CLOUDREVE_CHANNEL_ID"))
	}
	if targetCh != "" && lp.server.notifier != nil {
		embed := DiscordEmbed{
			Title:       "✅ Đã kết nối Cloudreve thành công",
			Color:       embedColorGreen,
			Description: fmt.Sprintf("• **Tài khoản:** `%s`\n• **Chế độ:** OAuth2 tự gia hạn (lưu mã hóa Vault)\n\nNếu bạn đang có tệp chờ lưu ở trên, chỉ cần bấm **Lưu ngay (/)** — không cần gửi lại ảnh.", email),
			Footer:      &DiscordEmbedFooter{Text: "FXZ Harness · Cloudreve v4"},
			Components: []DiscordActionRow{
				makeActionRow(
					makeLinkButton("Mở Web Cloudreve", mcpeco.CloudreveWebURL),
					makeLinkButton("Mở Tailscale HTTPS", mcpeco.CloudreveTailscaleURL),
				),
			},
		}
		if err := lp.server.notifier.SendEmbedToChannel(r.Context(), targetCh, embed); err != nil {
			_ = lp.server.notifier.SendToChannel(r.Context(), targetCh, fmt.Sprintf(
				"✅ **Đã kết nối Cloudreve thành công** (`%s`). Nếu có ảnh đang chờ ở trên, bấm **Lưu ngay (/)** để lưu luôn.",
				email,
			))
		}
	}

	renderPortalHTML(w, http.StatusOK, "Đăng nhập Cloudreve Thành công!", fmt.Sprintf(
		"<p>Tài khoản <code>%s</code> đã được kết nối tự động với <strong>FXZ Harness</strong> và mã hóa an toàn trong <code>vault.enc</code>.</p><p>Bot đã gửi thông báo xác nhận về Discord kênh <code>#kho-tai-lieu</code>. Bạn có thể đóng tab này và quay lại bấm <strong>Lưu ngay (/)</strong> nếu có tệp đang chờ.</p>",
		html.EscapeString(email),
	))
}

func (lp *LinkPortal) handleGetCloudreveLink(w http.ResponseWriter, _ *http.Request) {
	_, _, oauthOK := cloudreveOAuthCreds()
	oauthBlock := ""
	manualOpen := " open"
	if oauthOK {
		oauthBlock = `<a href="/link/cloudreve/start" style="display:block;text-align:center;text-decoration:none;width:100%;box-sizing:border-box;padding:13px 16px;border-radius:10px;background:#22c55e;color:#052e16;font-size:15px;font-weight:700;margin-bottom:16px">Đăng nhập trực tiếp bằng Cloudreve</a>`
		manualOpen = ""
	}
	body := fmt.Sprintf(`
<p>Liên kết <strong>Cloudreve v4</strong> với <strong>FXZ harness</strong> qua mạng Tailscale riêng (token tự gia hạn và mã hóa AES-256-GCM trong <code>vault.enc</code>):</p>
<div class="box">
  <div><span>Web SSO:</span> <strong>%s</strong></div>
  <div><span>Tailscale HTTPS:</span> <strong>%s</strong></div>
  <div><span>API nội bộ:</span> <code>%s</code></div>
</div>
%s
<details%s style="margin-top:8px">
  <summary style="cursor:pointer;font-size:13px;color:#94a3b8;margin-bottom:10px">Nâng cao: dán Refresh Token thủ công</summary>
  <form method="POST" action="/link/cloudreve">
    <label style="display:block;font-size:13px;color:#94a3b8;margin-bottom:6px">Refresh Token (từ phiên Cloudreve / OAuth CLI):</label>
    <input name="refresh_token" type="password" required style="width:100%%;box-sizing:border-box;padding:10px;border-radius:8px;border:1px solid #334155;background:#0f172a;color:#e2e8f0;margin-bottom:12px" />
    <label style="display:block;font-size:13px;color:#94a3b8;margin-bottom:6px">Thư mục mặc định:</label>
    <input name="default_dir" type="text" value="/" style="width:100%%;box-sizing:border-box;padding:10px;border-radius:8px;border:1px solid #334155;background:#0f172a;color:#e2e8f0;margin-bottom:16px" />
    <button type="submit">Xác nhận Liên kết Cloudreve</button>
  </form>
</details>`,
		html.EscapeString(mcpeco.CloudreveWebURL),
		html.EscapeString(mcpeco.CloudreveTailscaleURL),
		html.EscapeString(mcpeco.CloudreveLocalDefaultURL),
		oauthBlock,
		manualOpen,
	)
	renderPortalHTML(w, http.StatusOK, "Liên kết Cloudreve với FXZ harness", body)
}

func (lp *LinkPortal) handlePostCloudreveLink(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderPortalHTML(w, http.StatusBadRequest, "Lỗi biểu mẫu", "<p>Yêu cầu không hợp lệ.</p>")
		return
	}
	rtok := strings.TrimSpace(r.FormValue("refresh_token"))
	defDir := strings.TrimSpace(r.FormValue("default_dir"))
	if rtok == "" {
		renderPortalHTML(w, http.StatusBadRequest, "Thiếu Refresh Token", "<p>Vui lòng nhập Refresh Token hợp lệ.</p>")
		return
	}
	cr := mcpeco.NewCloudreveClient(lp.server.vault)
	pair, err := cr.RefreshTokens(r.Context(), mcpeco.CloudreveLocalDefaultURL, rtok)
	if err != nil {
		renderPortalHTML(w, http.StatusUnauthorized, "Xác thực thất bại", "<p>"+html.EscapeString(err.Error())+"</p>")
		return
	}
	email, err := cr.VerifyAccessToken(r.Context(), mcpeco.CloudreveLocalDefaultURL, pair.AccessToken)
	if err != nil {
		renderPortalHTML(w, http.StatusUnauthorized, "Không đọc được thông tin tài khoản", "<p>"+html.EscapeString(err.Error())+"</p>")
		return
	}
	var accessExp, refreshExp string
	if !pair.AccessExpires.IsZero() {
		accessExp = pair.AccessExpires.UTC().Format(time.RFC3339)
	}
	if !pair.RefreshExpires.IsZero() {
		refreshExp = pair.RefreshExpires.UTC().Format(time.RFC3339)
	}
	if err := lp.server.vault.SetCloudreveAccount(vault.CloudreveAccount{
		Email:            email,
		BaseURL:          mcpeco.CloudreveLocalDefaultURL,
		TailscaleURL:     mcpeco.CloudreveTailscaleURL,
		AccessToken:      pair.AccessToken,
		RefreshToken:     pair.RefreshToken,
		AccessExpires:    accessExp,
		RefreshExpires:   refreshExp,
		DefaultUploadDir: defDir,
		AuthMode:         "refresh_token",
	}); err != nil {
		renderPortalHTML(w, http.StatusInternalServerError, "Lỗi lưu Vault", "<p>"+html.EscapeString(err.Error())+"</p>")
		return
	}
	if ch := strings.TrimSpace(os.Getenv("DISCORD_CLOUDREVE_CHANNEL_ID")); ch != "" && lp.server.notifier != nil {
		_ = lp.server.notifier.SendToChannel(r.Context(), ch, fmt.Sprintf(
			"✅ **Liên kết Cloudreve thành công**\n> Tài khoản: `%s`\n> Web: %s · Tailscale: %s",
			email, mcpeco.CloudreveWebURL, mcpeco.CloudreveTailscaleURL,
		))
	}
	renderPortalHTML(w, http.StatusOK, "Liên kết Cloudreve Thành công!", fmt.Sprintf(
		"<p>Tài khoản <code>%s</code> đã được liên kết an toàn với <strong>FXZ harness</strong>.</p><p>Bạn có thể đóng tab này và quay lại Discord kênh <code>#kho-tai-lieu</code>.</p>",
		html.EscapeString(email),
	))
}

func (s *Server) uiCloudreveStatus(w http.ResponseWriter, ctx context.Context) {
	cr := mcpeco.NewCloudreveClient(s.vault)
	_, _, oauthOK := cloudreveOAuthCreds()
	loginURL := s.linkPortal.cloudrevePortalBase() + "/link/cloudreve"
	if oauthOK {
		loginURL = s.linkPortal.cloudreveOAuthStartURL()
	}
	out := map[string]any{
		"ok":               true,
		"web_url":          mcpeco.CloudreveWebURL,
		"tailscale_url":    mcpeco.CloudreveTailscaleURL,
		"oauth_configured": oauthOK,
		"login_url":        loginURL,
	}
	if ver, err := cr.Ping(ctx); err == nil {
		out["reachable"] = true
		out["version"] = ver
	} else {
		out["reachable"] = false
		out["ping_error"] = err.Error()
	}
	if acc, err := s.vault.GetCloudreveAccountSafe(); err == nil {
		out["connected"] = true
		out["account"] = acc
	} else {
		out["connected"] = false
	}
	if capRes, err := cr.GetCapacity(ctx); err == nil {
		out["capacity"] = capRes
	}
	writeJSONOK(w, out)
}

func (s *Server) uiCloudreveList(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	cr := mcpeco.NewCloudreveClient(s.vault)
	limit := in.Limit
	if limit <= 0 || limit > 25 {
		limit = 20
	}
	res, err := cr.ListDir(ctx, in.Path, 0, limit, "", "")
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":            true,
		"path":          res.Path,
		"count":         res.Count,
		"items":         res.Items,
		"web_url":       res.WebURL,
		"tailscale_url": res.TailscaleURL,
	})
}

func (s *Server) uiCloudreveSearch(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	cr := mcpeco.NewCloudreveClient(s.vault)
	items, mode, err := cr.SearchFiles(ctx, in.Query, 0)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":            true,
		"mode":          mode,
		"query":         in.Query,
		"count":         len(items),
		"items":         items,
		"web_url":       mcpeco.CloudreveWebURL,
		"tailscale_url": mcpeco.CloudreveTailscaleURL,
	})
}

func (s *Server) uiCloudreveMkdir(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	cr := mcpeco.NewCloudreveClient(s.vault)
	folder, err := cr.CreateFolder(ctx, in.Path)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{"ok": true, "folder": folder})
}

func (s *Server) uiCloudreveUploadLocal(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(120 * time.Second))
	cr := mcpeco.NewCloudreveClient(s.vault)
	dst := strings.TrimSpace(in.Dst)
	if dst == "" {
		dst = "/00-Inbox"
	}
	item, err := cr.UploadFromLocal(ctx, in.LocalPath, dst, in.Name)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":            true,
		"file":          item,
		"web_url":       item.WebURL,
		"tailscale_url": mcpeco.CloudreveTailscaleURL,
	})
}

func (s *Server) uiCloudreveUploadURL(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(120 * time.Second))
	cr := mcpeco.NewCloudreveClient(s.vault)
	dst := strings.TrimSpace(in.Dst)
	if dst == "" {
		dst = "/00-Inbox"
	}
	item, err := cr.UploadFromURL(ctx, in.URL, dst, in.Name, mcpeco.CloudreveMaxURLBytes)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":            true,
		"file":          item,
		"web_url":       item.WebURL,
		"tailscale_url": mcpeco.CloudreveTailscaleURL,
	})
}

func (s *Server) uiCloudreveShares(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	cr := mcpeco.NewCloudreveClient(s.vault)
	shares, err := cr.ListShares(ctx, in.Limit)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{"ok": true, "count": len(shares), "shares": shares, "web_url": mcpeco.CloudreveWebURL})
}

func (s *Server) uiCloudreveShareCreate(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	cr := mcpeco.NewCloudreveClient(s.vault)
	link, err := cr.CreateShare(ctx, in.Path, in.Password, in.ExpireSeconds, in.Downloads, in.Content)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{"ok": true, "url": link, "path": in.Path})
}

func (s *Server) uiCloudreveDelete(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	cr := mcpeco.NewCloudreveClient(s.vault)
	if in.SkipSoftDelete {
		if _, ok, err := s.vault.HasFreshSensitiveApproval("owner"); err != nil || !ok {
			writeJSONError(w, http.StatusForbidden, "Xóa vĩnh viễn yêu cầu xác thực Root PIN 6 số còn hạn 5 phút (/sec-verify-pin).")
			return
		}
	}
	if err := cr.DeleteFiles(ctx, []string{in.Path}, in.SkipSoftDelete); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{"ok": true, "deleted": true, "soft_deleted": !in.SkipSoftDelete, "path": in.Path})
}

func (s *Server) uiCloudreveRestore(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	cr := mcpeco.NewCloudreveClient(s.vault)
	if err := cr.RestoreFiles(ctx, []string{in.Path}); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{"ok": true, "restored": true, "path": in.Path})
}
