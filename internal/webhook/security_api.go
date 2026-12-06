package webhook

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/tranducanh3103/harness-agent/internal/mcpsec"
)

func (s *Server) handleSecurityVerifyPIN(w http.ResponseWriter, r *http.Request) {
	var in struct {
		UserID  string `json:"user_id"`
		PIN     string `json:"pin"`
		Purpose string `json:"purpose"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	uid := in.UserID
	if uid == "" {
		uid = "owner"
	}
	exp, err := s.vault.VerifyFreshSensitivePIN(uid, in.PIN, in.Purpose)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":         true,
		"expires_at": exp.Local().Format("15:04:05 ICT"),
		"message":    fmt.Sprintf("Đã xác thực mã PIN Root 6 số thành công (mở khóa thao tác tắt/xóa VPS trong 5 phút tới, hết hạn %s).", exp.Local().Format("15:04:05 ICT")),
	})
}

func (s *Server) handleSecurityOTPRequest(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Purpose string `json:"purpose"`
		Detail  string `json:"detail"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	res, err := mcpsec.SendSecurityOTPEmail(r.Context(), s.vault, in.Purpose, in.Detail)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSONOK(w, res)
}

func (s *Server) handleSecurityResetPINWithOTP(w http.ResponseWriter, r *http.Request) {
	var in struct {
		OTPCode string `json:"otp_code"`
		NewPIN  string `json:"new_pin"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := s.vault.ResetRootPINWithOTP(in.OTPCode, in.NewPIN); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":      true,
		"message": "Đã khôi phục và đặt mã PIN Root 6 số mới thành công qua Gmail OTP.",
	})
}

func (s *Server) handleSecurityChangePINWithOTP(w http.ResponseWriter, r *http.Request) {
	var in struct {
		OldPIN  string `json:"old_pin"`
		NewPIN  string `json:"new_pin"`
		OTPCode string `json:"otp_code"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := s.vault.ChangeRootPINWithOTP(in.OldPIN, in.NewPIN, in.OTPCode); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":      true,
		"message": "Đã đổi mã PIN Root 6 số thành công với xác thực 2 lớp Gmail OTP.",
	})
}
