package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tranducanh3103/harness-agent/internal/vault"
)

func postInternalPlain(t *testing.T, ts *httptest.Server, path string, payload any) (int, map[string]any) {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, ts.URL+path, bytes.NewReader(b))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-FXZ-Internal-Token", "test-internal-token")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("http Do: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

func TestBackupValidationAndOTPFlow(t *testing.T) {
	tmpDir := t.TempDir()
	v, err := vault.Open(tmpDir)
	if err != nil {
		t.Fatalf("vault.Open: %v", err)
	}
	if err := v.SetRootPIN("", "654321", "reset-ok", "reset-ok"); err != nil {
		t.Fatalf("SetRootPIN: %v", err)
	}

	var gotScript string
	var gotArgs []string
	var gotStdin string

	srv := NewServer(Config{
		InternalToken: "test-internal-token",
		Vault:         v,
	})
	srv.backupRunner = func(_ context.Context, scriptPath string, args []string, stdinData string) (string, error) {
		gotScript = scriptPath
		gotArgs = append([]string(nil), args...)
		gotStdin = stdinData
		return "=== gdrive ===\nwavelink_audio_app_2026-12-09_030000.sql.gz.age\nCHECKSUM OK\nRESTORE OK", nil
	}

	t.Setenv("FXZ_IPC_REQUIRE_ENC", "false")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Path traversal / bad file name must be rejected
	status, _ := postInternalPlain(t, ts, "/internal/backup/restore", map[string]any{
		"target":   "wavelink",
		"tier":     "daily",
		"file":     "../etc/passwd",
		"mode":     "verify_only",
		"otp_code": "123456",
		"confirm":  "VERIFY",
	})
	if status != http.StatusBadRequest {
		t.Fatalf("path traversal status = %d, want 400", status)
	}

	// 2. Backup-set-key requires valid 6-digit Root PIN
	fakeKey := "AGE-SECRET-KEY-1QQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQ"
	status, _ = postInternalPlain(t, ts, "/internal/backup/set-key", map[string]any{
		"user_id":         "owner",
		"pin":             "000000",
		"age_private_key": fakeKey,
	})
	if status != http.StatusUnauthorized {
		t.Fatalf("wrong PIN status = %d, want 401", status)
	}

	status, out := postInternalPlain(t, ts, "/internal/backup/set-key", map[string]any{
		"user_id":         "owner",
		"pin":             "654321",
		"age_private_key": fakeKey,
	})
	if status != http.StatusOK || out["ok"] != true {
		t.Fatalf("set-key valid PIN failed: status=%d out=%+v", status, out)
	}

	// 3. List backups works and indicates key configured
	status, out = postInternalPlain(t, ts, "/internal/backup/list", map[string]any{
		"target": "wavelink",
		"tier":   "daily",
	})
	if status != http.StatusOK || out["backup_key_configured"] != true {
		t.Fatalf("backup list failed: status=%d out=%+v", status, out)
	}
	if gotScript != backupScriptPaths["wavelink"] || len(gotArgs) != 2 || gotArgs[0] != "--list" {
		t.Fatalf("unexpected list script/args: %s %v", gotScript, gotArgs)
	}

	// 4. Create real OTP for purpose restore_backup
	_, otpCode, _, err := v.CreateOTPChallenge("restore_backup", "unit test", "owner@example.com")
	if err != nil {
		t.Fatalf("CreateOTPChallenge: %v", err)
	}

	// 4a. Wrong confirm word on restore must reject WITHOUT burning OTP
	status, _ = postInternalPlain(t, ts, "/internal/backup/restore", map[string]any{
		"target":   "memostack",
		"tier":     "daily",
		"file":     "latest",
		"mode":     "restore",
		"otp_code": otpCode,
		"confirm":  "VERIFY",
		"drop":     true,
	})
	if status != http.StatusBadRequest {
		t.Fatalf("missing RESTORE confirm status = %d, want 400", status)
	}

	// 4b. Valid restore request executes with Vault key via stdin (never argv) and consumes OTP
	status, out = postInternalPlain(t, ts, "/internal/backup/restore", map[string]any{
		"target":   "memostack",
		"tier":     "daily",
		"file":     "latest",
		"mode":     "restore",
		"otp_code": otpCode,
		"confirm":  "restore",
		"drop":     true,
	})
	if status != http.StatusOK || out["ok"] != true {
		t.Fatalf("valid restore failed: status=%d out=%+v", status, out)
	}
	if gotScript != backupScriptPaths["memostack"] {
		t.Fatalf("gotScript = %s, want %s", gotScript, backupScriptPaths["memostack"])
	}
	if gotStdin != fakeKey {
		t.Fatalf("age key was not passed via stdin cleanly")
	}
	joinedArgs := strings.Join(gotArgs, " ")
	if strings.Contains(joinedArgs, fakeKey) {
		t.Fatal("age key leaked into script argv!")
	}
	if !strings.Contains(joinedArgs, "--key-stdin") || !strings.Contains(joinedArgs, "--drop") {
		t.Fatalf("expected --key-stdin and --drop in args, got %v", gotArgs)
	}

	// 4c. Reusing the same OTP must fail
	status, _ = postInternalPlain(t, ts, "/internal/backup/restore", map[string]any{
		"target":   "memostack",
		"tier":     "daily",
		"file":     "latest",
		"mode":     "verify_only",
		"otp_code": otpCode,
		"confirm":  "VERIFY",
	})
	if status != http.StatusUnauthorized {
		t.Fatalf("OTP replay status = %d, want 401", status)
	}
}
