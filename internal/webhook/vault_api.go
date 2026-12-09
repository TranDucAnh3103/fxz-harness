package webhook

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpeco"
	"github.com/tranducanh3103/harness-agent/internal/seccrypto"
)

func (s *Server) registerVaultRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /internal/vault/pin/set", s.withInternalAuth(s.handleVaultPinSet))
	mux.HandleFunc("POST /internal/vault/pin/unlock", s.withInternalAuth(s.handleVaultPinUnlock))
	mux.HandleFunc("POST /internal/vault/pin/lock", s.withInternalAuth(s.handleVaultPinLock))
	mux.HandleFunc("POST /internal/vault/memo/connect", s.withInternalAuth(s.handleVaultMemoConnect))
	mux.HandleFunc("POST /internal/vault/wavelink/connect", s.withInternalAuth(s.handleVaultWaveLinkConnect))
	mux.HandleFunc("POST /internal/vault/youtube/oauth-start", s.withInternalAuth(s.handleVaultYouTubeOAuthStart))
	mux.HandleFunc("POST /internal/vault/youtube/oauth-finish", s.withInternalAuth(s.handleVaultYouTubeOAuthFinish))
	mux.HandleFunc("POST /internal/youtube/sync", s.withInternalAuth(s.handleInternalYouTubeSync))
	mux.HandleFunc("POST /internal/vault/router/oauth-start", s.withInternalAuth(s.handleVaultRouterOAuthStart))
	mux.HandleFunc("POST /internal/vault/router/oauth-finish", s.withInternalAuth(s.handleVaultRouterOAuthFinish))
	mux.HandleFunc("POST /internal/vault/router/add-apikey", s.withInternalAuth(s.handleVaultRouterAddAPIKey))
	mux.HandleFunc("POST /internal/vault/google/oauth-start", s.withInternalAuth(s.handleVaultGoogleOAuthStart))
	mux.HandleFunc("POST /internal/vault/google/oauth-finish", s.withInternalAuth(s.handleVaultGoogleOAuthFinish))
	mux.HandleFunc("POST /internal/security/verify-pin", s.withInternalAuth(s.handleSecurityVerifyPIN))
	mux.HandleFunc("POST /internal/security/otp-request", s.withInternalAuth(s.handleSecurityOTPRequest))
	mux.HandleFunc("POST /internal/security/reset-pin-otp", s.withInternalAuth(s.handleSecurityResetPINWithOTP))
	mux.HandleFunc("POST /internal/security/change-pin-otp", s.withInternalAuth(s.handleSecurityChangePINWithOTP))
	mux.HandleFunc("POST /internal/backup/list", s.withInternalAuth(s.handleBackupList))
	mux.HandleFunc("POST /internal/backup/set-key", s.withInternalAuth(s.handleBackupSetKey))
	mux.HandleFunc("POST /internal/backup/restore", s.withInternalAuth(s.handleBackupRestore))
}

type encryptedResponseRecorder struct {
	status int
	buf    bytes.Buffer
	header http.Header
}

func (r *encryptedResponseRecorder) Header() http.Header { return r.header }
func (r *encryptedResponseRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
}
func (r *encryptedResponseRecorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.buf.Write(p)
}

func (s *Server) withInternalAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		expected := strings.TrimSpace(s.internalToken)
		if expected == "" {
			writeJSONError(w, http.StatusServiceUnavailable, "vault internal token not configured")
			return
		}
		got := strings.TrimSpace(r.Header.Get("X-FXZ-Internal-Token"))
		if subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized internal caller")
			return
		}
		if s.vault == nil {
			writeJSONError(w, http.StatusServiceUnavailable, "vault not initialized")
			return
		}

		encHeader := strings.TrimSpace(r.Header.Get(seccrypto.HeaderEncrypted))
		isEnc := strings.EqualFold(encHeader, seccrypto.HeaderValueAESV1)
		requireEnc := strings.EqualFold(strings.TrimSpace(os.Getenv("FXZ_IPC_REQUIRE_ENC")), "true")
		if requireEnc && len(s.ipcKey) != 32 {
			writeJSONError(w, http.StatusServiceUnavailable, "IPC encryption required but key not initialized")
			return
		}
		if requireEnc && !isEnc {
			writeJSONError(w, http.StatusForbidden, "plaintext internal IPC rejected; AES-256-GCM encrypted envelope required")
			return
		}
		if isEnc {
			if len(s.ipcKey) != 32 {
				writeJSONError(w, http.StatusServiceUnavailable, "IPC encryption key not initialized")
				return
			}
			rawEnv, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128*1024))
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "failed to read encrypted IPC envelope")
				return
			}
			plain, err := seccrypto.Open(s.ipcKey, rawEnv, s.replayGuard)
			if err != nil {
				writeJSONError(w, http.StatusForbidden, err.Error())
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(plain))
			r.ContentLength = int64(len(plain))

			rec := &encryptedResponseRecorder{header: make(http.Header)}
			next(rec, r)
			status := rec.status
			if status == 0 {
				status = http.StatusOK
			}
			sealed, err := seccrypto.Seal(s.ipcKey, rec.buf.Bytes())
			if err != nil {
				writeJSONError(w, http.StatusInternalServerError, "failed to seal encrypted IPC response")
				return
			}
			w.Header().Set("Content-Type", seccrypto.ContentTypeEnc)
			w.Header().Set(seccrypto.HeaderEncrypted, seccrypto.HeaderValueAESV1)
			w.WriteHeader(status)
			_, _ = w.Write(sealed)
			return
		}

		next(w, r)
	}
}

func (s *Server) handleVaultPinSet(w http.ResponseWriter, r *http.Request) {
	var in struct {
		OldPIN   string `json:"old_pin"`
		NewPIN   string `json:"new_pin"`
		ResetKey string `json:"reset_key"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	expectedReset := os.Getenv("VAULT_RESET_KEY")
	if err := s.vault.SetRootPIN(in.OldPIN, in.NewPIN, in.ResetKey, expectedReset); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":      true,
		"message": "Đã đặt mã PIN Root 6 số thành công (mọi phiên cũ đã được reset để bảo mật). Hãy chạy /np-unlock để mở phiên 30 ngày.",
	})
}

func (s *Server) handleVaultPinUnlock(w http.ResponseWriter, r *http.Request) {
	var in struct {
		UserID string `json:"user_id"`
		PIN    string `json:"pin"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	exp, err := s.vault.UnlockRootPIN(in.UserID, in.PIN)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, err.Error())
		return
	}
	loc, _ := time.LoadLocation("Asia/Ho_Chi_Minh")
	if loc == nil {
		loc = time.FixedZone("ICT", 7*3600)
	}
	writeJSONOK(w, map[string]any{
		"ok":         true,
		"expires_at": exp.In(loc).Format("2006-01-02 15:04 ICT"),
		"message":    fmt.Sprintf("Đã mở khóa quyền Root NodePilot trong 30 ngày (hết hạn lúc %s).", exp.In(loc).Format("2006-01-02 15:04 ICT")),
	})
}

func (s *Server) handleVaultPinLock(w http.ResponseWriter, r *http.Request) {
	var in struct {
		UserID string `json:"user_id"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in)
	if err := s.vault.LockRootPIN(in.UserID); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":      true,
		"message": "Đã khóa lại quyền Root NodePilot ngay lập tức.",
	})
}

func (s *Server) handleVaultMemoConnect(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Alias    string `json:"alias"`
		Email    string `json:"email"`
		Password string `json:"password"`
		BaseURL  string `json:"base_url"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if in.BaseURL == "" {
		in.BaseURL = "http://127.0.0.1:8088"
	}
	if err := validateLocalServiceURL(in.BaseURL); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(in.Alias) == "" {
		in.Alias = strings.TrimSpace(in.Email)
	}

	if strings.TrimSpace(in.Password) == "" {
		user, err := mcpeco.LookupMemoStackUserByEmail(r.Context(), in.Email)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !user.Found {
			writeJSONError(w, http.StatusNotFound, fmt.Sprintf("Không tìm thấy email `%s` trong MemoStack (hãy đăng nhập web %s bằng Google trước).", in.Email, mcpeco.MemoStackFrontendURL))
			return
		}
		if strings.EqualFold(user.Status, "BLOCKED") {
			writeJSONError(w, http.StatusForbidden, "Tài khoản MemoStack này đang bị khóa (BLOCKED).")
			return
		}
		if s.linkPortal == nil {
			writeJSONError(w, http.StatusServiceUnavailable, "Link portal chưa sẵn sàng.")
			return
		}
		tok, err := s.linkPortal.CreateMemoLink(in.Alias, user.Email, user.ID, user.Username, in.BaseURL)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		pubBase := strings.TrimRight(strings.TrimSpace(os.Getenv("LINK_PORTAL_PUBLIC_URL")), "/")
		if pubBase == "" {
			pubBase = "http://100.123.94.61:8091"
		}
		linkURL := fmt.Sprintf("%s/link/memo?token=%s", pubBase, tok)
		writeJSONOK(w, map[string]any{
			"ok":       true,
			"stage":    "need_link_confirm",
			"link_url": linkURL,
			"message":  fmt.Sprintf("Đã tìm thấy tài khoản Google MemoStack **`%s`** (%s — không cần mật khẩu).\nBấm vào liên kết Tailscale riêng tư bên dưới trong vòng 10 phút để xác nhận nối với FXZ harness:\n%s", user.Username, user.Email, linkURL),
		})
		return
	}

	memo := mcpeco.NewMemoClient(s.vault)
	if _, err := memo.Authenticate(r.Context(), in.BaseURL, in.Email, in.Password); err != nil {
		writeJSONError(w, http.StatusUnauthorized, "Đăng nhập MemoStack thất bại: "+err.Error())
		return
	}
	if err := s.vault.UpsertMemoAccount(in.Alias, in.Email, in.Password, in.BaseURL, true); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":      true,
		"alias":   in.Alias,
		"email":   in.Email,
		"message": fmt.Sprintf("Đã xác thực và lưu mã hóa tài khoản MemoStack `%s` (%s) trên server.", in.Alias, in.Email),
	})
}

func (s *Server) handleVaultWaveLinkConnect(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
		BaseURL  string `json:"base_url"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if in.BaseURL == "" {
		in.BaseURL = "http://127.0.0.1:8080"
	}
	if err := validateLocalServiceURL(in.BaseURL); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	wl := mcpeco.NewWaveLinkClient(s.vault)
	if _, err := wl.Authenticate(r.Context(), in.BaseURL, in.Username, in.Password); err != nil {
		writeJSONError(w, http.StatusUnauthorized, "Đăng nhập WaveLink thất bại: "+err.Error())
		return
	}
	if err := s.vault.SetWaveLinkAccount(in.Username, in.Password, in.BaseURL); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":      true,
		"message": fmt.Sprintf("Đã xác thực và lưu mã hóa tài khoản WaveLink `%s` trên server.", in.Username),
	})
}

func (s *Server) handleVaultYouTubeOAuthStart(w http.ResponseWriter, r *http.Request) {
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
		if err := s.vault.SetYouTubeClient(in.ClientID, in.ClientSecret); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	ytCfg, err := s.vault.GetYouTubeOAuth()
	if err != nil || ytCfg.ClientID == "" {
		writeJSONError(w, http.StatusBadRequest, "Chưa có Google OAuth Client ID/Secret.")
		return
	}
	if strings.TrimSpace(in.AuthCode) != "" {
		yt := mcpeco.NewYouTubeClient(s.vault)
		label, err := yt.ExchangeAuthCode(r.Context(), in.AuthCode)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSONOK(w, map[string]any{
			"ok":      true,
			"stage":   "connected",
			"account": label,
			"message": fmt.Sprintf("Đã kết nối YouTube cá nhân (%s) thành công qua Google OAuth 2.0.", label),
		})
		return
	}
	authURL := mcpeco.BuildOAuthConsentURL(ytCfg.ClientID)
	writeJSONOK(w, map[string]any{
		"ok":       true,
		"stage":    "need_consent",
		"auth_url": authURL,
		"message":  fmt.Sprintf("Bước tiếp theo: Mở link bên dưới, đăng nhập Google & cấp quyền YouTube read-only. Trình duyệt sẽ chuyển về http://localhost/?code=... (có thể báo không mở được trang là bình thường), hãy copy toàn bộ URL thanh địa chỉ đó rồi gọi lại /yt-connect và dán vào ô Mã xác thực:\n%s", authURL),
	})
}

func (s *Server) handleVaultYouTubeOAuthFinish(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AuthCode string `json:"auth_code"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	yt := mcpeco.NewYouTubeClient(s.vault)
	label, err := yt.ExchangeAuthCode(r.Context(), in.AuthCode)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":      true,
		"account": label,
		"message": fmt.Sprintf("Đã kết nối YouTube cá nhân (%s) thành công.", label),
	})
}

func (s *Server) handleInternalYouTubeSync(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(180 * time.Second))
	yt := mcpeco.NewYouTubeClient(s.vault)
	wl := mcpeco.NewWaveLinkClient(s.vault)
	report, err := mcpeco.SyncYouTubePlaylistsDetailed(r.Context(), s.store, yt, wl, "", 15)
	if err != nil && len(report.Results) == 0 {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":                       err == nil,
		"count":                    len(report.Results),
		"imported_count":           report.ImportedCount,
		"duplicate_count":          report.DuplicateCount,
		"failed_count":             report.FailedCount,
		"pending_remaining":        report.PendingRemaining,
		"reconciled_with_wavelink": report.ReconciledWithWaveLink,
		"playlist_errors":          report.PlaylistErrors,
		"results":                  report.Results,
	})
}

func writeJSONOK(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": msg})
}

func validateLocalServiceURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("base_url không hợp lệ: %w", err)
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("base_url chỉ hỗ trợ http/https")
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("FXZ_ALLOW_REMOTE_SERVICE_URL")), "true") {
		return nil
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host != "127.0.0.1" && host != "::1" && host != "localhost" {
		return fmt.Errorf("base_url %q bị từ chối (chỉ cho phép loopback local service trừ khi bật FXZ_ALLOW_REMOTE_SERVICE_URL=true)", host)
	}
	return nil
}
