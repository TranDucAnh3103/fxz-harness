package mcpsec

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpjarvis"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

// SendSecurityOTPEmail generates a 6-digit OTP inside encrypted vault.enc and emails it to the linked Gmail.
// IMPORTANT: Never returns the plaintext OTP code to the caller/LLM!
func SendSecurityOTPEmail(ctx context.Context, v *vault.Vault, purpose, detail string) (map[string]any, error) {
	if v == nil {
		return nil, errors.New("vault chưa khởi tạo")
	}
	gwCfg, err := v.GetGoogleWorkspaceOAuth()
	if err != nil || gwCfg.RefreshToken == "" || gwCfg.ClientID == "" || gwCfg.ClientSecret == "" {
		return nil, errors.New("chưa liên kết Gmail để nhận mã OTP — hãy chạy lệnh `/google-connect` trên Discord để liên kết Gmail cá nhân trước")
	}
	targetEmail := strings.TrimSpace(gwCfg.Email)
	if targetEmail == "" || !strings.Contains(targetEmail, "@") {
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
	}[purpose]
	if purposeLabel == "" {
		purposeLabel = purpose
	}

	subject := fmt.Sprintf("[FXZ harness · Bảo mật] Mã OTP xác thực (%s) — Hiệu lực 5 phút", purpose)
	body := fmt.Sprintf(
		"Xin chào Stephen,\n\n"+
			"Hệ thống bảo mật FXZ harness vừa nhận yêu cầu xác thực OTP:\n"+
			"- Mục đích: %s\n"+
			"- Chi tiết: %s\n"+
			"- Mã OTP của bạn: %s\n"+
			"- Hết hạn lúc: %s\n\n"+
			"Bạn có thể đọc to 6 số OTP này cho JARVIS trong phòng thoại jarvis-voice hoặc nhập vào popup bảo mật trên Discord.\n"+
			"Nếu không phải bạn yêu cầu, hãy bỏ qua email này và khóa phiên bằng /np-lock.\n",
		purposeLabel,
		nonEmpty(detail, "(không có)"),
		code,
		exp.In(loc).Format("15:04:05 02/01/2006 ICT"),
	)

	gw := mcpjarvis.NewGoogleWorkspaceClient(v)
	if _, err := gw.GmailSend(ctx, targetEmail, subject, body, false); err != nil {
		return nil, fmt.Errorf("không thể gửi email OTP qua Gmail API: %w", err)
	}

	return map[string]any{
		"ok":             true,
		"challenge_id":   challengeID,
		"purpose":        purpose,
		"sent_to_masked": maskEmailAddr(targetEmail),
		"expires_at":     exp.In(loc).Format("15:04:05 ICT"),
		"expires_in_sec": 300,
		"message":        fmt.Sprintf("Đã gửi mã OTP 6 số (hiệu lực 5 phút) về Gmail %s. Bạn hãy kiểm tra hộp thư rồi đọc mã OTP hoặc nhập qua popup.", maskEmailAddr(targetEmail)),
	}, nil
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
