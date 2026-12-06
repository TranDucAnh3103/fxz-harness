package webhook

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/tranducanh3103/harness-agent/internal/seccrypto"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

func TestInternalSecurityEncryptedIPCAndAntiReplay(t *testing.T) {
	tmpDir := t.TempDir()
	ipcKeyPath := filepath.Join(tmpDir, "ipc.key")
	v, err := vault.Open(tmpDir)
	if err != nil {
		t.Fatalf("vault.Open: %v", err)
	}
	if err := v.SetRootPIN("", "654321", "reset-ok", "reset-ok"); err != nil {
		t.Fatalf("SetRootPIN: %v", err)
	}

	t.Setenv("FXZ_IPC_KEY_FILE", ipcKeyPath)
	t.Setenv("FXZ_IPC_REQUIRE_ENC", "true")

	srv := NewServer(Config{
		InternalToken: "test-internal-token",
		Vault:         v,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	key, err := seccrypto.LoadOrCreateKey(ipcKeyPath, true)
	if err != nil {
		t.Fatalf("LoadOrCreateKey: %v", err)
	}

	plainBody, err := json.Marshal(map[string]string{
		"user_id": "owner-1",
		"pin":     "654321",
		"purpose": "verify encrypted IPC",
	})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	// 1. Plaintext POST must be rejected with 403 Forbidden when FXZ_IPC_REQUIRE_ENC=true.
	reqPlain, _ := http.NewRequest(http.MethodPost, ts.URL+"/internal/security/verify-pin", bytes.NewReader(plainBody))
	reqPlain.Header.Set("Content-Type", "application/json")
	reqPlain.Header.Set("X-FXZ-Internal-Token", "test-internal-token")
	respPlain, err := ts.Client().Do(reqPlain)
	if err != nil {
		t.Fatalf("plaintext Do: %v", err)
	}
	respPlain.Body.Close()
	if respPlain.StatusCode != http.StatusForbidden {
		t.Fatalf("plaintext status = %d, want %d", respPlain.StatusCode, http.StatusForbidden)
	}

	// 2. Properly sealed AES-256-GCM POST must succeed and return an encrypted response.
	sealedReq, err := seccrypto.Seal(key, plainBody)
	if err != nil {
		t.Fatalf("seccrypto.Seal: %v", err)
	}
	reqEnc, _ := http.NewRequest(http.MethodPost, ts.URL+"/internal/security/verify-pin", bytes.NewReader(sealedReq))
	reqEnc.Header.Set("Content-Type", seccrypto.ContentTypeEnc)
	reqEnc.Header.Set(seccrypto.HeaderEncrypted, seccrypto.HeaderValueAESV1)
	reqEnc.Header.Set("X-FXZ-Internal-Token", "test-internal-token")
	respEnc, err := ts.Client().Do(reqEnc)
	if err != nil {
		t.Fatalf("encrypted Do: %v", err)
	}
	rawResp, _ := io.ReadAll(respEnc.Body)
	respEnc.Body.Close()
	if respEnc.StatusCode != http.StatusOK {
		t.Fatalf("encrypted status = %d, want %d (body=%s)", respEnc.StatusCode, http.StatusOK, string(rawResp))
	}
	if gotHdr := respEnc.Header.Get(seccrypto.HeaderEncrypted); gotHdr != seccrypto.HeaderValueAESV1 {
		t.Fatalf("response header %s = %q, want %q", seccrypto.HeaderEncrypted, gotHdr, seccrypto.HeaderValueAESV1)
	}

	decryptedResp, err := seccrypto.Open(key, rawResp, nil)
	if err != nil {
		t.Fatalf("seccrypto.Open response: %v", err)
	}
	var out struct {
		OK        bool   `json:"ok"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.Unmarshal(decryptedResp, &out); err != nil {
		t.Fatalf("json.Unmarshal decrypted response: %v", err)
	}
	if !out.OK || out.ExpiresAt == "" {
		t.Fatalf("unexpected decrypted response: %+v", out)
	}

	// 3. Replaying the exact same sealed ciphertext must be rejected with 403 Forbidden.
	reqReplay, _ := http.NewRequest(http.MethodPost, ts.URL+"/internal/security/verify-pin", bytes.NewReader(sealedReq))
	reqReplay.Header.Set("Content-Type", seccrypto.ContentTypeEnc)
	reqReplay.Header.Set(seccrypto.HeaderEncrypted, seccrypto.HeaderValueAESV1)
	reqReplay.Header.Set("X-FXZ-Internal-Token", "test-internal-token")
	respReplay, err := ts.Client().Do(reqReplay)
	if err != nil {
		t.Fatalf("replay Do: %v", err)
	}
	respReplay.Body.Close()
	if respReplay.StatusCode != http.StatusForbidden {
		t.Fatalf("replay status = %d, want %d", respReplay.StatusCode, http.StatusForbidden)
	}
}
