package vault

import (
	"errors"
	"testing"
	"time"
)

func TestNormalizeSpokenDigits(t *testing.T) {
	got := NormalizeSpokenDigits("ba một không ba không sáu")
	if got != "310306" {
		t.Fatalf("NormalizeSpokenDigits = %q, want 310306", got)
	}
	if got := NormalizeSpokenDigits("123-456"); got != "123456" {
		t.Fatalf("NormalizeSpokenDigits digits = %q, want 123456", got)
	}
}

func TestFreshSensitivePINAndExpiry(t *testing.T) {
	v, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cur := time.Date(2026, 12, 6, 7, 0, 0, 0, time.UTC)
	v.nowFunc = func() time.Time { return cur }

	if err := v.SetRootPIN("", "310306", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := v.HasFreshSensitiveApproval("owner"); err != nil || ok {
		t.Fatalf("expected no fresh approval initially, got ok=%v err=%v", ok, err)
	}
	if _, err := v.VerifyFreshSensitivePIN("owner", "999999", "test"); !errors.Is(err, ErrWrongPIN) {
		t.Fatalf("expected ErrWrongPIN, got %v", err)
	}
	if _, err := v.VerifyFreshSensitivePIN("owner", "ba một không ba không sáu", "stop service"); err != nil {
		t.Fatalf("VerifyFreshSensitivePIN failed: %v", err)
	}
	if _, ok, err := v.HasFreshSensitiveApproval("owner"); err != nil || !ok {
		t.Fatalf("expected active approval, got ok=%v err=%v", ok, err)
	}

	cur = cur.Add(6 * time.Minute)
	if _, ok, err := v.HasFreshSensitiveApproval("owner"); err != nil || ok {
		t.Fatalf("expected approval to expire after 5m, got ok=%v err=%v", ok, err)
	}
}

func TestOTPChallengeLockoutResetAndChangePIN(t *testing.T) {
	v, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cur := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	v.nowFunc = func() time.Time { return cur }

	if err := v.SetRootPIN("", "111222", "", ""); err != nil {
		t.Fatal(err)
	}

	// 1. Lockout for 15 minutes after 3 wrong attempts
	id, code, _, err := v.CreateOTPChallenge("reset_pin", "quên PIN", "user@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(code) != 6 || id == "" {
		t.Fatalf("invalid otp challenge output")
	}
	for i := 0; i < 2; i++ {
		if _, err := v.VerifyOTPChallenge(id, "reset_pin", "000000"); !errors.Is(err, ErrOTPWrong) {
			t.Fatalf("attempt %d: got %v", i, err)
		}
	}
	if _, err := v.VerifyOTPChallenge(id, "reset_pin", "000000"); !errors.Is(err, ErrOTPLocked) {
		t.Fatalf("3rd attempt: expected ErrOTPLocked, got %v", err)
	}

	// Still locked 5 minutes later (both CreateOTPChallenge and VerifyOTPChallenge blocked)
	cur = cur.Add(5 * time.Minute)
	if _, _, _, err := v.CreateOTPChallenge("reset_pin", "retry too early", "user@example.com"); !errors.Is(err, ErrOTPLocked) {
		t.Fatalf("create during 15m lockout: expected ErrOTPLocked, got %v", err)
	}
	if _, err := v.VerifyOTPChallenge(id, "reset_pin", code); !errors.Is(err, ErrOTPLocked) {
		t.Fatalf("verify during 15m lockout: expected ErrOTPLocked, got %v", err)
	}

	// Advance past 15 minutes (+11m = 16m total) -> unlocked
	cur = cur.Add(11 * time.Minute)

	// 2. Valid reset_pin OTP replaces PIN
	_, code2, _, err := v.CreateOTPChallenge("reset_pin", "reset", "user@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := v.ResetRootPINWithOTP(code2, "654321"); err != nil {
		t.Fatalf("ResetRootPINWithOTP failed: %v", err)
	}
	if _, err := v.VerifyFreshSensitivePIN("owner", "654321", "verify new"); err != nil {
		t.Fatalf("new PIN failed to verify: %v", err)
	}

	// 3. Change PIN requires both old PIN + OTP
	_, code3, _, err := v.CreateOTPChallenge("change_pin", "change", "user@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := v.ChangeRootPINWithOTP("654321", "246810", code3); err != nil {
		t.Fatalf("ChangeRootPINWithOTP failed: %v", err)
	}
	if _, err := v.VerifyFreshSensitivePIN("owner", "246810", "verify changed"); err != nil {
		t.Fatalf("changed PIN failed to verify: %v", err)
	}
}
