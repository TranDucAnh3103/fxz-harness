package mcpeco

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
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
		case r.Method == http.MethodGet && r.URL.Path == "/api/notes/note123":
			_, _ = w.Write([]byte(`{"data":{"_id":"note123","title":"Icon xóa, ẩn, chỉnh sửa trang chủ","content":"Hiển thị 3 icon cho card","updatedAt":"2026-12-07T23:50:00Z"}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/notes/note123":
			putMethod = r.Method
			putPath = r.URL.Path
			_ = json.NewDecoder(r.Body).Decode(&putBody)
			_, _ = w.Write([]byte(`{"data":{"_id":"note123","title":"UI/UX 3 icon trang chủ","content":"Thùng rác màu đỏ","updatedAt":"2026-12-08T00:10:00Z"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/ai/search":
			_, _ = w.Write([]byte(`{"data":[{"_id":"note123","title":"Icon xóa, ẩn, chỉnh sửa trang chủ","content":"Hiển thị 3 icon cho card","updatedAt":"2026-12-07T23:50:00Z"},{"_id":"algebra","title":"Đề thi Đại số – Mã 101 (BAS1201_TX)","content":"Học viện Công nghệ Bưu chính Viễn thông. Đề thi kết thúc học phần."}]}`))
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

	unrelated, _, err = client.FindRelatedNotes(context.Background(), "main", "Đề thi và đáp án Kỹ thuật số – Đề số 4", "Học viện Công nghệ Bưu chính Viễn thông. Đề thi kết thúc học phần. Bảng chân trị.", 3)
	if err != nil || len(unrelated) != 0 {
		t.Fatalf("exam for another subject should not block note creation, got %+v, err=%v", unrelated, err)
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

func TestMemoClientDeleteRestoreFoldersAndMetadata(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("JWT_SECRET=test-jwt-secret-key\n"), 0o600); err != nil {
		t.Fatalf("write env: %v", err)
	}
	t.Setenv("MEMOSTACK_ENV_FILE", envPath)

	var deletedIDs []string
	var lastPutPayload map[string]any
	var lastMovePayload map[string]any
	var restoredID string

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/notes/note_dup":
			_, _ = w.Write([]byte(`{"data":{"_id":"note_dup","title":"WaveLink swipe note","content":"Vuot sang trai 40%","tags":["wavelink"]}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/notes/note_cred":
			_, _ = w.Write([]byte(`{"data":{"_id":"note_cred","title":"wavelinkaudio.id.vn_credentials","content":"password=supersecret","tags":["secret"]}}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/notes/"):
			deletedIDs = append(deletedIDs, strings.TrimPrefix(r.URL.Path, "/api/notes/"))
			_, _ = w.Write([]byte(`{"success":true,"data":{"message":"Note deleted"}}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/api/notes/note_dup/restore":
			restoredID = "note_dup"
			_, _ = w.Write([]byte(`{"success":true,"data":{"_id":"note_dup","title":"WaveLink swipe note","content":"Vuot sang trai 40%"}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/notes/note_main":
			_ = json.NewDecoder(r.Body).Decode(&lastPutPayload)
			_, _ = w.Write([]byte(`{"success":true,"data":{"_id":"note_main","title":"Main","content":"Body","folderId":{"_id":"folder1","name":"WaveLink"},"color":"#fef3c7","isPinned":true,"isArchived":false}}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/api/notes/move":
			_ = json.NewDecoder(r.Body).Decode(&lastMovePayload)
			_, _ = w.Write([]byte(`{"success":true,"data":{"modifiedCount":2}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/folders":
			_, _ = w.Write([]byte(`{"success":true,"data":[{"_id":"folder1","name":"WaveLink","color":"#10b981","icon":"music","notesCount":4,"order":1}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/folders":
			_, _ = w.Write([]byte(`{"success":true,"data":{"_id":"folder2","name":"Work","color":"#4f46e5","icon":"briefcase"}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/folders/folder2":
			_, _ = w.Write([]byte(`{"success":true,"data":{"_id":"folder2","name":"Work Renamed","color":"#ef4444","icon":"folder"}}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/folders/folder2":
			_, _ = w.Write([]byte(`{"success":true,"data":{"message":"Folder deleted"}}`))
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

	// Normal note soft-delete works.
	delNote, _, err := client.DeleteNote(context.Background(), "main", "note_dup", false)
	if err != nil || delNote.ID != "note_dup" || len(deletedIDs) != 1 || deletedIDs[0] != "note_dup" {
		t.Fatalf("DeleteNote normal failed: err=%v note=%+v deleted=%v", err, delNote, deletedIDs)
	}

	// Sensitive credential note must be refused unless allowSensitive=true.
	if _, _, err := client.DeleteNote(context.Background(), "main", "note_cred", false); err == nil {
		t.Fatal("expected DeleteNote on sensitive note to fail without allowSensitive")
	}
	if _, _, err := client.DeleteNote(context.Background(), "main", "note_cred", true); err != nil {
		t.Fatalf("expected DeleteNote with allowSensitive=true to pass: %v", err)
	}

	// Restore works.
	restored, _, err := client.RestoreNote(context.Background(), "main", "note_dup")
	if err != nil || restoredID != "note_dup" || restored.ID != "note_dup" {
		t.Fatalf("RestoreNote failed: err=%v restoredID=%s note=%+v", err, restoredID, restored)
	}

	// Metadata update works.
	pinned := true
	archived := false
	upd, _, err := client.UpdateNoteWithOptions(context.Background(), "main", "note_main", MemoNoteWriteOptions{
		FolderID:   "folder1",
		Color:      "#fef3c7",
		IsPinned:   &pinned,
		IsArchived: &archived,
	})
	if err != nil || upd.FolderID != "folder1" || upd.Folder != "WaveLink" || upd.Color != "#fef3c7" || !upd.IsPinned {
		t.Fatalf("UpdateNoteWithOptions failed: err=%v note=%+v payload=%+v", err, upd, lastPutPayload)
	}

	// MoveNotesToFolder supports non-empty and empty (null) folderId.
	moved, _, err := client.MoveNotesToFolder(context.Background(), "main", []string{"note_main", "note_dup", "note_main"}, "folder1")
	if err != nil || moved != 2 || lastMovePayload["folderId"] != "folder1" {
		t.Fatalf("MoveNotesToFolder failed: err=%v moved=%d payload=%+v", err, moved, lastMovePayload)
	}
	if _, _, err := client.MoveNotesToFolder(context.Background(), "main", []string{"note_main"}, ""); err != nil || lastMovePayload["folderId"] != nil {
		t.Fatalf("MoveNotesToFolder clear failed: err=%v payload=%+v", err, lastMovePayload)
	}

	// Folder CRUD + color validation.
	folders, _, err := client.ListFolders(context.Background(), "main")
	if err != nil || len(folders) != 1 || folders[0].NotesCount != 4 {
		t.Fatalf("ListFolders failed: err=%v folders=%+v", err, folders)
	}
	if _, _, err := client.CreateFolder(context.Background(), "main", "BadColor", "red", ""); err == nil {
		t.Fatal("expected invalid folder hex color to fail")
	}
	createdF, _, err := client.CreateFolder(context.Background(), "main", "Work", "#4f46e5", "briefcase")
	if err != nil || createdF.ID != "folder2" {
		t.Fatalf("CreateFolder failed: err=%v folder=%+v", err, createdF)
	}
	updatedF, _, err := client.UpdateFolder(context.Background(), "main", "folder2", "Work Renamed", "#ef4444", "folder")
	if err != nil || updatedF.Name != "Work Renamed" {
		t.Fatalf("UpdateFolder failed: err=%v folder=%+v", err, updatedF)
	}
	if _, err := client.DeleteFolder(context.Background(), "main", "folder2"); err != nil {
		t.Fatalf("DeleteFolder failed: %v", err)
	}
}

func TestMemoClientUpdateContentSafetyAndFolderResolve(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("JWT_SECRET=test-jwt-secret-key\n"), 0o600); err != nil {
		t.Fatalf("write env: %v", err)
	}
	t.Setenv("MEMOSTACK_ENV_FILE", envPath)

	longBody := strings.Repeat("Dong noi dung quan trong ve he thong NodePilot. ", 12) // > 500 runes
	folderHexID := "65a1b2c3d4e5f6a7b8c9d0e1"
	postFolderCalls := 0
	putCalls := 0
	var lastPut map[string]any
	var lastMove map[string]any

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/notes/note_long":
			_, _ = w.Write([]byte(fmt.Sprintf(`{"data":{"_id":"note_long","title":"Tai lieu NodePilot","content":%q,"tags":["infra"]}}`, longBody)))
		case r.Method == http.MethodGet && r.URL.Path == "/api/notes/note_sec":
			_, _ = w.Write([]byte(`{"data":{"_id":"note_sec","title":"Prod Credentials","content":"API_KEY=sk-1234567890abcdef123456","tags":["secret"]}}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/notes"):
			_, _ = w.Write([]byte(fmt.Sprintf(`{"data":[{"_id":"note_long","title":"Tai lieu NodePilot","content":%q,"tags":["infra"]}]}`, longBody)))
		case r.Method == http.MethodPost && r.URL.Path == "/api/ai/search":
			_, _ = w.Write([]byte(`{"data":[{"_id":"note_long","title":"Tai lieu NodePilot","content_chunk":"Doan trich ngan tu vector DB"}]}`))
		case r.Method == http.MethodPut && (r.URL.Path == "/api/notes/note_long" || r.URL.Path == "/api/notes/note_sec"):
			putCalls++
			_ = json.NewDecoder(r.Body).Decode(&lastPut)
			id := strings.TrimPrefix(r.URL.Path, "/api/notes/")
			_, _ = w.Write([]byte(fmt.Sprintf(`{"data":{"_id":%q,"title":"Tai lieu NodePilot","content":%q,"folderId":%q}}`, id, longBody, folderHexID)))
		case r.Method == http.MethodPatch && r.URL.Path == "/api/notes/move":
			_ = json.NewDecoder(r.Body).Decode(&lastMove)
			_, _ = w.Write([]byte(`{"data":{"modifiedCount":1}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/folders":
			_, _ = w.Write([]byte(fmt.Sprintf(`{"data":[{"_id":%q,"name":"WaveLink","color":"#10b981"}]}`, folderHexID)))
		case r.Method == http.MethodPost && r.URL.Path == "/api/folders":
			postFolderCalls++
			http.Error(w, "should not duplicate existing folder", http.StatusBadRequest)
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

	listed, _, err := client.ListNotes(context.Background(), "main", "", "", 5)
	if err != nil || len(listed) != 1 || !listed[0].ContentTruncated || !strings.HasSuffix(listed[0].Content, "...") {
		t.Fatalf("expected truncated list preview flag, got err=%v notes=%+v", err, listed)
	}

	searched, _, err := client.SearchNotes(context.Background(), "main", "NodePilot", "semantic", 5)
	if err != nil || len(searched) != 1 || !searched[0].ContentTruncated {
		t.Fatalf("expected content_chunk semantic result to set ContentTruncated=true, got err=%v notes=%+v", err, searched)
	}

	// Copy-pasting truncated "..." preview into UpdateNote must be rejected without touching backend.
	if _, _, err := client.UpdateNote(context.Background(), "main", "note_long", "", listed[0].Content, nil); err == nil {
		t.Fatal("expected UpdateNote with '...' truncated preview to be blocked")
	}

	// Shrinking content by >40% without AllowShrink must be rejected.
	if _, _, err := client.UpdateNoteWithOptions(context.Background(), "main", "note_long", MemoNoteWriteOptions{
		Content: "Noi dung qua ngan xoa het du lieu cu.",
	}); err == nil {
		t.Fatal("expected >40% content shrink to be blocked when AllowShrink is false")
	}

	// Redacted placeholder must always be rejected.
	if _, _, err := client.UpdateNoteWithOptions(context.Background(), "main", "note_long", MemoNoteWriteOptions{
		Content:     "API_KEY: [ĐÃ ẨN - XEM TRÊN MEMOSTACK]",
		AllowShrink: true,
	}); err == nil {
		t.Fatal("expected redacted placeholder overwrite to be rejected")
	}

	// Secret-bearing note must refuse content overwrite even with AllowShrink=true.
	if _, _, err := client.UpdateNoteWithOptions(context.Background(), "main", "note_sec", MemoNoteWriteOptions{
		Content:     "replaced body",
		AllowShrink: true,
	}); err == nil {
		t.Fatal("expected secret note content overwrite to be rejected")
	}
	if putCalls != 0 {
		t.Fatalf("expected 0 PUT calls after guard rejections, got %d", putCalls)
	}

	// Metadata-only update (omitting Content) resolves folder name -> ObjectId and succeeds even on secret note.
	if _, _, err := client.UpdateNoteWithOptions(context.Background(), "main", "note_sec", MemoNoteWriteOptions{
		FolderID: "WaveLink",
	}); err != nil {
		t.Fatalf("expected metadata-only folder update on secret note to pass: %v", err)
	}
	if lastPut["folderId"] != folderHexID {
		t.Fatalf("expected folder name 'WaveLink' resolved to %s, got %v", folderHexID, lastPut["folderId"])
	}
	if _, hasContent := lastPut["content"]; hasContent {
		t.Fatalf("metadata-only update should not send content field: %+v", lastPut)
	}

	// AllowShrink=true permits intentional rewrite.
	if _, _, err := client.UpdateNoteWithOptions(context.Background(), "main", "note_long", MemoNoteWriteOptions{
		Content:     "Tóm tắt ngắn gọn mới có chủ đích.",
		AllowShrink: true,
	}); err != nil {
		t.Fatalf("expected AllowShrink=true to allow intentional shorten: %v", err)
	}

	// MoveNotesToFolder resolves folder name -> ObjectId.
	if moved, _, err := client.MoveNotesToFolder(context.Background(), "main", []string{"note_long"}, "wavelink"); err != nil || moved != 1 || lastMove["folderId"] != folderHexID {
		t.Fatalf("expected MoveNotesToFolder to resolve name to %s, err=%v moved=%d payload=%+v", folderHexID, err, moved, lastMove)
	}

	// CreateFolder deduplicates existing folder case-insensitively without POST.
	f, _, err := client.CreateFolder(context.Background(), "main", "wavelink", "", "")
	if err != nil || f.ID != folderHexID || postFolderCalls != 0 {
		t.Fatalf("expected CreateFolder to return existing folder without POST, err=%v f=%+v postCalls=%d", err, f, postFolderCalls)
	}
}

func TestMemoClientChunksAndMergeRedaction(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("JWT_SECRET=test-jwt-secret-key\n"), 0o600); err != nil {
		t.Fatalf("write env: %v", err)
	}
	t.Setenv("MEMOSTACK_ENV_FILE", envPath)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/notes/chunks":
			_, _ = w.Write([]byte(`{"data":{"chunks":[{"chunkType":"title_group","groupKey":"title:docker","label":"docker","chunkIndex":1,"capacity":10,"noteCount":2,"totalGroupNotes":2,"isFull":false,"isMergeCandidate":true,"items":[{"noteId":"n1","title":"Docker Setup v1","tags":["devops"],"contentLength":120,"preview":"PORT=8080\nAPI_KEY: sk-secretvalue1234567890"}]}]}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/notes/chunks/merge":
			_, _ = w.Write([]byte(`{"data":{"dryRun":true,"mergedTitle":"Docker Setup","mergedTags":["devops"],"mergedContentPreview":"API_KEY: sk-secretvalue1234567890"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	v, err := vault.Open(filepath.Join(dir, "vault"))
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}
	if err := v.UpsertMemoAccountLocalJWT("main", "owner@example.com", "6ae6b59a275ea1bd25f24a30", ts.URL, true); err != nil {
		t.Fatalf("UpsertMemoAccountLocalJWT: %v", err)
	}
	client := NewMemoClient(v)

	chunks, _, err := client.GetNoteChunks(context.Background(), "main", MemoChunkQuery{
		Type:                "title_group",
		OnlyMergeCandidates: true,
	})
	if err != nil || len(chunks) != 1 || !chunks[0].IsMergeCandidate {
		t.Fatalf("unexpected GetNoteChunks: chunks=%+v err=%v", chunks, err)
	}
	if !chunks[0].Items[0].HasSecrets || strings.Contains(chunks[0].Items[0].Preview, "sk-secretvalue1234567890") {
		t.Fatalf("expected secret masked in chunk item preview: %+v", chunks[0].Items[0])
	}

	mergeRes, _, err := client.MergeNoteChunk(context.Background(), "main", MemoMergeOptions{
		GroupKey: "title:docker",
		Type:     "title_group",
		DryRun:   true,
	})
	if err != nil {
		t.Fatalf("MergeNoteChunk failed: %v", err)
	}
	prev, _ := mergeRes["mergedContentPreview"].(string)
	if strings.Contains(prev, "sk-secretvalue1234567890") {
		t.Fatalf("expected secret masked in merge preview: %q", prev)
	}
}
