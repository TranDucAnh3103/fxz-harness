package mcpeco

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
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
	if _, err := v.UnlockRootPIN("owner1", "123456"); err != nil {
		t.Fatalf("UnlockRootPIN: %v", err)
	}
	if _, err := np.ControlStack(context.Background(), "owner1", "", "wavelink", "rm"); err == nil {
		t.Fatal("expected ControlStack to reject invalid action 'rm'")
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

func TestMemoClientUpdateAndFindRelatedNotes(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("JWT_SECRET=test-jwt-secret-key\n"), 0o600); err != nil {
		t.Fatalf("write env: %v", err)
	}
	t.Setenv("MEMOSTACK_ENV_FILE", envPath)

	var putMethod, putPath string
	var putBody map[string]any

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/api/notes/note123":
			putMethod = r.Method
			putPath = r.URL.Path
			_ = json.NewDecoder(r.Body).Decode(&putBody)
			_, _ = w.Write([]byte(`{"data":{"_id":"note123","title":"UI/UX 3 icon trang chủ","content":"Thùng rác màu đỏ","updatedAt":"2026-12-08T00:10:00Z"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/ai/search":
			_, _ = w.Write([]byte(`{"data":[{"_id":"note123","title":"Icon xóa, ẩn, chỉnh sửa trang chủ","content":"Hiển thị 3 icon cho card","updatedAt":"2026-12-07T23:50:00Z"}]}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/notes"):
			_, _ = w.Write([]byte(`{"data":[{"_id":"note123","title":"Icon xóa, ẩn, chỉnh sửa trang chủ","content":"Hiển thị 3 icon cho card","updatedAt":"2026-12-07T23:50:00Z"},{"_id":"note999","title":"Lịch học AI Driven","content":"Phòng C105 12:10","updatedAt":"2026-12-07T12:00:00Z"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	v, err := vault.Open(filepath.Join(dir, "secrets"))
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}
	if err := v.UpsertMemoAccountLocalJWT("main", "stephen@example.com", "user-id-1", ts.URL, true); err != nil {
		t.Fatalf("UpsertMemoAccountLocalJWT: %v", err)
	}

	client := NewMemoClient(v)
	client.http = ts.Client()

	updated, alias, err := client.UpdateNote(context.Background(), "main", "note123", "", "Thùng rác màu đỏ", nil)
	if err != nil {
		t.Fatalf("UpdateNote error: %v", err)
	}
	if putMethod != http.MethodPut || putPath != "/api/notes/note123" || alias != "main" || updated.ID != "note123" {
		t.Fatalf("unexpected UpdateNote call/result: method=%s path=%s alias=%s note=%+v", putMethod, putPath, alias, updated)
	}
	if _, hasTitle := putBody["title"]; hasTitle || putBody["content"] != "Thùng rác màu đỏ" {
		t.Fatalf("expected partial payload without empty title, got %+v", putBody)
	}

	related, _, err := client.FindRelatedNotes(context.Background(), "main", "Hiển thị 3 icon xóa ẩn chỉnh sửa", "Dùng icon thùng rác đỏ", 3)
	if err != nil {
		t.Fatalf("FindRelatedNotes error: %v", err)
	}
	if len(related) != 1 || related[0].ID != "note123" {
		t.Fatalf("expected only note123 related, got %+v", related)
	}

	unrelated, _, err := client.FindRelatedNotes(context.Background(), "main", "Hóa đơn tiền điện tháng 12", "Thanh toán EVN", 3)
	if err != nil {
		t.Fatalf("FindRelatedNotes unrelated error: %v", err)
	}
	if len(unrelated) != 0 {
		t.Fatalf("expected no related notes for unrelated topic, got %+v", unrelated)
	}
}

func TestMemoClientPGVectorSemanticAnd401Retry(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("JWT_SECRET=test-jwt-secret-key\n"), 0o600); err != nil {
		t.Fatalf("write env: %v", err)
	}
	t.Setenv("MEMOSTACK_ENV_FILE", envPath)

	searchCalls := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/ai/search":
			searchCalls++
			if searchCalls == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"success":false,"error":"expired"}`))
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"data":[{"note_id":"pg123","content_chunk":"Cau hinh Tailscale subnet va NodePilot","metadata":{"title":"Ha tang Tailscale","tags":["infra","tailscale"]},"similarity":0.91}]}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/notes"):
			_, _ = w.Write([]byte(`{"success":true,"data":{"notes":[]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	v, err := vault.Open(filepath.Join(dir, "secrets"))
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}
	if err := v.UpsertMemoAccountLocalJWT("main", "stephen@example.com", "user-id-1", ts.URL, true); err != nil {
		t.Fatalf("UpsertMemoAccountLocalJWT: %v", err)
	}

	client := NewMemoClient(v)
	client.http = ts.Client()

	// Seed a stale cached token to verify 401 triggers refresh + 1 retry
	client.mu.Lock()
	client.tokens["main"] = cachedJWT{token: "stale-tok", baseURL: ts.URL, expires: time.Now().Add(5 * time.Minute)}
	client.mu.Unlock()

	results, alias, err := client.SearchNotes(context.Background(), "main", "Tailscale", "semantic", 5)
	if err != nil {
		t.Fatalf("SearchNotes semantic after 401 retry: %v", err)
	}
	if searchCalls != 2 || alias != "main" || len(results) != 1 {
		t.Fatalf("expected 2 search calls and 1 parsed pgvector result, got calls=%d alias=%s len=%d", searchCalls, alias, len(results))
	}
	if results[0].ID != "pg123" || results[0].Title != "Ha tang Tailscale" || !strings.Contains(results[0].Content, "Tailscale") || len(results[0].Tags) != 2 {
		t.Fatalf("pgvector fields not mapped properly: %+v", results[0])
	}

	related, _, err := client.FindRelatedNotes(context.Background(), "main", "Ha tang Tailscale", "Cau hinh NodePilot", 3)
	if err != nil {
		t.Fatalf("FindRelatedNotes pgvector: %v", err)
	}
	if len(related) != 1 || related[0].ID != "pg123" {
		t.Fatalf("expected pg123 from semantic FindRelatedNotes, got %+v", related)
	}
}
