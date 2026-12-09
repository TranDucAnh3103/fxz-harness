package mcpsec

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"mime"
	"net"
	"net/smtp"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpjarvis"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

const defaultOTPAppName = "Chronos Harness"

// SMTPConfig holds OxMail / SMTP sender credentials loaded from environment or harness.env.
type SMTPConfig struct {
	Host      string
	Port      int
	User      string
	Pass      string
	FromName  string
	FromEmail string
}

func loadSMTPConfig() SMTPConfig {
	envMap := map[string]string{}
	envPath := strings.TrimSpace(os.Getenv("FXZ_ENV_FILE"))
	if envPath == "" {
		envPath = "/opt/harness-agent/config/harness.env"
	}
	if strings.TrimSpace(os.Getenv("SMTP_HOST")) == "" {
		envMap = readEnvFileMap(envPath)
	}
	get := func(k string) string {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
		return strings.TrimSpace(envMap[k])
	}

	port := 587
	if rawPort := get("SMTP_PORT"); rawPort != "" {
		if p, err := strconv.Atoi(rawPort); err == nil && p > 0 && p <= 65535 {
			port = p
		}
	}
	user := get("SMTP_USER")
	fromEmail := get("SMTP_FROM_EMAIL")
	if fromEmail == "" {
		fromEmail = user
	}
	fromName := get("SMTP_FROM_NAME")
	if fromName == "" {
		fromName = defaultOTPAppName
	}
	return SMTPConfig{
		Host:      get("SMTP_HOST"),
		Port:      port,
		User:      user,
		Pass:      get("SMTP_PASS"),
		FromName:  fromName,
		FromEmail: fromEmail,
	}
}

func (c SMTPConfig) configured() bool {
	return c.Host != "" && c.User != "" && c.Pass != "" && c.FromEmail != ""
}

func readEnvFileMap(path string) map[string]string {
	out := make(map[string]string)
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		if k != "" {
			out[k] = v
		}
	}
	return out
}

// SendSecurityOTPEmail generates a 6-digit OTP inside encrypted vault.enc and emails it to the linked Gmail.
// Prefers OxMail SMTP ("Chronos Harness <develop@stephen.id.vn>") with a monochrome HTML template and falls back
// to Gmail API if SMTP is not configured.
// IMPORTANT: Never returns the plaintext OTP code to the caller/LLM!
func SendSecurityOTPEmail(ctx context.Context, v *vault.Vault, purpose, detail string) (map[string]any, error) {
	if v == nil {
		return nil, errors.New("vault chưa khởi tạo")
	}
	cfg := loadSMTPConfig()

	var targetEmail string
	var hasGoogleWorkspace bool
	if gwCfg, err := v.GetGoogleWorkspaceOAuth(); err == nil && gwCfg.RefreshToken != "" && gwCfg.ClientID != "" && gwCfg.ClientSecret != "" {
		hasGoogleWorkspace = true
		targetEmail = strings.TrimSpace(gwCfg.Email)
	}
	if targetEmail == "" {
		targetEmail = strings.TrimSpace(os.Getenv("OTP_FALLBACK_EMAIL"))
	}
	if targetEmail == "" || !strings.Contains(targetEmail, "@") {
		if !cfg.configured() {
			return nil, errors.New("chưa liên kết Gmail để nhận mã OTP — hãy chạy lệnh `/google-connect` trên Discord để liên kết Gmail cá nhân trước")
		}
		return nil, errors.New("không xác định được địa chỉ Gmail nhận OTP; vui lòng kết nối lại bằng `/google-connect`")
	}

	purpose = strings.ToLower(strings.TrimSpace(purpose))
	if purpose == "" {
		purpose = "reset_pin"
	}

	challengeID, code, exp, err := v.CreateOTPChallenge(purpose, detail, targetEmail)
	if err != nil {
		return nil, err
	}

	loc, _ := time.LoadLocation("Asia/Ho_Chi_Minh")
	if loc == nil {
		loc = time.FixedZone("ICT", 7*3600)
	}
	purposeLabel := map[string]string{
		"reset_pin":        "Khôi phục mã PIN Root 6 số (Quên PIN)",
		"change_pin":       "Đổi mã PIN Root 6 số",
		"change_password":  "Đổi mật khẩu tài khoản / dịch vụ",
		"sensitive_action": "Xác thực thao tác nhạy cảm trên VPS",
		"restore_backup":   "Khôi phục dữ liệu Backup từ Google Drive",
	}[purpose]
	if purposeLabel == "" {
		purposeLabel = purpose
	}

	appName := nonEmpty(cfg.FromName, defaultOTPAppName)
	expFormatted := exp.In(loc).Format("15:04:05 · 02/01/2006 ICT")
	detailClean := nonEmpty(detail, "(không có)")

	subject := fmt.Sprintf("[%s · Bảo mật] Mã OTP xác thực (%s) — Hiệu lực 5 phút", appName, purpose)
	plainBody := renderOTPEmailPlain(appName, purposeLabel, detailClean, code, expFormatted)
	htmlBody := renderOTPEmailHTML(appName, purposeLabel, detailClean, code, expFormatted)

	delivery := "gmail_api"
	sender := targetEmail
	if cfg.configured() {
		if err := sendSMTPMail(ctx, cfg, targetEmail, subject, plainBody, htmlBody); err != nil {
			if !hasGoogleWorkspace {
				return nil, fmt.Errorf("không thể gửi email OTP qua OxMail SMTP: %w", err)
			}
			// Fallback to Gmail API if OxMail SMTP fails temporarily
			gw := mcpjarvis.NewGoogleWorkspaceClient(v)
			if _, gErr := gw.GmailSend(ctx, targetEmail, subject, plainBody, false); gErr != nil {
				return nil, fmt.Errorf("không thể gửi email OTP (SMTP: %v; Gmail API: %v)", err, gErr)
			}
			delivery = "gmail_api_fallback"
		} else {
			delivery = "smtp_oxmail"
			sender = fmt.Sprintf("%s <%s>", appName, cfg.FromEmail)
		}
	} else {
		if !hasGoogleWorkspace {
			return nil, errors.New("chưa cấu hình OxMail SMTP và chưa liên kết Gmail `/google-connect`")
		}
		gw := mcpjarvis.NewGoogleWorkspaceClient(v)
		if _, err := gw.GmailSend(ctx, targetEmail, subject, plainBody, false); err != nil {
			return nil, fmt.Errorf("không thể gửi email OTP qua Gmail API: %w", err)
		}
	}

	return map[string]any{
		"ok":             true,
		"challenge_id":   challengeID,
		"purpose":        purpose,
		"delivery":       delivery,
		"sender":         sender,
		"sent_to_masked": maskEmailAddr(targetEmail),
		"expires_at":     exp.In(loc).Format("15:04:05 ICT"),
		"expires_in_sec": 300,
		"message":        fmt.Sprintf("Đã gửi mã OTP 6 số (hiệu lực 5 phút) từ %s về Gmail %s. Nhập sai quá 3 lần sẽ khóa 15 phút.", sender, maskEmailAddr(targetEmail)),
	}, nil
}

func renderOTPEmailPlain(appName, purposeLabel, detail, code, expiresFormatted string) string {
	return fmt.Sprintf(
		"%s — Xác thực bảo mật\n"+
			"----------------------------------------\n"+
			"Mục đích : %s\n"+
			"Chi tiết : %s\n\n"+
			"Mã xác thực OTP của bạn là:\n"+
			"%s\n\n"+
			"Hiệu lực : 5 phút (Hết hạn lúc %s)\n"+
			"Bảo mật  : Nhập sai quá 3 lần sẽ khóa chức năng OTP 15 phút.\n\n"+
			"Bạn có thể sao chép mã trên vào popup Discord hoặc đọc to cho JARVIS trong phòng thoại jarvis-voice.\n"+
			"Nếu không phải bạn yêu cầu, hãy bỏ qua email này và khóa phiên bằng /np-lock.\n",
		appName,
		purposeLabel,
		detail,
		code,
		expiresFormatted,
	)
}

// renderOTPEmailHTML produces a high-contrast monochrome black-and-white HTML template
// with CSS reveal animation and a contiguous 6-digit user-select:all block for 1-tap copy.
func renderOTPEmailHTML(appName, purposeLabel, detail, code, expiresFormatted string) string {
	eApp := html.EscapeString(appName)
	eAppUpper := html.EscapeString(strings.ToUpper(appName))
	ePurpose := html.EscapeString(purposeLabel)
	eDetail := html.EscapeString(detail)
	eCode := html.EscapeString(strings.TrimSpace(code))
	eExp := html.EscapeString(expiresFormatted)

	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="vi">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1.0" />
<meta name="color-scheme" content="light" />
<title>%s · Mã xác thực OTP</title>
<style>
@keyframes otpCardIn {
  0%% { opacity: 0; transform: translateY(10px) scale(0.985); }
  100%% { opacity: 1; transform: translateY(0) scale(1); }
}
@keyframes otpCodeReveal {
  0%% { opacity: 0; letter-spacing: 22px; transform: translateY(4px); }
  100%% { opacity: 1; letter-spacing: 10px; transform: translateY(0); }
}
.otp-card {
  animation: otpCardIn 0.55s cubic-bezier(0.16, 1, 0.3, 1) both;
}
.otp-digits {
  animation: otpCodeReveal 0.7s cubic-bezier(0.16, 1, 0.3, 1) 0.12s both;
  user-select: all !important;
  -webkit-user-select: all !important;
  -moz-user-select: all !important;
  cursor: pointer;
}
@media (prefers-reduced-motion: reduce) {
  .otp-card, .otp-digits { animation: none !important; }
}
</style>
</head>
<body style="margin:0;padding:0;background-color:#f4f4f5;color:#111111;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,'Helvetica Neue',Arial,sans-serif;-webkit-font-smoothing:antialiased;">
  <table role="presentation" width="100%%" cellpadding="0" cellspacing="0" border="0" style="background-color:#f4f4f5;padding:32px 16px;">
    <tr>
      <td align="center">
        <table role="presentation" class="otp-card" width="100%%" cellpadding="0" cellspacing="0" border="0" style="max-width:540px;background-color:#ffffff;border:1px solid #111111;border-radius:12px;overflow:hidden;box-shadow:0 10px 30px rgba(0,0,0,0.08);">
          <!-- Pure Black Header -->
          <tr>
            <td style="background-color:#000000;padding:22px 28px;border-bottom:1px solid #1f1f23;">
              <table role="presentation" width="100%%" cellpadding="0" cellspacing="0" border="0">
                <tr>
                  <td align="left" style="font-size:15px;font-weight:700;letter-spacing:2.4px;color:#ffffff;text-transform:uppercase;">
                    %s
                  </td>
                  <td align="right" style="font-size:11px;font-weight:600;letter-spacing:1.4px;color:#a1a1aa;text-transform:uppercase;">
                    SECURITY OTP
                  </td>
                </tr>
              </table>
            </td>
          </tr>

          <!-- Main Body -->
          <tr>
            <td style="padding:30px 28px 24px 28px;background-color:#ffffff;">
              <p style="margin:0 0 8px 0;font-size:12px;font-weight:700;letter-spacing:1.2px;color:#52525b;text-transform:uppercase;">
                Xác thực hai lớp
              </p>
              <h1 style="margin:0 0 14px 0;font-size:21px;line-height:1.35;font-weight:700;color:#000000;">
                Mã OTP của bạn đã sẵn sàng
              </h1>
              <p style="margin:0 0 22px 0;font-size:14px;line-height:1.6;color:#27272a;">
                Hệ thống <strong>%s</strong> vừa nhận được yêu cầu xác thực bảo mật. Sử dụng mã gồm 6 chữ số bên dưới để tiếp tục:
              </p>

              <!-- Monochrome Black Quick-Copy OTP Box -->
              <table role="presentation" width="100%%" cellpadding="0" cellspacing="0" border="0" style="margin:0 0 22px 0;">
                <tr>
                  <td align="center" style="background-color:#000000;border-radius:10px;padding:24px 16px;border:1px solid #000000;">
                    <div style="font-size:11px;font-weight:600;letter-spacing:1.6px;color:#a1a1aa;text-transform:uppercase;margin:0 0 10px 0;">
                      ONE-TIME PASSCODE
                    </div>
                    <div class="otp-digits" style="display:inline-block;font-family:'SFMono-Regular',Consolas,'Liberation Mono',Menlo,monospace;font-size:38px;font-weight:800;line-height:1.15;letter-spacing:10px;padding-left:10px;color:#ffffff;font-variant-numeric:tabular-nums;user-select:all;-webkit-user-select:all;-moz-user-select:all;">%s</div>
                    <div style="margin:12px 0 0 0;font-size:12px;color:#d4d4d8;">
                      Chạm hoặc nhấp đúp vào mã để chọn nhanh &amp; sao chép (Ctrl+C)
                    </div>
                  </td>
                </tr>
              </table>

              <!-- Metadata Table -->
              <table role="presentation" width="100%%" cellpadding="0" cellspacing="0" border="0" style="border:1px solid #e4e4e7;border-radius:8px;background-color:#fafafa;">
                <tr>
                  <td style="padding:12px 16px;border-bottom:1px solid #e4e4e7;font-size:13px;color:#52525b;width:32%%;">Mục đích</td>
                  <td style="padding:12px 16px;border-bottom:1px solid #e4e4e7;font-size:13px;font-weight:600;color:#111111;">%s</td>
                </tr>
                <tr>
                  <td style="padding:12px 16px;border-bottom:1px solid #e4e4e7;font-size:13px;color:#52525b;">Chi tiết</td>
                  <td style="padding:12px 16px;border-bottom:1px solid #e4e4e7;font-size:13px;color:#111111;">%s</td>
                </tr>
                <tr>
                  <td style="padding:12px 16px;border-bottom:1px solid #e4e4e7;font-size:13px;color:#52525b;">Hiệu lực</td>
                  <td style="padding:12px 16px;border-bottom:1px solid #e4e4e7;font-size:13px;font-weight:600;color:#000000;">5 phút (hết hạn %s)</td>
                </tr>
                <tr>
                  <td style="padding:12px 16px;font-size:13px;color:#52525b;">Chính sách khóa</td>
                  <td style="padding:12px 16px;font-size:13px;font-weight:600;color:#000000;">Nhập sai 3 lần sẽ khóa OTP trong 15 phút</td>
                </tr>
              </table>
            </td>
          </tr>

          <!-- Footer -->
          <tr>
            <td style="padding:16px 28px 22px 28px;background-color:#f4f4f5;border-top:1px solid #e4e4e7;font-size:12px;line-height:1.55;color:#52525b;">
              Bạn có thể đọc to 6 số này cho <strong>JARVIS</strong> trong <code>jarvis-voice</code> hoặc dán vào popup Discord.<br />
              Nếu không phải bạn thực hiện yêu cầu này, vui lòng bỏ qua email và chạy <code>/np-lock</code> ngay.
            </td>
          </tr>
        </table>
      </td>
    </tr>
  </table>
</body>
</html>`, eApp, eAppUpper, eApp, eCode, ePurpose, eDetail, eExp)
}

func buildMultipartMIMEMessage(fromName, fromEmail, toEmail, subject, plainBody, htmlBody string) []byte {
	bRand := make([]byte, 12)
	_, _ = rand.Read(bRand)
	boundary := "fxz_otp_" + hex.EncodeToString(bRand)

	encodedFromName := mime.QEncoding.Encode("UTF-8", fromName)
	encodedSubject := mime.QEncoding.Encode("UTF-8", subject)

	var buf bytes.Buffer
	buf.WriteString(fmt.Sprintf("From: %s <%s>\r\n", encodedFromName, fromEmail))
	buf.WriteString(fmt.Sprintf("To: <%s>\r\n", toEmail))
	buf.WriteString(fmt.Sprintf("Subject: %s\r\n", encodedSubject))
	buf.WriteString(fmt.Sprintf("Date: %s\r\n", time.Now().Format(time.RFC1123Z)))
	buf.WriteString("MIME-Version: 1.0\r\n")
	buf.WriteString(fmt.Sprintf("Content-Type: multipart/alternative; boundary=\"%s\"\r\n", boundary))
	buf.WriteString("\r\n")

	buf.WriteString(fmt.Sprintf("--%s\r\n", boundary))
	buf.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	buf.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
	writeWrappedBase64(&buf, []byte(plainBody))

	buf.WriteString(fmt.Sprintf("--%s\r\n", boundary))
	buf.WriteString("Content-Type: text/html; charset=UTF-8\r\n")
	buf.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
	writeWrappedBase64(&buf, []byte(htmlBody))

	buf.WriteString(fmt.Sprintf("--%s--\r\n", boundary))
	return buf.Bytes()
}

func writeWrappedBase64(buf *bytes.Buffer, raw []byte) {
	enc := base64.StdEncoding.EncodeToString(raw)
	for i := 0; i < len(enc); i += 76 {
		end := i + 76
		if end > len(enc) {
			end = len(enc)
		}
		buf.WriteString(enc[i:end])
		buf.WriteString("\r\n")
	}
}

func sendSMTPMail(ctx context.Context, cfg SMTPConfig, toEmail, subject, plainBody, htmlBody string) error {
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	msg := buildMultipartMIMEMessage(cfg.FromName, cfg.FromEmail, toEmail, subject, plainBody, htmlBody)

	dialCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	tlsCfg := &tls.Config{
		ServerName: cfg.Host,
		MinVersion: tls.VersionTLS12,
	}

	var conn net.Conn
	var err error
	if cfg.Port == 465 {
		dialer := &tls.Dialer{NetDialer: &net.Dialer{Timeout: 10 * time.Second}, Config: tlsCfg}
		conn, err = dialer.DialContext(dialCtx, "tcp", addr)
	} else {
		dialer := &net.Dialer{Timeout: 10 * time.Second}
		conn, err = dialer.DialContext(dialCtx, "tcp", addr)
	}
	if err != nil {
		return err
	}
	if dl, ok := dialCtx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}

	client, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer func() { _ = client.Close() }()

	if cfg.Port != 465 {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(tlsCfg); err != nil {
				return err
			}
		}
	}

	auth := smtp.PlainAuth("", cfg.User, cfg.Pass, cfg.Host)
	if err := client.Auth(auth); err != nil {
		return err
	}
	if err := client.Mail(cfg.FromEmail); err != nil {
		return err
	}
	if err := client.Rcpt(toEmail); err != nil {
		return err
	}
	wc, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := wc.Write(msg); err != nil {
		_ = wc.Close()
		return err
	}
	if err := wc.Close(); err != nil {
		return err
	}
	return client.Quit()
}

func maskEmailAddr(email string) string {
	parts := strings.Split(strings.TrimSpace(email), "@")
	if len(parts) != 2 || len(parts[0]) < 2 {
		return "***"
	}
	return parts[0][:2] + "***@" + parts[1]
}

func nonEmpty(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return strings.TrimSpace(s)
}
