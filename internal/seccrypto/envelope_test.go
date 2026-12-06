package seccrypto

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestSealOpenAndReplayGuard(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "ipc.key")
	key, err := LoadOrCreateKey(keyPath, true)
	if err != nil {
		t.Fatalf("LoadOrCreateKey create: %v", err)
	}
	key2, err := LoadOrCreateKey(keyPath, false)
	if err != nil {
		t.Fatalf("LoadOrCreateKey reload: %v", err)
	}
	if !bytes.Equal(key, key2) {
		t.Fatalf("reloaded key mismatch")
	}

	plain := []byte(`{"pin":"310306","user_id":"833694103602331688"}`)
	envBytes, err := Seal(key, plain)
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if bytes.Contains(envBytes, []byte("310306")) {
		t.Fatalf("sealed envelope leaked plaintext")
	}

	guard := NewReplayGuard()
	got, err := Open(key, envBytes, guard)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("Open plaintext mismatch: got %q", got)
	}

	// Replaying the exact same envelope must be rejected.
	if _, err := Open(key, envBytes, guard); err == nil {
		t.Fatalf("expected replay rejection")
	}

	// Tampered envelope must fail authentication.
	tampered := bytes.Replace(envBytes, []byte(`"v":1`), []byte(`"v":2`), 1)
	if _, err := Open(key, tampered, nil); err == nil {
		t.Fatalf("expected tamper error")
	}
}

func TestEncryptDecryptBytesAndRedact(t *testing.T) {
	key, err := LoadOrCreateKey(filepath.Join(t.TempDir(), "k"), true)
	if err != nil {
		t.Fatal(err)
	}
	secret := []byte("gsk_test_secret_1234567890abcdef")
	blob, err := EncryptBytes(key, secret)
	if err != nil {
		t.Fatalf("EncryptBytes: %v", err)
	}
	if bytes.Contains(blob, secret) {
		t.Fatalf("encrypted blob contains plaintext")
	}
	got, err := DecryptBytes(key, blob)
	if err != nil || !bytes.Equal(got, secret) {
		t.Fatalf("DecryptBytes mismatch: %v %q", err, got)
	}

	msg := "Mã PIN của tôi là 310306 và key là gsk_TESTDUMMYKEY0000000000000000000000000000"
	red := RedactSensitiveText(msg)
	if strings.Contains(red, "310306") || strings.Contains(red, "gsk_TESTDUMMY") {
		t.Fatalf("RedactSensitiveText leaked secret: %q", red)
	}
}
