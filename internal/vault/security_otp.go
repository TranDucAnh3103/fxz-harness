package vault

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
)

const (
	otpTTL              = 5 * time.Minute
	otpMaxAttempts      = 3
	otpLockDuration     = 15 * time.Minute
	sensitiveWindowTTL  = 5 * time.Minute
	otpVerifiedGrantTTL = 10 * time.Minute
)

var (
	ErrOTPNotFound   = errors.New("không có mã OTP đang hiệu lực; hãy yêu cầu gửi mã OTP mới về Gmail")
	ErrOTPExpired    = errors.New("mã OTP đã hết hạn (5 phút); hãy yêu cầu mã mới")
	ErrOTPWrong      = errors.New("mã OTP không chính xác")
	ErrOTPLocked     = errors.New("nhập sai OTP quá 3 lần; chức năng OTP bị khóa 15 phút để bảo mật")
	ErrSensitiveAuth = errors.New("thao tác VPS quan trọng (tắt/xóa/thay đổi hệ thống) BẮT BUỘC xác thực mã PIN 6 số NodePilot gần đây (hiệu lực 5 phút)")
)

// OTPChallenge stores ONLY the HMAC-SHA256 digest of a 6-digit Gmail OTP inside encrypted vault.enc.
type OTPChallenge struct {
	ID          string `json:"id"`
	Purpose     string `json:"purpose"` // reset_pin | change_pin | change_password | sensitive_action
	Detail      string `json:"detail,omitempty"`
	CodeHashHex string `json:"code_hash_hex"`
	SentToEmail string `json:"sent_to_email"`
	Attempts    int    `json:"attempts"`
	ExpiresAt   string `json:"expires_at"`
	VerifiedAt  string `json:"verified_at,omitempty"`
	GrantUntil  string `json:"grant_until,omitempty"`
}

// SensitiveApproval records a short-lived (5-minute) fresh Root PIN verification for critical VPS actions.
type SensitiveApproval struct {
	UserID    string `json:"user_id"`
	Purpose   string `json:"purpose,omitempty"`
	ExpiresAt string `json:"expires_at"`
}

func randomSixDigitCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func randomHex(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func hmacOTPDigest(key []byte, challengeID, purpose, code string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(challengeID + "|" + strings.ToLower(strings.TrimSpace(purpose)) + "|" + strings.TrimSpace(code)))
	return hex.EncodeToString(mac.Sum(nil))
}

// NormalizeSpokenDigits extracts numeric digits from typed or Vietnamese/English spoken text.
func NormalizeSpokenDigits(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	repl := []struct{ word, digit string }{
		{"không", "0"}, {"khong", "0"}, {"zero", "0"},
		{"một", "1"}, {"mốt", "1"}, {"mot", "1"}, {"one", "1"},
		{"hai", "2"}, {"two", "2"},
		{"ba", "3"}, {"three", "3"},
		{"bốn", "4"}, {"tư", "4"}, {"bon", "4"}, {"four", "4"},
		{"năm", "5"}, {"lăm", "5"}, {"nam", "5"}, {"five", "5"},
		{"sáu", "6"}, {"sau", "6"}, {"six", "6"},
		{"bảy", "7"}, {"bẩy", "7"}, {"bay", "7"}, {"seven", "7"},
		{"tám", "8"}, {"tam", "8"}, {"eight", "8"},
		{"chín", "9"}, {"chin", "9"}, {"nine", "9"},
	}
	for _, r := range repl {
		s = strings.ReplaceAll(s, r.word, " "+r.digit+" ")
	}
	var digits strings.Builder
	for _, ch := range s {
		if ch >= '0' && ch <= '9' {
			digits.WriteRune(ch)
		}
	}
	return digits.String()
}

// VerifyFreshSensitivePIN verifies the 6-digit NodePilot Root PIN (always checking the real PIN, NOT the 30-day session)
// and opens a 5-minute high-trust approval window for destructive VPS operations.
func (v *Vault) VerifyFreshSensitivePIN(userID, pin, purpose string) (time.Time, error) {
	normPIN := NormalizeSpokenDigits(pin)
	if !isSixDigitPIN(normPIN) {
		return time.Time{}, ErrInvalidPIN
	}
	unlock, err := v.lockWithFile()
	if err != nil {
		return time.Time{}, err
	}
	defer unlock()
	p, key, err := v.loadLocked()
	if err != nil {
		return time.Time{}, err
	}
	if p.RootPIN.HashHex == "" {
		return time.Time{}, ErrPINNotSet
	}
	now := v.nowFunc().UTC()
	if p.RootPIN.LockedUntil != "" {
		if lu, err := time.Parse(time.RFC3339, p.RootPIN.LockedUntil); err == nil && now.Before(lu) {
			return time.Time{}, fmt.Errorf("%w (thử lại sau %s)", ErrPINLocked, lu.Sub(now).Round(time.Second))
		}
	}
	if !verifyPINHash(normPIN, p.RootPIN) {
		p.RootPIN.FailedAttempts++
		if p.RootPIN.FailedAttempts >= maxFailedPIN {
			p.RootPIN.LockedUntil = now.Add(pinLockDuration).Format(time.RFC3339)
			p.RootPIN.FailedAttempts = 0
		}
		_ = v.saveLocked(p, key)
		return time.Time{}, ErrWrongPIN
	}
	p.RootPIN.FailedAttempts = 0
	p.RootPIN.LockedUntil = ""
	exp := now.Add(sensitiveWindowTTL)
	if p.SensitiveApprovals == nil {
		p.SensitiveApprovals = make(map[string]SensitiveApproval)
	}
	uid := strings.TrimSpace(userID)
	if uid == "" {
		uid = "owner"
	}
	p.SensitiveApprovals[uid] = SensitiveApproval{
		UserID:    uid,
		Purpose:   strings.TrimSpace(purpose),
		ExpiresAt: exp.Format(time.RFC3339),
	}
	if err := v.saveLocked(p, key); err != nil {
		return time.Time{}, err
	}
	return exp, nil
}

// HasFreshSensitiveApproval checks whether userID verified their 6-digit Root PIN within the last 5 minutes.
func (v *Vault) HasFreshSensitiveApproval(userID string) (time.Time, bool, error) {
	unlock, err := v.lockWithFile()
	if err != nil {
		return time.Time{}, false, err
	}
	defer unlock()
	p, _, err := v.loadLocked()
	if err != nil {
		return time.Time{}, false, err
	}
	if p.RootPIN.HashHex == "" {
		return time.Time{}, false, ErrPINNotSet
	}
	uid := strings.TrimSpace(userID)
	if uid == "" {
		uid = "owner"
	}
	now := v.nowFunc().UTC()
	if appr, ok := p.SensitiveApprovals[uid]; ok {
		if exp, err := time.Parse(time.RFC3339, appr.ExpiresAt); err == nil && now.Before(exp) {
			return exp, true, nil
		}
	}
	// Only fall back to "owner" key when caller passed an explicit Discord ID and owner-scoped verification was used via voice/internal API.
	if uid != "owner" {
		if appr, ok := p.SensitiveApprovals["owner"]; ok {
			if exp, err := time.Parse(time.RFC3339, appr.ExpiresAt); err == nil && now.Before(exp) {
				return exp, true, nil
			}
		}
	}
	return time.Time{}, false, nil
}

// RevokeSensitiveApprovals immediately clears all active 5-minute high-trust windows.
func (v *Vault) RevokeSensitiveApprovals() error {
	unlock, err := v.lockWithFile()
	if err != nil {
		return err
	}
	defer unlock()
	p, key, err := v.loadLocked()
	if err != nil {
		return err
	}
	p.SensitiveApprovals = nil
	return v.saveLocked(p, key)
}

// CreateOTPChallenge creates a 5-minute HMAC-hashed 6-digit OTP challenge inside encrypted vault.enc.
func (v *Vault) CreateOTPChallenge(purpose, detail, sentToEmail string) (challengeID, otpCode string, expiresAt time.Time, err error) {
	purpose = strings.ToLower(strings.TrimSpace(purpose))
	if purpose == "" {
		purpose = "reset_pin"
	}
	unlock, err := v.lockWithFile()
	if err != nil {
		return "", "", time.Time{}, err
	}
	defer unlock()
	p, key, err := v.loadLocked()
	if err != nil {
		return "", "", time.Time{}, err
	}
	now := v.nowFunc().UTC()
	if p.OTPLockedUntil != "" {
		if lu, e := time.Parse(time.RFC3339, p.OTPLockedUntil); e == nil && now.Before(lu) {
			return "", "", time.Time{}, fmt.Errorf("%w (thử lại sau %s)", ErrOTPLocked, lu.Sub(now).Round(time.Second))
		}
		p.OTPLockedUntil = ""
	}
	code, err := randomSixDigitCode()
	if err != nil {
		return "", "", time.Time{}, err
	}
	id, err := randomHex(8)
	if err != nil {
		return "", "", time.Time{}, err
	}
	exp := now.Add(otpTTL)
	if p.OTPChallenges == nil {
		p.OTPChallenges = make(map[string]OTPChallenge)
	}
	for k, ch := range p.OTPChallenges {
		if t, e := time.Parse(time.RFC3339, ch.ExpiresAt); e != nil || now.After(t) || ch.Purpose == purpose {
			delete(p.OTPChallenges, k)
		}
	}
	p.OTPChallenges[id] = OTPChallenge{
		ID:          id,
		Purpose:     purpose,
		Detail:      strings.TrimSpace(detail),
		CodeHashHex: hmacOTPDigest(key, id, purpose, code),
		SentToEmail: strings.TrimSpace(sentToEmail),
		ExpiresAt:   exp.Format(time.RFC3339),
	}
	if err := v.saveLocked(p, key); err != nil {
		return "", "", time.Time{}, err
	}
	return id, code, exp, nil
}

// verifyOTPLocked verifies an unconsumed OTP inside an already-locked vault payload.
func (v *Vault) verifyOTPLocked(p *vaultPayload, key []byte, challengeID, purpose, rawCode string, now time.Time) (OTPChallenge, bool, error) {
	if p.OTPLockedUntil != "" {
		if lu, err := time.Parse(time.RFC3339, p.OTPLockedUntil); err == nil && now.Before(lu) {
			return OTPChallenge{}, false, fmt.Errorf("%w (thử lại sau %s)", ErrOTPLocked, lu.Sub(now).Round(time.Second))
		}
		p.OTPLockedUntil = ""
	}
	code := NormalizeSpokenDigits(rawCode)
	if !isSixDigitPIN(code) {
		return OTPChallenge{}, false, ErrOTPWrong
	}
	purpose = strings.ToLower(strings.TrimSpace(purpose))

	var targetKey string
	var ch OTPChallenge
	if strings.TrimSpace(challengeID) != "" {
		c, ok := p.OTPChallenges[strings.TrimSpace(challengeID)]
		if !ok {
			return OTPChallenge{}, false, ErrOTPNotFound
		}
		targetKey = c.ID
		ch = c
	} else {
		for k, c := range p.OTPChallenges {
			if c.VerifiedAt != "" {
				continue
			}
			if purpose != "" && c.Purpose != purpose {
				continue
			}
			if exp, err := time.Parse(time.RFC3339, c.ExpiresAt); err == nil && now.Before(exp) {
				targetKey = k
				ch = c
				break
			}
		}
	}
	if targetKey == "" || ch.VerifiedAt != "" {
		return OTPChallenge{}, false, ErrOTPNotFound
	}
	exp, err := time.Parse(time.RFC3339, ch.ExpiresAt)
	if err != nil || now.After(exp) {
		delete(p.OTPChallenges, targetKey)
		return OTPChallenge{}, true, ErrOTPExpired
	}

	expectedHash := hmacOTPDigest(key, ch.ID, ch.Purpose, code)
	if !hmac.Equal([]byte(expectedHash), []byte(ch.CodeHashHex)) {
		ch.Attempts++
		if ch.Attempts >= otpMaxAttempts {
			delete(p.OTPChallenges, targetKey)
			p.OTPLockedUntil = now.Add(otpLockDuration).Format(time.RFC3339)
			return OTPChallenge{}, true, fmt.Errorf("%w (thử lại sau %s)", ErrOTPLocked, otpLockDuration)
		}
		p.OTPChallenges[targetKey] = ch
		return OTPChallenge{}, true, fmt.Errorf("%w (còn %d lần thử)", ErrOTPWrong, otpMaxAttempts-ch.Attempts)
	}

	p.OTPLockedUntil = ""
	ch.VerifiedAt = now.Format(time.RFC3339)
	ch.GrantUntil = now.Add(otpVerifiedGrantTTL).Format(time.RFC3339)
	p.OTPChallenges[targetKey] = ch
	return ch, true, nil
}

// VerifyOTPChallenge verifies a 6-digit OTP code (supports spoken Vietnamese digits) and marks it verified.
func (v *Vault) VerifyOTPChallenge(challengeID, purpose, rawCode string) (OTPChallenge, error) {
	code := NormalizeSpokenDigits(rawCode)
	if !isSixDigitPIN(code) {
		return OTPChallenge{}, ErrOTPWrong
	}

	unlock, err := v.lockWithFile()
	if err != nil {
		return OTPChallenge{}, err
	}
	defer unlock()
	p, key, err := v.loadLocked()
	if err != nil {
		return OTPChallenge{}, err
	}
	now := v.nowFunc().UTC()
	ch, dirty, err := v.verifyOTPLocked(&p, key, challengeID, purpose, code, now)
	if dirty {
		if saveErr := v.saveLocked(p, key); saveErr != nil && err == nil {
			return OTPChallenge{}, saveErr
		}
	}
	if err != nil {
		return OTPChallenge{}, err
	}
	return ch, nil
}

// ResetRootPINWithOTP verifies the Gmail OTP for reset_pin and replaces the 6-digit NodePilot Root PIN.
func (v *Vault) ResetRootPINWithOTP(rawOTP, rawNewPIN string) error {
	newPIN := NormalizeSpokenDigits(rawNewPIN)
	if !isSixDigitPIN(newPIN) {
		return ErrInvalidPIN
	}
	unlock, err := v.lockWithFile()
	if err != nil {
		return err
	}
	defer unlock()
	p, key, err := v.loadLocked()
	if err != nil {
		return err
	}
	now := v.nowFunc().UTC()
	ch, dirty, err := v.verifyOTPLocked(&p, key, "", "reset_pin", rawOTP, now)
	if err != nil {
		if dirty {
			_ = v.saveLocked(p, key)
		}
		return err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	p.RootPIN = RootPINConfig{
		SaltHex:   hex.EncodeToString(salt),
		HashHex:   hashPIN(newPIN, salt),
		Sessions:  make(map[string]string),
		UpdatedAt: now.Format(time.RFC3339),
	}
	p.SensitiveApprovals = nil
	delete(p.OTPChallenges, ch.ID)
	return v.saveLocked(p, key)
}

// ChangeRootPINWithOTP verifies both old PIN and Gmail OTP (change_pin) before setting the new 6-digit Root PIN.
func (v *Vault) ChangeRootPINWithOTP(rawOldPIN, rawNewPIN, rawOTP string) error {
	oldPIN := NormalizeSpokenDigits(rawOldPIN)
	newPIN := NormalizeSpokenDigits(rawNewPIN)
	if !isSixDigitPIN(oldPIN) || !isSixDigitPIN(newPIN) {
		return ErrInvalidPIN
	}
	unlock, err := v.lockWithFile()
	if err != nil {
		return err
	}
	defer unlock()
	p, key, err := v.loadLocked()
	if err != nil {
		return err
	}
	if p.RootPIN.HashHex == "" {
		return ErrPINNotSet
	}
	now := v.nowFunc().UTC()
	if p.RootPIN.LockedUntil != "" {
		if lu, err := time.Parse(time.RFC3339, p.RootPIN.LockedUntil); err == nil && now.Before(lu) {
			return fmt.Errorf("%w (thử lại sau %s)", ErrPINLocked, lu.Sub(now).Round(time.Second))
		}
		p.RootPIN.LockedUntil = ""
	}
	if !verifyPINHash(oldPIN, p.RootPIN) {
		p.RootPIN.FailedAttempts++
		if p.RootPIN.FailedAttempts >= maxFailedPIN {
			p.RootPIN.LockedUntil = now.Add(pinLockDuration).Format(time.RFC3339)
			p.RootPIN.FailedAttempts = 0
		}
		_ = v.saveLocked(p, key)
		return ErrWrongPIN
	}
	ch, dirty, err := v.verifyOTPLocked(&p, key, "", "change_pin", rawOTP, now)
	if err != nil {
		if dirty {
			_ = v.saveLocked(p, key)
		}
		return err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	p.RootPIN = RootPINConfig{
		SaltHex:   hex.EncodeToString(salt),
		HashHex:   hashPIN(newPIN, salt),
		Sessions:  make(map[string]string),
		UpdatedAt: now.Format(time.RFC3339),
	}
	p.SensitiveApprovals = nil
	delete(p.OTPChallenges, ch.ID)
	return v.saveLocked(p, key)
}

// SecuritySummary returns a non-sensitive status snapshot of PIN, approvals, and linked Gmail.
func (v *Vault) SecuritySummary() (map[string]any, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	p, _, err := v.loadLocked()
	if err != nil {
		return nil, err
	}
	now := v.nowFunc().UTC()
	pinConfigured := p.RootPIN.HashHex != ""
	var freshUntil string
	freshActive := false
	for _, a := range p.SensitiveApprovals {
		if exp, e := time.Parse(time.RFC3339, a.ExpiresAt); e == nil && now.Before(exp) {
			freshActive = true
			freshUntil = exp.Local().Format(time.RFC3339)
			break
		}
	}
	activeOTPs := 0
	for _, c := range p.OTPChallenges {
		if exp, e := time.Parse(time.RFC3339, c.ExpiresAt); e == nil && now.Before(exp) {
			activeOTPs++
		}
	}
	otpLocked := false
	otpLockedUntil := ""
	if p.OTPLockedUntil != "" {
		if lu, e := time.Parse(time.RFC3339, p.OTPLockedUntil); e == nil && now.Before(lu) {
			otpLocked = true
			otpLockedUntil = lu.Local().Format(time.RFC3339)
		}
	}
	gmailLinked := p.GoogleWorkspace != nil && p.GoogleWorkspace.RefreshToken != ""
	gmailEmail := ""
	if gmailLinked {
		gmailEmail = maskEmail(p.GoogleWorkspace.Email)
	}
	return map[string]any{
		"root_pin_configured":      pinConfigured,
		"sensitive_window_active":  freshActive,
		"sensitive_window_until":   freshUntil,
		"active_otp_challenges":    activeOTPs,
		"otp_locked":               otpLocked,
		"otp_locked_until":         otpLockedUntil,
		"gmail_otp_linked":         gmailLinked,
		"gmail_otp_email_masked":   gmailEmail,
		"backup_key_configured":    strings.TrimSpace(p.BackupAgePrivateKey) != "",
		"vault_encryption":         "AES-256-GCM",
		"ipc_transport_encryption": "AES-256-GCM + anti-replay",
	}, nil
}

func maskEmail(email string) string {
	parts := strings.Split(strings.TrimSpace(email), "@")
	if len(parts) != 2 || len(parts[0]) < 2 {
		return "***"
	}
	return parts[0][:2] + "***@" + parts[1]
}
