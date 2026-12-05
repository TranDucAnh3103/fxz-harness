package mcpeco

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/vault"
)

func TestMaskSensitiveMemo(t *testing.T) {
	// Tag-based full redaction
	masked, had := MaskSensitiveMemo("Ghi chu thuong", "noi dung bat ky", []string{"work", "secret"})
	if !had || !strings.Contains(masked, MemoStackFrontendURL) {
		t.Fatalf("expected full redaction on secret tag, got masked=%q had=%v", masked, had)
	}

	// Title-based full redaction
	masked2, had2 := MaskSensitiveMemo("Mật khẩu server ZHost", "user: abc", nil)
	if !had2 || !strings.Contains(masked2, MemoStackFrontendURL) {
		t.Fatalf("expected full redaction on password title, got masked=%q had=%v", masked2, had2)
	}

	// Line-level secret redaction keeping non-secret lines visible
	raw := "Server IP: 100.123.94.61\nAPI_KEY: sk-supersecretkey1234567890\nGhi chu: chay port 8080"
	masked3, had3 := MaskSensitiveMemo("Cau hinh WaveLink", raw, []string{"dev"})
	if !had3 {
		t.Fatalf("expected secret detection on API_KEY line")
	}
	if !strings.Contains(masked3, "100.123.94.61") || strings.Contains(masked3, "sk-supersecretkey1234567890") {
		t.Fatalf("unexpected line redaction: %q", masked3)
	}

	// Safe note passes untouched
	masked4, had4 := MaskSensitiveMemo("Hoc Go", "Dung context.WithTimeout", []string{"study"})
	if had4 || masked4 != "Dung context.WithTimeout" {
		t.Fatalf("expected safe note untouched, got %q had=%v", masked4, had4)
	}
}

func TestParseYouTubeAtomFeed(t *testing.T) {
	xmlData := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns:yt="http://www.youtube.com/xml/schemas/2015" xmlns="http://www.w3.org/2005/Atom">
  <title>Go Podcast Playlist</title>
  <entry>
    <yt:videoId>dQw4w9WgXcQ</yt:videoId>
    <title>Concurrency Patterns in Go</title>
    <author><name>GopherCon</name></author>
    <published>2026-12-01T10:00:00+00:00</published>
  </entry>
</feed>`)
	title, items, err := ParseYouTubeAtomFeed(xmlData)
	if err != nil {
		t.Fatalf("ParseYouTubeAtomFeed: %v", err)
	}
	if title != "Go Podcast Playlist" || len(items) != 1 {
		t.Fatalf("unexpected title=%q len=%d", title, len(items))
	}
	if items[0].VideoID != "dQw4w9WgXcQ" || items[0].ChannelTitle != "GopherCon" {
		t.Fatalf("unexpected item: %+v", items[0])
	}
}

func TestParseUsageAndClassifyTier(t *testing.T) {
	raw := []byte(`{
		"plan": "Antigravity",
		"quotas": {
			"gemini-4-hydrogen-high": {"displayName": "Gemini 4 Hydrogen (High)", "remainingPercentage": 45, "resetAt": "2026-12-05T15:00:00Z", "total": 100, "used": 55, "unlimited": false},
			"gemini-4-hydrogen-low": {"displayName": "Gemini 4 Hydrogen (Low)", "remainingPercentage": 15, "resetAt": "2026-12-05T15:00:00Z", "total": 100, "used": 85, "unlimited": false},
			"gemini-2.5-flash": {"displayName": "Flash", "remainingPercentage": 90, "resetAt": "2026-12-05T15:00:00Z", "total": 100, "used": 10, "unlimited": false}
		}
	}`)
	items := ParseUsageResponse("ag-1", "antigravity", "piganh408@gmail.com", raw)
	if len(items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(items))
	}
	tiers := map[string]string{}
	for _, it := range items {
		tiers[it.ModelID] = it.StatusTier
	}
	if tiers["gemini-4-hydrogen-high"] != "yellow" || tiers["gemini-4-hydrogen-low"] != "red" || tiers["gemini-2.5-flash"] != "ok" {
		t.Fatalf("unexpected tier classification: %+v", tiers)
	}
}

func TestNodePilotPINRequiredWithoutSession(t *testing.T) {
	v, err := vault.Open(filepath.Join(t.TempDir(), "secrets"))
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}
	_ = v.SetRootPIN("", "123456", "", "")
	np := NewNodePilotClient(v, nil, "", "owner1")
	if _, err := np.ControlService(context.Background(), "owner1", "", "systemd", "mysql", "restart"); err == nil {
		t.Fatal("expected ControlService to fail without active PIN or session")
	}
	if _, err := np.ControlStack(context.Background(), "owner1", "", "memostack", "start"); err == nil {
		t.Fatal("expected ControlStack to fail without active PIN or session")
	}
}

func TestSignMemoStackJWT(t *testing.T) {
	tok, err := SignMemoStackJWT("6ae6b59a275ea1bd25f24a30", "super-secret-jwt-key", 15*time.Minute)
	if err != nil {
		t.Fatalf("SignMemoStackJWT: %v", err)
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3 JWT segments, got %d", len(parts))
	}
	mac := hmac.New(sha256.New, []byte("super-secret-jwt-key"))
	mac.Write([]byte(parts[0] + "." + parts[1]))
	expectedSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if parts[2] != expectedSig {
		t.Fatalf("JWT signature mismatch: got %s want %s", parts[2], expectedSig)
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	var claims map[string]any
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		t.Fatalf("unmarshal claims: %v", err)
	}
	if claims["id"] != "6ae6b59a275ea1bd25f24a30" {
		t.Fatalf("unexpected user id claim: %+v", claims)
	}
}
