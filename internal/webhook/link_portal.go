package webhook

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"html"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpeco"
)

type pendingMemoLink struct {
	Alias     string
	Email     string
	UserID    string
	Username  string
	BaseURL   string
	ExpiresAt time.Time
}

type pendingRouterOAuth struct {
	SessionID    string
	Provider     string
	FlowType     string
	AuthURL      string
	RedirectURI  string
	State        string
	CodeVerifier string
	DeviceCode   string
	UserCode     string
	ChannelID    string
	Completed    bool
	ResultMsg    string
	ExpiresAt    time.Time
}

// LinkPortal serves one-time web confirmation links for passwordless Google-account MemoStack linking,
// interactive 9Router-Go OAuth provider onboarding, and Google OAuth 2.0 Web Portal.
type LinkPortal struct {
	mu              sync.Mutex
	pending         map[string]pendingMemoLink
	routerOAuths    map[string]*pendingRouterOAuth
	googleOAuths    map[string]*pendingGoogleOAuth
	cloudreveOAuths map[string]*pendingCloudreveOAuth
	server          *Server
	stopCh          chan struct{}
	stopOnce        sync.Once
}

// NewLinkPortal constructs a LinkPortal attached to Server.
func NewLinkPortal(s *Server) *LinkPortal {
	return &LinkPortal{
		pending:         make(map[string]pendingMemoLink),
		routerOAuths:    make(map[string]*pendingRouterOAuth),
		googleOAuths:    make(map[string]*pendingGoogleOAuth),
		cloudreveOAuths: make(map[string]*pendingCloudreveOAuth),
		server:          s,
		stopCh:          make(chan struct{}),
	}
}

// Stop signals background portal pollers to exit cleanly.
func (lp *LinkPortal) Stop() {
	if lp == nil {
		return
	}
	lp.stopOnce.Do(func() {
		close(lp.stopCh)
	})
}

// CreateMemoLink registers a 10-minute single-use linking token and returns it.
func (lp *LinkPortal) CreateMemoLink(alias, email, userID, username, baseURL string) (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	tok := hex.EncodeToString(b)

	lp.mu.Lock()
	defer lp.mu.Unlock()
	now := time.Now()
	for k, v := range lp.pending {
		if now.After(v.ExpiresAt) {
			delete(lp.pending, k)
		}
	}
	lp.pending[tok] = pendingMemoLink{
		Alias:     alias,
		Email:     email,
		UserID:    userID,
		Username:  username,
		BaseURL:   baseURL,
		ExpiresAt: now.Add(10 * time.Minute),
	}
	return tok, nil
}

// Handler returns the stdlib http.ServeMux for the Tailscale link portal.
func (lp *LinkPortal) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /link/memo", lp.handleGetMemoLink)
	mux.HandleFunc("POST /link/memo", lp.handlePostMemoLink)
	mux.HandleFunc("GET /link/9router", lp.handleGetRouterOAuth)
	mux.HandleFunc("POST /link/9router", lp.handlePostRouterOAuth)
	mux.HandleFunc("GET /link/9router/status", lp.handleGetRouterOAuthStatus)
	lp.registerGoogleOAuthRoutes(mux)
	lp.registerCloudreveRoutes(mux)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	return mux
}

func (lp *LinkPortal) lookup(tok string) (pendingMemoLink, bool) {
	lp.mu.Lock()
	defer lp.mu.Unlock()
	entry, ok := lp.pending[tok]
	if !ok {
		return pendingMemoLink{}, false
	}
	if time.Now().After(entry.ExpiresAt) {
		delete(lp.pending, tok)
		return pendingMemoLink{}, false
	}
	return entry, true
}

func (lp *LinkPortal) consume(tok string) (pendingMemoLink, bool) {
	lp.mu.Lock()
	defer lp.mu.Unlock()
	entry, ok := lp.pending[tok]
	if !ok {
		return pendingMemoLink{}, false
	}
	delete(lp.pending, tok)
	if time.Now().After(entry.ExpiresAt) {
		return pendingMemoLink{}, false
	}
	return entry, true
}

func (lp *LinkPortal) handleGetMemoLink(w http.ResponseWriter, r *http.Request) {
	tok := strings.TrimSpace(r.URL.Query().Get("token"))
	entry, ok := lp.lookup(tok)
	if !ok {
		renderPortalHTML(w, http.StatusBadRequest, "Liên kết không hợp lệ hoặc đã hết hạn",
			"<p>Liên kết xác nhận này đã được sử dụng hoặc hết hạn 10 phút. Vui lòng chạy lại <code>/memo-connect</code> trên Discord để tạo liên kết mới.</p>")
		return
	}
	body := fmt.Sprintf(`
<p>Xác nhận liên kết tài khoản Google trên <strong>MemoStack</strong> với <strong>FXZ harness</strong> (không cần nhập mật khẩu):</p>
<div class="box">
  <div><span>Tên gợi nhớ:</span> <strong>%s</strong></div>
  <div><span>Email:</span> <strong>%s</strong></div>
  <div><span>Tên người dùng:</span> <strong>%s</strong></div>
  <div><span>Hết hạn lúc:</span> <strong>%s</strong></div>
</div>
<form method="POST" action="/link/memo">
  <input type="hidden" name="token" value="%s" />
  <button type="submit">Xác nhận Liên kết MemoStack với FXZ harness</button>
</form>`,
		html.EscapeString(entry.Alias),
		html.EscapeString(entry.Email),
		html.EscapeString(entry.Username),
		html.EscapeString(entry.ExpiresAt.Local().Format("15:04:05 02/01 ICT")),
		html.EscapeString(tok),
	)
	renderPortalHTML(w, http.StatusOK, "Liên kết MemoStack với FXZ harness", body)
}

func (lp *LinkPortal) handlePostMemoLink(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderPortalHTML(w, http.StatusBadRequest, "Lỗi biểu mẫu", "<p>Yêu cầu không hợp lệ.</p>")
		return
	}
	tok := strings.TrimSpace(r.FormValue("token"))
	entry, ok := lp.consume(tok)
	if !ok {
		renderPortalHTML(w, http.StatusBadRequest, "Liên kết hết hạn", "<p>Token không hợp lệ hoặc đã dùng trước đó. Vui lòng chạy lại <code>/memo-connect</code> trên Discord.</p>")
		return
	}

	envFile := strings.TrimSpace(os.Getenv("MEMOSTACK_ENV_FILE"))
	if envFile == "" {
		envFile = "/home/stephen/memostack/.env"
	}
	jwtSecret, err := mcpeco.ReadEnvFileValue(envFile, "JWT_SECRET")
	if err != nil {
		renderPortalHTML(w, http.StatusInternalServerError, "Lỗi cấu hình server", html.EscapeString(err.Error()))
		return
	}
	jwtTok, err := mcpeco.SignMemoStackJWT(entry.UserID, jwtSecret, 15*time.Minute)
	if err != nil {
		renderPortalHTML(w, http.StatusInternalServerError, "Lỗi tạo token", html.EscapeString(err.Error()))
		return
	}
	if _, err := mcpeco.VerifyTokenMe(r.Context(), entry.BaseURL, jwtTok); err != nil {
		renderPortalHTML(w, http.StatusUnauthorized, "Xác thực MemoStack thất bại", html.EscapeString(err.Error()))
		return
	}
	if err := lp.server.vault.UpsertMemoAccountLocalJWT(entry.Alias, entry.Email, entry.UserID, entry.BaseURL, true); err != nil {
		renderPortalHTML(w, http.StatusInternalServerError, "Lỗi lưu Vault", html.EscapeString(err.Error()))
		return
	}

	memoCh := strings.TrimSpace(os.Getenv("DISCORD_MEMOSTACK_CHANNEL_ID"))
	if memoCh != "" && lp.server.notifier != nil {
		_ = lp.server.notifier.SendToChannel(r.Context(), memoCh, fmt.Sprintf(
			"✅ **Liên kết MemoStack thành công**\n> Tài khoản: **%s** (`%s`)\n> Chế độ: Local JWT (lưu mã hóa trên server) · Thử ngay `/memo-list` hoặc `/memo-search`",
			entry.Alias, entry.Email,
		))
	}

	renderPortalHTML(w, http.StatusOK, "Liên kết Thành công!", fmt.Sprintf(
		"<p>Tài khoản <strong>%s</strong> (<code>%s</code>) đã được liên kết an toàn với <strong>FXZ harness</strong>.</p><p>Bạn có thể đóng tab này và quay lại Discord kênh <code>#memostack</code> dùng ngay lệnh <code>/memo-list</code> hoặc <code>/memo-search</code>.</p>",
		html.EscapeString(entry.Alias), html.EscapeString(entry.Email),
	))
}

func renderPortalHTML(w http.ResponseWriter, status int, title, bodyHTML string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="vi">
<head>
<meta charset="utf-8"/>
<meta name="viewport" content="width=device-width,initial-scale=1"/>
<title>%s</title>
<style>
body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#0f172a;color:#e2e8f0;font-family:system-ui,-apple-system,sans-serif;padding:24px}
.card{max-width:480px;width:100%%;background:#1e293b;border:1px solid #334155;border-radius:14px;padding:28px;box-shadow:0 20px 50px rgba(0,0,0,.4)}
h1{margin:0 0 14px;font-size:20px;color:#38bdf8}
.box{background:#0f172a;border:1px solid #334155;border-radius:10px;padding:14px;margin:16px 0;font-size:14px;line-height:1.7}
.box span{color:#94a3b8}
button{width:100%%;padding:12px 16px;border:0;border-radius:10px;background:#2563eb;color:#fff;font-size:15px;font-weight:600;cursor:pointer}
button:hover{background:#1d4ed8}
code{background:#0f172a;padding:2px 6px;border-radius:5px;color:#93c5fd}
</style>
</head>
<body><div class="card"><h1>%s</h1>%s</div></body></html>`,
		html.EscapeString(title), html.EscapeString(title), bodyHTML)
}
