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
	"github.com/tranducanh3103/harness-agent/internal/seccrypto"
)

func (lp *LinkPortal) portalPublicBase() string {
	pubBase := strings.TrimRight(strings.TrimSpace(os.Getenv("LINK_PORTAL_PUBLIC_URL")), "/")
	if pubBase == "" {
		pubBase = "http://100.123.94.61:8091"
	}
	return pubBase
}

// CreateRouterOAuthSession registers a 15-minute 9Router OAuth onboarding session and starts background polling.
func (lp *LinkPortal) CreateRouterOAuthSession(info mcpeco.NineRouterOAuthStart, channelID string) (string, string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	sid := hex.EncodeToString(b)
	entry := &pendingRouterOAuth{
		SessionID:    sid,
		Provider:     info.Provider,
		FlowType:     info.FlowType,
		AuthURL:      info.AuthURL,
		RedirectURI:  info.RedirectURI,
		State:        info.State,
		CodeVerifier: info.CodeVerifier,
		DeviceCode:   info.DeviceCode,
		UserCode:     info.UserCode,
		ChannelID:    strings.TrimSpace(channelID),
		ExpiresAt:    time.Now().Add(15 * time.Minute),
	}

	lp.mu.Lock()
	now := time.Now()
	for k, v := range lp.routerOAuths {
		if now.After(v.ExpiresAt) {
			delete(lp.routerOAuths, k)
		}
	}
	lp.routerOAuths[sid] = entry
	lp.mu.Unlock()

	portalURL := fmt.Sprintf("%s/link/9router?sid=%s", lp.portalPublicBase(), sid)

	// Start background poller for device-code or 9router callback-result auto-completion.
	go lp.pollRouterOAuthBackground(sid, info.IntervalSec)

	return sid, portalURL, nil
}

func (lp *LinkPortal) lookupRouterOAuth(sid string) (*pendingRouterOAuth, bool) {
	lp.mu.Lock()
	defer lp.mu.Unlock()
	e, ok := lp.routerOAuths[sid]
	if !ok || time.Now().After(e.ExpiresAt) {
		delete(lp.routerOAuths, sid)
		return nil, false
	}
	cp := *e
	return &cp, true
}

func (lp *LinkPortal) lookupLatestRouterOAuthByProvider(provider string) (*pendingRouterOAuth, bool) {
	p := strings.ToLower(strings.TrimSpace(provider))
	lp.mu.Lock()
	defer lp.mu.Unlock()
	var best *pendingRouterOAuth
	now := time.Now()
	for k, e := range lp.routerOAuths {
		if now.After(e.ExpiresAt) {
			delete(lp.routerOAuths, k)
			continue
		}
		if e.Completed {
			continue
		}
		if p != "" && e.Provider != p {
			continue
		}
		if best == nil || e.ExpiresAt.After(best.ExpiresAt) {
			cp := *e
			best = &cp
		}
	}
	return best, best != nil
}

func (lp *LinkPortal) markRouterOAuthDone(sid, msg string) {
	lp.mu.Lock()
	if e, ok := lp.routerOAuths[sid]; ok {
		e.Completed = true
		e.ResultMsg = msg
	}
	lp.mu.Unlock()
}

func (lp *LinkPortal) pollRouterOAuthBackground(sid string, intervalSec int) {
	if intervalSec < 3 {
		intervalSec = 4
	}
	nr := mcpeco.NewNineRouterClient(os.Getenv("NINEROUTER_BASE_URL"), os.Getenv("NINEROUTER_ENV_FILE"))
	ticker := time.NewTicker(time.Duration(intervalSec) * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-lp.stopCh:
			return
		case <-ticker.C:
		}
		entry, ok := lp.lookupRouterOAuth(sid)
		if !ok || entry.Completed {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		if entry.FlowType == "device" && entry.DeviceCode != "" {
			done, pending, _, err := nr.PollDeviceOAuth(ctx, entry.Provider, entry.DeviceCode)
			cancel()
			if done {
				msg := fmt.Sprintf("Đã kết nối nhà cung cấp **`%s`** trên 9Router-Go thành công (Device Flow).", entry.Provider)
				lp.markRouterOAuthDone(sid, msg)
				lp.notifyRouterDone(entry.ChannelID, msg)
				return
			}
			if !pending && err != nil {
				lp.markRouterOAuthDone(sid, "Lỗi Device OAuth: "+err.Error())
				return
			}
			continue
		}
		if entry.State != "" {
			rawCB, found, errMsg := nr.CheckCallbackResult(ctx, entry.State)
			if found && errMsg == "" && rawCB != "" {
				_, exErr := nr.CompleteOAuth(ctx, entry.Provider, entry.FlowType, rawCB, entry.RedirectURI, entry.CodeVerifier, entry.State)
				cancel()
				if exErr == nil {
					msg := fmt.Sprintf("Đã tự động nhận callback và kết nối **`%s`** trên 9Router-Go thành công!", entry.Provider)
					lp.markRouterOAuthDone(sid, msg)
					lp.notifyRouterDone(entry.ChannelID, msg)
					return
				}
				continue
			}
		}
		cancel()
	}
}

func (lp *LinkPortal) notifyRouterDone(channelID, msg string) {
	if lp.server == nil || lp.server.notifier == nil {
		return
	}
	ch := strings.TrimSpace(channelID)
	if ch == "" {
		ch = strings.TrimSpace(os.Getenv("DISCORD_NOTIFY_CHANNEL_ID"))
	}
	if ch == "" {
		ch = strings.TrimSpace(os.Getenv("DISCORD_GENERAL_CHANNEL_ID"))
	}
	if ch == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = lp.server.notifier.SendToChannel(ctx, ch, "**[FXZ harness · 9Router-Go]** "+msg)
}

func (lp *LinkPortal) handleGetRouterOAuth(w http.ResponseWriter, r *http.Request) {
	sid := strings.TrimSpace(r.URL.Query().Get("sid"))
	entry, ok := lp.lookupRouterOAuth(sid)
	if !ok {
		renderPortalHTML(w, http.StatusBadRequest, "Phiên kết nối 9Router đã hết hạn",
			"<p>Phiên đăng nhập này đã hết hạn (15 phút). Vui lòng yêu cầu lại trên Discord (ví dụ: <code>/router-oauth antigravity</code> hoặc nhắn <em>\"Thêm nhà cung cấp antigravity vào 9router\"</em>).</p>")
		return
	}
	if entry.Completed {
		renderPortalHTML(w, http.StatusOK, "Đã kết nối 9Router-Go thành công!",
			fmt.Sprintf("<p>%s</p><p>Bạn có thể đóng tab này và quay lại Discord.</p>", html.EscapeString(entry.ResultMsg)))
		return
	}

	var body string
	if entry.FlowType == "device" {
		body = fmt.Sprintf(`
<p>Kết nối nhà cung cấp <strong>%s</strong> vào <strong>9Router-Go</strong> (Device Code Flow):</p>
<div class="box">
  <div><span>Bước 1:</span> Copy mã xác nhận: <strong style="font-size:18px;color:#38bdf8">%s</strong></div>
  <div><span>Bước 2:</span> Mở trang đăng nhập bên dưới, dán mã và xác nhận. Hệ thống sẽ tự động nhận kết nối trong vài giây!</div>
</div>
<p><a href="%s" target="_blank" rel="noopener" style="display:block;text-align:center;padding:12px 16px;border-radius:10px;background:#2563eb;color:#fff;text-decoration:none;font-weight:600">Mở trang đăng nhập %s</a></p>
<p id="status" style="margin-top:14px;color:#94a3b8;font-size:13px">Đang tự động kiểm tra trạng thái đăng nhập...</p>
<script>setInterval(async()=>{try{const r=await fetch('/link/9router/status?sid=%s');const d=await r.json();if(d.completed){const st=document.getElementById('status');const el=document.createElement('strong');el.style.color='#34d399';el.textContent=d.message||'';st.replaceChildren(el);}}catch(e){}},3000);</script>`,
			html.EscapeString(entry.Provider),
			html.EscapeString(entry.UserCode),
			html.EscapeString(entry.AuthURL),
			html.EscapeString(entry.Provider),
			html.EscapeString(sid),
		)
	} else {
		body = fmt.Sprintf(`
<p>Kết nối nhà cung cấp <strong>%s</strong> vào <strong>9Router-Go</strong> qua 2 bước nhanh:</p>
<div class="box">
  <div><strong>Bước 1:</strong> Bấm nút bên dưới để mở trang đăng nhập tài khoản.</div>
  <div style="margin-top:10px"><a href="%s" target="_blank" rel="noopener" style="display:block;text-align:center;padding:11px 14px;border-radius:9px;background:#2563eb;color:#fff;text-decoration:none;font-weight:600">Mở trang đăng nhập %s</a></div>
</div>
<div class="box">
  <div><strong>Bước 2:</strong> Sau khi đăng nhập xong, trình duyệt sẽ chuyển sang <code>http://localhost:20128/callback?code=...</code> (nếu hiện lỗi không tải được trang localhost là bình thường). Copy toàn bộ URL trên thanh địa chỉ dán vào ô dưới và bấm Hoàn tất:</div>
  <form method="POST" action="/link/9router" style="margin-top:12px">
    <input type="hidden" name="sid" value="%s" />
    <input type="text" name="callback_url" required placeholder="Dán URL http://localhost:20128/callback?code=... hoặc mã code" style="width:100%%;box-sizing:border-box;padding:10px 12px;border-radius:8px;border:1px solid #334155;background:#020617;color:#f8fafc;margin-bottom:10px;font-family:monospace;font-size:13px" />
    <button type="submit">Hoàn tất & Lưu vào 9Router-Go</button>
  </form>
</div>
<p id="status" style="color:#94a3b8;font-size:12px">Hoặc mở trực tiếp Dashboard 9Router-Go qua Tailscale: <a href="%s" target="_blank" style="color:#38bdf8">%s</a></p>
<script>setInterval(async()=>{try{const r=await fetch('/link/9router/status?sid=%s');const d=await r.json();if(d.completed){location.reload();}}catch(e){}},3500);</script>`,
			html.EscapeString(entry.Provider),
			html.EscapeString(entry.AuthURL),
			html.EscapeString(entry.Provider),
			html.EscapeString(sid),
			html.EscapeString(mcpeco.NineRouterTailscaleURL),
			html.EscapeString(mcpeco.NineRouterTailscaleURL),
			html.EscapeString(sid),
		)
	}
	renderPortalHTML(w, http.StatusOK, "Kết nối "+entry.Provider+" -> 9Router-Go", body)
}

func (lp *LinkPortal) handlePostRouterOAuth(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderPortalHTML(w, http.StatusBadRequest, "Lỗi biểu mẫu", "<p>Dữ liệu không hợp lệ.</p>")
		return
	}
	sid := strings.TrimSpace(r.FormValue("sid"))
	cbURL := strings.TrimSpace(r.FormValue("callback_url"))
	entry, ok := lp.lookupRouterOAuth(sid)
	if !ok {
		renderPortalHTML(w, http.StatusBadRequest, "Phiên đã hết hạn", "<p>Vui lòng tạo link kết nối mới trên Discord.</p>")
		return
	}
	nr := mcpeco.NewNineRouterClient(os.Getenv("NINEROUTER_BASE_URL"), os.Getenv("NINEROUTER_ENV_FILE"))
	_, err := nr.CompleteOAuth(r.Context(), entry.Provider, entry.FlowType, cbURL, entry.RedirectURI, entry.CodeVerifier, entry.State)
	if err != nil {
		renderPortalHTML(w, http.StatusBadRequest, "Trao đổi OAuth thất bại",
			fmt.Sprintf("<p><code>%s</code></p><p><a href=\"/link/9router?sid=%s\" style=\"color:#38bdf8\">Thử dán lại URL</a></p>", html.EscapeString(err.Error()), html.EscapeString(sid)))
		return
	}
	msg := fmt.Sprintf("Đã thêm tài khoản **`%s`** vào 9Router-Go thành công!", entry.Provider)
	lp.markRouterOAuthDone(sid, msg)
	lp.notifyRouterDone(entry.ChannelID, msg)
	renderPortalHTML(w, http.StatusOK, "Kết nối 9Router-Go thành công!",
		fmt.Sprintf("<p>Tài khoản <strong>%s</strong> đã được kích hoạt trên <strong>9Router-Go</strong>.</p><p>Bạn có thể đóng tab này và quay lại Discord kiểm tra bằng <code>/quota</code>.</p>", html.EscapeString(entry.Provider)))
}

func (lp *LinkPortal) handleGetRouterOAuthStatus(w http.ResponseWriter, r *http.Request) {
	sid := strings.TrimSpace(r.URL.Query().Get("sid"))
	entry, ok := lp.lookupRouterOAuth(sid)
	w.Header().Set("Content-Type", "application/json")
	if !ok {
		_ = json.NewEncoder(w).Encode(map[string]any{"found": false, "completed": false})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"found":     true,
		"completed": entry.Completed,
		"message":   entry.ResultMsg,
		"provider":  entry.Provider,
	})
}

func (s *Server) handleVaultRouterOAuthStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Provider  string `json:"provider"`
		ChannelID string `json:"channel_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	nr := mcpeco.NewNineRouterClient(os.Getenv("NINEROUTER_BASE_URL"), os.Getenv("NINEROUTER_ENV_FILE"))
	info, err := nr.StartOAuth(r.Context(), in.Provider)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var sid, portalURL string
	if s.linkPortal != nil {
		var sessErr error
		sid, portalURL, sessErr = s.linkPortal.CreateRouterOAuthSession(info, in.ChannelID)
		if sessErr != nil {
			s.logger.Warn("create 9router oauth session failed", "error", sessErr)
		} else {
			info.PortalURL = portalURL
		}
	}
	var msg string
	if info.FlowType == "device" {
		msg = fmt.Sprintf(
			"**[9Router-Go OAuth · %s]**\n1. Mở link đăng nhập: %s\n2. Nhập mã: `%s`\n3. Hoặc mở trang theo dõi Tailscale: %s\nHệ thống đang tự động chờ bạn đăng nhập xong và sẽ báo lại ngay!",
			info.Provider, info.AuthURL, info.UserCode, portalURL,
		)
	} else {
		msg = fmt.Sprintf(
			"**[9Router-Go OAuth · %s]**\n1. Mở trang hỗ trợ Tailscale (gồm nút đăng nhập + ô hoàn tất 1 chạm): %s\n2. Hoặc mở thẳng link đăng nhập: %s\nSau khi đăng nhập xong, dán URL `http://localhost:20128/callback?code=...` vào trang trên (hoặc gửi thẳng vào chat này để mình hoàn tất tự động!).",
			info.Provider, portalURL, info.AuthURL,
		)
	}
	writeJSONOK(w, map[string]any{
		"ok":         true,
		"session_id": sid,
		"oauth":      info,
		"message":    msg,
	})
}

func (s *Server) handleVaultRouterOAuthFinish(w http.ResponseWriter, r *http.Request) {
	var in struct {
		SessionID   string `json:"session_id"`
		Provider    string `json:"provider"`
		CallbackURL string `json:"callback_url"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	var entry *pendingRouterOAuth
	if s.linkPortal != nil {
		if in.SessionID != "" {
			entry, _ = s.linkPortal.lookupRouterOAuth(in.SessionID)
		}
		if entry == nil {
			entry, _ = s.linkPortal.lookupLatestRouterOAuthByProvider(in.Provider)
		}
	}
	provider := in.Provider
	flowType := ""
	redirectURI := "http://localhost:20128/callback"
	codeVerifier := ""
	state := ""
	if entry != nil {
		provider = entry.Provider
		flowType = entry.FlowType
		redirectURI = entry.RedirectURI
		codeVerifier = entry.CodeVerifier
		state = entry.State
	}
	if strings.TrimSpace(provider) == "" {
		writeJSONError(w, http.StatusBadRequest, "không tìm thấy phiên OAuth đang chờ; hãy chỉ rõ tên provider (vd: antigravity)")
		return
	}
	nr := mcpeco.NewNineRouterClient(os.Getenv("NINEROUTER_BASE_URL"), os.Getenv("NINEROUTER_ENV_FILE"))
	res, err := nr.CompleteOAuth(r.Context(), provider, flowType, in.CallbackURL, redirectURI, codeVerifier, state)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if entry != nil && s.linkPortal != nil {
		s.linkPortal.markRouterOAuthDone(entry.SessionID, "Đã hoàn tất kết nối "+provider)
	}
	writeJSONOK(w, map[string]any{
		"ok":       true,
		"provider": provider,
		"result":   res,
		"message":  fmt.Sprintf("Đã thêm nhà cung cấp **`%s`** vào 9Router-Go thành công! Dùng `/quota` để xem ngay.", provider),
	})
}

func (s *Server) handleVaultRouterAddAPIKey(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Provider string `json:"provider"`
		Name     string `json:"name"`
		APIKey   string `json:"api_key"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	nr := mcpeco.NewNineRouterClient(os.Getenv("NINEROUTER_BASE_URL"), os.Getenv("NINEROUTER_ENV_FILE"))
	res, err := nr.AddAPIKeyConnection(r.Context(), in.Provider, in.Name, in.APIKey)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	extra := ""
	if strings.EqualFold(strings.TrimSpace(in.Provider), "groq") && s.vault != nil {
		if vErr := s.vault.SetGroqAPIKey(in.APIKey); vErr == nil {
			if ekf := strings.TrimSpace(os.Getenv("GROQ_API_KEY_ENC_FILE")); ekf != "" && len(s.ipcKey) == 32 {
				if blob, encErr := seccrypto.EncryptBytes(s.ipcKey, []byte(strings.TrimSpace(in.APIKey)+"\n")); encErr == nil {
					_ = os.WriteFile(ekf, blob, 0o600)
				}
			} else if kf := strings.TrimSpace(os.Getenv("GROQ_API_KEY_FILE")); kf != "" {
				_ = os.WriteFile(kf, []byte(strings.TrimSpace(in.APIKey)+"\n"), 0o600)
			}
			extra = " Đồng thời đã mã hóa & đồng bộ Groq API Key cho tính năng nghe Voice (Whisper STT) ngay lập tức!"
		}
	}
	writeJSONOK(w, map[string]any{
		"ok":      true,
		"result":  res,
		"message": fmt.Sprintf("Đã thêm API Key nhà cung cấp **`%s`** vào 9Router-Go thành công.%s", strings.TrimSpace(in.Provider), extra),
	})
}

// --- Google Workspace (Gmail + Calendar) OAuth handlers ---

func buildGoogleWorkspaceConsentURL(clientID string) string {
	v := url.Values{}
	v.Set("client_id", strings.TrimSpace(clientID))
	v.Set("redirect_uri", "http://localhost")
	v.Set("response_type", "code")
	v.Set("scope", strings.Join([]string{
		"https://www.googleapis.com/auth/gmail.modify",
		"https://www.googleapis.com/auth/calendar",
		"https://www.googleapis.com/auth/userinfo.email",
	}, " "))
	v.Set("access_type", "offline")
	v.Set("prompt", "consent")
	return "https://accounts.google.com/o/oauth2/v2/auth?" + v.Encode()
}

func (s *Server) handleVaultGoogleOAuthStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
		AuthCode     string `json:"auth_code"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if strings.TrimSpace(in.ClientID) != "" && strings.TrimSpace(in.ClientSecret) != "" {
		if err := s.vault.SetGoogleWorkspaceClient(in.ClientID, in.ClientSecret); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	gwCfg, err := s.vault.GetGoogleWorkspaceOAuth()
	if err != nil || gwCfg.ClientID == "" || gwCfg.ClientSecret == "" {
		writeJSONError(w, http.StatusBadRequest, "chưa có Google OAuth Client ID & Client Secret; vui lòng nhập lần đầu (hoặc nối /yt-connect trước để dùng chung)")
		return
	}
	if strings.TrimSpace(in.AuthCode) != "" {
		email, exErr := s.exchangeGoogleWorkspaceCode(r.Context(), gwCfg.ClientID, gwCfg.ClientSecret, in.AuthCode)
		if exErr != nil {
			writeJSONError(w, http.StatusBadRequest, exErr.Error())
			return
		}
		writeJSONOK(w, map[string]any{
			"ok":      true,
			"stage":   "connected",
			"email":   email,
			"message": fmt.Sprintf("Đã kết nối Gmail & Google Calendar (%s) thành công!", email),
		})
		return
	}
	authURL := buildGoogleWorkspaceConsentURL(gwCfg.ClientID)
	writeJSONOK(w, map[string]any{
		"ok":       true,
		"stage":    "need_consent",
		"auth_url": authURL,
		"message":  fmt.Sprintf("Mở link bên dưới để cấp quyền Gmail & Google Calendar. Sau khi chuyển sang `http://localhost/?code=...`, copy toàn bộ URL đó rồi chạy lại `/google-connect` và dán vào ô Mã xác thực:\n%s", authURL),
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
	email, err := s.exchangeGoogleWorkspaceCode(r.Context(), gwCfg.ClientID, gwCfg.ClientSecret, in.AuthCode)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":      true,
		"email":   email,
		"message": fmt.Sprintf("Đã kết nối Gmail & Google Calendar (%s) thành công!", email),
	})
}

func (s *Server) exchangeGoogleWorkspaceCode(ctx context.Context, clientID, clientSecret, rawCodeOrURL string) (string, error) {
	code, err := mcpeco.ExtractOAuthCode(rawCodeOrURL)
	if err != nil {
		return "", err
	}
	form := url.Values{}
	form.Set("code", code)
	form.Set("client_id", clientID)
	form.Set("client_secret", clientSecret)
	form.Set("redirect_uri", "http://localhost")
	form.Set("grant_type", "authorization_code")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://oauth2.googleapis.com/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	hc := &http.Client{Timeout: 20 * time.Second}
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("google token exchange HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var tokResp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.Unmarshal(raw, &tokResp); err != nil {
		return "", err
	}
	if tokResp.RefreshToken == "" {
		return "", fmt.Errorf("google không trả về refresh_token (hãy thu hồi quyền cũ rồi cấp lại)")
	}
	email := "Google Account"
	if tokResp.AccessToken != "" {
		if uReq, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, "https://www.googleapis.com/oauth2/v2/userinfo", nil); reqErr == nil {
			uReq.Header.Set("Authorization", "Bearer "+tokResp.AccessToken)
			if uResp, err := hc.Do(uReq); err == nil {
				defer func() { _ = uResp.Body.Close() }()
				var ui struct {
					Email string `json:"email"`
				}
				if json.NewDecoder(uResp.Body).Decode(&ui) == nil && ui.Email != "" {
					email = ui.Email
				}
			}
		}
	}
	if err := s.vault.SetGoogleWorkspaceRefreshToken(tokResp.RefreshToken, email); err != nil {
		return "", err
	}
	return email, nil
}
