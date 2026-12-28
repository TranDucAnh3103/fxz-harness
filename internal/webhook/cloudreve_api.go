package webhook

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpeco"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

func (s *Server) registerCloudreveVaultRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /internal/vault/cloudreve/connect", s.withInternalAuth(s.handleVaultCloudreveConnect))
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
	mux.HandleFunc("GET /link/cloudreve/callback", lp.handleCloudreveOAuthCallback)
}

func (lp *LinkPortal) handleCloudreveOAuthCallback(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		renderPortalHTML(w, http.StatusBadRequest, "Thiếu mã xác thực", "<p>Không nhận được tham số <code>code</code> từ Cloudreve OAuth.</p>")
		return
	}
	clientID := strings.TrimSpace(os.Getenv("CLOUDREVE_OAUTH_CLIENT_ID"))
	clientSecret := strings.TrimSpace(os.Getenv("CLOUDREVE_OAUTH_CLIENT_SECRET"))
	if clientID == "" || clientSecret == "" {
		renderPortalHTML(w, http.StatusBadRequest, "Chưa cấu hình OAuth Client",
			"<p>Vui lòng đặt <code>CLOUDREVE_OAUTH_CLIENT_ID</code> và <code>CLOUDREVE_OAUTH_CLIENT_SECRET</code> (từ Admin → OAuth Clients trên Cloudreve), hoặc quay lại <a href=\"/link/cloudreve\" style=\"color:#38bdf8\">dán Refresh Token thủ công</a>.</p>")
		return
	}
	renderPortalHTML(w, http.StatusOK, "Đã nhận mã OAuth Cloudreve",
		"<p>Đã nhận authorization code an toàn. Hãy hoàn tất đổi token trên cổng <a href=\"/link/cloudreve\" style=\"color:#38bdf8\">/link/cloudreve</a>.</p>")
}

func (lp *LinkPortal) handleGetCloudreveLink(w http.ResponseWriter, _ *http.Request) {
	body := fmt.Sprintf(`
<p>Liên kết <strong>Cloudreve v4</strong> với <strong>FXZ harness</strong> qua mạng Tailscale riêng (token sẽ được mã hóa AES-256-GCM trong <code>vault.enc</code>):</p>
<div class="box">
  <div><span>Web SSO:</span> <strong>%s</strong></div>
  <div><span>Tailscale HTTPS:</span> <strong>%s</strong></div>
  <div><span>API nội bộ:</span> <code>%s</code></div>
</div>
<form method="POST" action="/link/cloudreve">
  <label style="display:block;font-size:13px;color:#94a3b8;margin-bottom:6px">Refresh Token (từ phiên Cloudreve / OAuth CLI):</label>
  <input name="refresh_token" type="password" required style="width:100%%;box-sizing:border-box;padding:10px;border-radius:8px;border:1px solid #334155;background:#0f172a;color:#e2e8f0;margin-bottom:12px" />
  <label style="display:block;font-size:13px;color:#94a3b8;margin-bottom:6px">Thư mục mặc định:</label>
  <input name="default_dir" type="text" value="/00-Inbox" style="width:100%%;box-sizing:border-box;padding:10px;border-radius:8px;border:1px solid #334155;background:#0f172a;color:#e2e8f0;margin-bottom:16px" />
  <button type="submit">Xác nhận Liên kết Cloudreve</button>
</form>`,
		html.EscapeString(mcpeco.CloudreveWebURL),
		html.EscapeString(mcpeco.CloudreveTailscaleURL),
		html.EscapeString(mcpeco.CloudreveLocalDefaultURL),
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
	out := map[string]any{
		"ok":            true,
		"web_url":       mcpeco.CloudreveWebURL,
		"tailscale_url": mcpeco.CloudreveTailscaleURL,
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
