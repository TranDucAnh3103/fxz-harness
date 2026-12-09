package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tranducanh3103/harness-agent/internal/vault"
)

func TestImportBackupKeyFromReader(t *testing.T) {
	vaultDir := filepath.Join(t.TempDir(), "secrets")
	fakeKey := "AGE-SECRET-KEY-1QQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQ"

	if err := importBackupKeyFromReader(vaultDir, strings.NewReader("bad-key")); err == nil {
		t.Fatal("expected error for invalid age key")
	}

	input := "# public key: age1example\n" + fakeKey + "\n"
	if err := importBackupKeyFromReader(vaultDir, strings.NewReader(input)); err != nil {
		t.Fatalf("importBackupKeyFromReader failed: %v", err)
	}

	v, err := vault.Open(vaultDir)
	if err != nil {
		t.Fatalf("vault.Open: %v", err)
	}
	got, err := v.GetBackupAgeKey()
	if err != nil || got != fakeKey {
		t.Fatalf("GetBackupAgeKey got %q err=%v", got, err)
	}
}
