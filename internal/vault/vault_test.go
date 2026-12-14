package vault

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestVaultEncryptionAndRootPIN30DaySession(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "secrets")
	v, err := Open(dir)
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}

	now := time.Date(2026, 12, 5, 20, 0, 0, 0, time.UTC)
	v.nowFunc = func() time.Time { return now }

	// Unconfigured PIN rejects privileged call
	if err := v.VerifyPINOrSession("user1", ""); !errors.Is(err, ErrPINNotSet) {
		t.Fatalf("expected ErrPINNotSet, got %v", err)
	}

	// Reject non-6-digit PIN
	if err := v.SetRootPIN("", "1234", "", ""); !errors.Is(err, ErrInvalidPIN) {
		t.Fatalf("expected ErrInvalidPIN, got %v", err)
	}

	// Set initial PIN
	if err := v.SetRootPIN("", "654321", "", ""); err != nil {
		t.Fatalf("set initial PIN: %v", err)
	}

	// Missing session fails
	if err := v.VerifyPINOrSession("user1", ""); !errors.Is(err, ErrPINRequired) {
		t.Fatalf("expected ErrPINRequired, got %v", err)
	}

	// Wrong PIN increments failure counter; 5 attempts lock out
	for i := 0; i < 4; i++ {
		if _, err := v.UnlockRootPIN("user1", "000000"); !errors.Is(err, ErrWrongPIN) {
			t.Fatalf("attempt %d expected ErrWrongPIN, got %v", i, err)
		}
	}
	if _, err := v.UnlockRootPIN("user1", "000000"); !errors.Is(err, ErrWrongPIN) {
		t.Fatalf("5th attempt expected ErrWrongPIN, got %v", err)
	}
	if _, err := v.UnlockRootPIN("user1", "654321"); !errors.Is(err, ErrPINLocked) {
		t.Fatalf("expected ErrPINLocked right after 5 failures, got %v", err)
	}

	// Advance past 15-minute lockout
	now = now.Add(16 * time.Minute)
	exp, err := v.UnlockRootPIN("user1", "654321")
	if err != nil {
		t.Fatalf("unlock after lockout: %v", err)
	}
	if exp.Sub(now) != 30*24*time.Hour {
		t.Fatalf("expected 30d TTL, got %v", exp.Sub(now))
	}

	// Re-open vault from disk to verify AES-GCM persistence
	v2, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen vault: %v", err)
	}
	v2.nowFunc = func() time.Time { return now.Add(29 * 24 * time.Hour) }
	if err := v2.VerifyPINOrSession("user1", ""); err != nil {
		t.Fatalf("expected valid session at day 29, got %v", err)
	}

	// Session expires after day 30
	v2.nowFunc = func() time.Time { return now.Add(31 * 24 * time.Hour) }
	if err := v2.VerifyPINOrSession("user1", ""); !errors.Is(err, ErrPINRequired) {
		t.Fatalf("expected ErrPINRequired after day 30, got %v", err)
	}

	// Inline PIN re-authorizes and refreshes 30d session
	if err := v2.VerifyPINOrSession("user1", "654321"); err != nil {
		t.Fatalf("inline PIN failed: %v", err)
	}
	if err := v2.VerifyPINOrSession("user1", ""); err != nil {
		t.Fatalf("refreshed session expected valid, got %v", err)
	}

	// Reset PIN via reset key invalidates active sessions
	if err := v2.SetRootPIN("", "112233", "reset-secret-xyz", "reset-secret-xyz"); err != nil {
		t.Fatalf("reset PIN failed: %v", err)
	}
	if err := v2.VerifyPINOrSession("user1", ""); !errors.Is(err, ErrPINRequired) {
		t.Fatalf("expected session cleared on PIN reset, got %v", err)
	}
}

func TestVaultAccountsPersistence(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "secrets")
	v, err := Open(dir)
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}

	if err := v.UpsertMemoAccount("personal", "a@example.com", "pw1", "", true); err != nil {
		t.Fatalf("memo 1: %v", err)
	}
	if err := v.UpsertMemoAccount("work", "b@example.com", "pw2", "http://127.0.0.1:8088", false); err != nil {
		t.Fatalf("memo 2: %v", err)
	}
	if err := v.UpsertMemoAccountLocalJWT("google-main", "g@example.com", "6ae6b59a275ea1bd25f24a30", "http://127.0.0.1:8088", true); err != nil {
		t.Fatalf("memo local_jwt: %v", err)
	}
	gAcc, err := v.GetMemoAccount("google-main")
	if err != nil || gAcc.AuthMode != "local_jwt" || gAcc.UserID != "6ae6b59a275ea1bd25f24a30" || gAcc.Password != "" {
		t.Fatalf("unexpected local_jwt account: %+v err=%v", gAcc, err)
	}
	list, err := v.ListMemoAccountsSafe()
	if err != nil || len(list) != 3 {
		t.Fatalf("expected 3 safe accounts, got %d err=%v", len(list), err)
	}
	acc, err := v.GetMemoAccount("work")
	if err != nil || acc.Password != "pw2" {
		t.Fatalf("expected work pw2, got %+v err=%v", acc, err)
	}

	if err := v.SetWaveLinkAccount("admin123", "wlpass", "http://127.0.0.1:8080"); err != nil {
		t.Fatalf("wavelink: %v", err)
	}
	wl, err := v.GetWaveLinkAccount()
	if err != nil || wl.Username != "admin123" || wl.Password != "wlpass" {
		t.Fatalf("unexpected wavelink: %+v err=%v", wl, err)
	}

	if err := v.SetYouTubeClient("cid", "csec"); err != nil {
		t.Fatalf("yt client: %v", err)
	}
	if err := v.SetYouTubeRefreshToken("rtok", "Stephen YT"); err != nil {
		t.Fatalf("yt refresh: %v", err)
	}
	yt, err := v.GetYouTubeOAuth()
	if err != nil || yt.RefreshToken != "rtok" || yt.AccountLabel != "Stephen YT" {
		t.Fatalf("unexpected yt oauth: %+v err=%v", yt, err)
	}

	// Unifying on GoogleWorkspace migrates legacy YouTube credentials, stores scopes, and clears legacy slot.
	if err := v.SetGoogleWorkspaceRefreshTokenWithScopes("gw-rtok-1", "stephen@gmail.com", []string{
		"https://www.googleapis.com/auth/gmail.modify",
		"https://www.googleapis.com/auth/youtube.readonly",
	}); err != nil {
		t.Fatalf("SetGoogleWorkspaceRefreshTokenWithScopes: %v", err)
	}
	gw, err := v.GetGoogleWorkspaceOAuth()
	if err != nil || gw.RefreshToken != "gw-rtok-1" || gw.ClientID != "cid" || gw.ClientSecret != "csec" || len(gw.Scopes) != 2 {
		t.Fatalf("unexpected unified google workspace oauth: %+v err=%v", gw, err)
	}
	ytUnified, err := v.GetYouTubeOAuth()
	if err != nil || ytUnified.RefreshToken != "gw-rtok-1" || ytUnified.AccountLabel != "stephen@gmail.com" || ytUnified.ClientID != "cid" {
		t.Fatalf("expected GetYouTubeOAuth to prefer unified GoogleWorkspace token, got %+v err=%v", ytUnified, err)
	}
	tokens, err := v.ListActiveGoogleRefreshTokens()
	if err != nil || len(tokens) != 1 || tokens[0] != "gw-rtok-1" {
		t.Fatalf("expected exactly 1 active refresh token after unification, got %v err=%v", tokens, err)
	}

	// Ensure distinct legacy + workspace tokens are both listed before cleanup.
	if err := v.SetYouTubeClient("cid", "csec"); err != nil {
		t.Fatalf("SetYouTubeClient legacy: %v", err)
	}
	if err := v.SetYouTubeRefreshToken("legacy-rtok-2", "YT2"); err != nil {
		t.Fatalf("SetYouTubeRefreshToken legacy: %v", err)
	}
	both, err := v.ListActiveGoogleRefreshTokens()
	if err != nil || len(both) != 2 {
		t.Fatalf("expected 2 distinct active refresh tokens, got %v err=%v", both, err)
	}

	// TokenClientID tracks the client ID that minted the stored RefreshToken even after switching OAuth clients.
	entries, err := v.ListActiveGoogleRefreshTokenEntries()
	if err != nil || len(entries) != 2 {
		t.Fatalf("expected 2 token entries, got %+v err=%v", entries, err)
	}
	if entries[0].Token != "gw-rtok-1" || entries[0].ClientID != "cid" {
		t.Fatalf("expected gw-rtok-1 owned by cid, got %+v", entries[0])
	}
	if err := v.SetGoogleWorkspaceClient("new-web-cid", "new-web-sec"); err != nil {
		t.Fatalf("SetGoogleWorkspaceClient switch: %v", err)
	}
	entriesAfterSwitch, err := v.ListActiveGoogleRefreshTokenEntries()
	if err != nil || len(entriesAfterSwitch) != 2 {
		t.Fatalf("expected 2 entries after switch, got %+v err=%v", entriesAfterSwitch, err)
	}
	if entriesAfterSwitch[0].Token != "gw-rtok-1" || entriesAfterSwitch[0].ClientID != "cid" {
		t.Fatalf("expected old gw-rtok-1 to retain TokenClientID=cid after client switch, got %+v", entriesAfterSwitch[0])
	}
	if err := v.SetGoogleWorkspaceRefreshTokenWithScopes("gw-rtok-web-2", "stephen@gmail.com", []string{"scope1"}); err != nil {
		t.Fatalf("SetGoogleWorkspaceRefreshTokenWithScopes new web: %v", err)
	}
	entriesAfterNewTok, err := v.ListActiveGoogleRefreshTokenEntries()
	if err != nil || len(entriesAfterNewTok) != 1 || entriesAfterNewTok[0].Token != "gw-rtok-web-2" || entriesAfterNewTok[0].ClientID != "new-web-cid" {
		t.Fatalf("expected single new-web-cid entry, got %+v err=%v", entriesAfterNewTok, err)
	}

	// Ensure secrets are not plaintext on disk
	raw, err := os.ReadFile(filepath.Join(dir, "vault.enc"))
	if err != nil {
		t.Fatalf("read vault.enc: %v", err)
	}
	if len(raw) == 0 {
		t.Fatal("vault.enc empty")
	}
	for _, secret := range []string{"pw1", "pw2", "wlpass", "csec", "rtok", "gw-rtok-1", "legacy-rtok-2"} {
		if containsBytes(raw, []byte(secret)) {
			t.Fatalf("plaintext secret %q found in vault.enc", secret)
		}
	}
}

func TestVaultBackupAgeKeyAndSummary(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "secrets")
	v, err := Open(dir)
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}

	if ok, err := v.HasBackupAgeKey(); err != nil || ok {
		t.Fatalf("expected HasBackupAgeKey=false initially, got %v err=%v", ok, err)
	}

	// Reject malformed keys
	if err := v.SetBackupAgeKey("not-an-age-key"); err == nil {
		t.Fatal("expected error for invalid age key")
	}

	// Accept multiline age-keygen output cleanly
	fakeAgeKey := "AGE-SECRET-KEY-1QQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQ"
	multiline := "# created: 2026-12-08T10:00:00Z\n# public key: age1example\n" + fakeAgeKey + "\n"
	if err := v.SetBackupAgeKey(multiline); err != nil {
		t.Fatalf("SetBackupAgeKey multiline failed: %v", err)
	}

	got, err := v.GetBackupAgeKey()
	if err != nil || got != fakeAgeKey {
		t.Fatalf("GetBackupAgeKey got %q err=%v", got, err)
	}

	sum, err := v.SecuritySummary()
	if err != nil {
		t.Fatalf("SecuritySummary: %v", err)
	}
	if sum["backup_key_configured"] != true {
		t.Fatalf("expected backup_key_configured=true, got %+v", sum)
	}

	// Verify key is encrypted on disk
	raw, err := os.ReadFile(filepath.Join(dir, "vault.enc"))
	if err != nil {
		t.Fatalf("read vault.enc: %v", err)
	}
	if containsBytes(raw, []byte(fakeAgeKey)) {
		t.Fatal("plaintext Age secret key found in vault.enc")
	}
}

func containsBytes(haystack, needle []byte) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		match := true
		for j := range needle {
			if haystack[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
