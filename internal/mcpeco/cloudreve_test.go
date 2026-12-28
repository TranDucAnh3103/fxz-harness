package mcpeco

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/vault"
)

func TestNormalizeCloudreveURI(t *testing.T) {
	cases := []struct {
		in      string
		wantP   string
		wantURI string
		wantErr bool
	}{
		{"", "/", "cloudreve://my", false},
		{"/", "/", "cloudreve://my", false},
		{"01-Tai-Lieu/Hoc-Tap", "/01-Tai-Lieu/Hoc-Tap", "cloudreve://my/01-Tai-Lieu/Hoc-Tap", false},
		{"cloudreve://my/02-Du-An/a.pdf", "/02-Du-An/a.pdf", "cloudreve://my/02-Du-An/a.pdf", false},
		{"/01-Tai-Lieu/../99-Rieng-Tu", "", "", true},
		{"https://evil.example/file", "", "", true},
	}
	for _, tc := range cases {
		p, uri, err := NormalizeCloudreveURI(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("NormalizeCloudreveURI(%q) expected error, got %q %q", tc.in, p, uri)
			}
			continue
		}
		if err != nil {
			t.Errorf("NormalizeCloudreveURI(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if p != tc.wantP || uri != tc.wantURI {
			t.Errorf("NormalizeCloudreveURI(%q) = (%q, %q), want (%q, %q)", tc.in, p, uri, tc.wantP, tc.wantURI)
		}
	}
}

func TestIsSensitiveCloudrevePath(t *testing.T) {
	if !IsSensitiveCloudrevePath("/99-Rieng-Tu/doc.pdf", "doc.pdf") {
		t.Fatal("expected /99-Rieng-Tu path to be sensitive")
	}
	if !IsSensitiveCloudrevePath("/01-Tai-Lieu/cccd-mat-truoc.jpg", "cccd-mat-truoc.jpg") {
		t.Fatal("expected cccd filename to be sensitive")
	}
	if IsSensitiveCloudrevePath("/01-Tai-Lieu/Hoc-Tap/notes.pdf", "notes.pdf") {
		t.Fatal("expected normal doc not to be sensitive")
	}
}

func TestCloudreveClientRefreshListUploadAndGuards(t *testing.T) {
	var refreshed atomic.Int32
	var receivedChunks atomic.Int32
	var receivedBytes atomic.Int64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/site/ping":
			_, _ = w.Write([]byte(`{"code":0,"data":"4.14.0","msg":""}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/session/token/refresh":
			refreshed.Add(1)
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in["refresh_token"] != "rt-1" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"code":401,"msg":"bad refresh"}`))
				return
			}
			exp := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"access_token":   "at-2",
					"refresh_token":  "rt-2",
					"access_expires": exp,
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/file":
			if r.Header.Get("Authorization") != "Bearer at-2" {
				_, _ = w.Write([]byte(`{"code":401,"msg":"expired"}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"files":[{"id":"f1","name":"report.pdf","type":0,"size":1024},{"id":"d1","name":"99-Rieng-Tu","type":1,"size":0}]}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v4/file/upload":
			_, _ = w.Write([]byte(`{"code":0,"data":{"session_id":"sess-1","chunk_size":5}}`))
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v4/file/upload/sess-1/"):
			n, _ := io.Copy(io.Discard, r.Body)
			receivedChunks.Add(1)
			receivedBytes.Add(n)
			_, _ = w.Write([]byte(`{"code":0,"data":null}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/file/create":
			_, _ = w.Write([]byte(`{"code":0,"data":{"id":"dir-1","name":"01-Tai-Lieu"}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v4/share":
			_, _ = w.Write([]byte(`{"code":0,"data":"https://api-cloudreve.stephen.id.vn/s/abc123"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":404,"msg":"not found"}`))
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	v, err := vault.Open(filepath.Join(dir, "vault"))
	if err != nil {
		t.Fatal(err)
	}
	if err := v.SetCloudreveAccount(vault.CloudreveAccount{
		Email:        "owner@example.com",
		BaseURL:      srv.URL,
		AccessToken:  "at-expired",
		RefreshToken: "rt-1",
	}); err != nil {
		t.Fatal(err)
	}

	c := NewCloudreveClient(v)
	ctx := context.Background()

	ver, err := c.Ping(ctx)
	if err != nil || ver != "4.14.0" {
		t.Fatalf("Ping = (%q, %v), want (4.14.0, nil)", ver, err)
	}

	listRes, err := c.ListDir(ctx, "/", 0, 20, "", "")
	if err != nil {
		t.Fatalf("ListDir error: %v", err)
	}
	if refreshed.Load() != 1 {
		t.Fatalf("expected 1 refresh, got %d", refreshed.Load())
	}
	if listRes.Count != 2 {
		t.Fatalf("expected 2 items, got %d", listRes.Count)
	}
	if !listRes.Items[1].Sensitive {
		t.Fatal("expected 99-Rieng-Tu to be flagged sensitive")
	}

	// Sensitive share & download URL must be blocked.
	if _, err := c.CreateShare(ctx, "/99-Rieng-Tu/secret.pdf", "", 3600, 0, ""); err == nil {
		t.Fatal("expected sensitive share to be rejected")
	}
	if _, _, err := c.GetDownloadURL(ctx, "/99-Rieng-Tu/secret.pdf", true); err == nil {
		t.Fatal("expected sensitive download URL to be rejected")
	}

	// Non-sensitive share works.
	link, err := c.CreateShare(ctx, "/01-Tai-Lieu/report.pdf", "pass12", 3600, 5, "test")
	if err != nil || !strings.Contains(link, "/s/abc123") {
		t.Fatalf("CreateShare = (%q, %v)", link, err)
	}

	// Streaming chunked upload over 12 bytes with chunk_size=5 -> 3 chunks.
	stageDir := filepath.Join(dir, "stage")
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FXZ_CLOUDREVE_STAGING_DIRS", stageDir)
	sampleFile := filepath.Join(stageDir, "hello.txt")
	if err := os.WriteFile(sampleFile, []byte("hello world!"), 0o600); err != nil {
		t.Fatal(err)
	}
	uploaded, err := c.UploadFromLocal(ctx, sampleFile, "/01-Tai-Lieu", "hello.txt")
	if err != nil {
		t.Fatalf("UploadFromLocal error: %v", err)
	}
	if uploaded.Size != 12 || receivedChunks.Load() != 3 || receivedBytes.Load() != 12 {
		t.Fatalf("unexpected chunked upload: size=%d chunks=%d bytes=%d", uploaded.Size, receivedChunks.Load(), receivedBytes.Load())
	}

	// Reject upload outside staging allowlist.
	outside := filepath.Join(dir, "outside.txt")
	_ = os.WriteFile(outside, []byte("nope"), 0o600)
	if _, err := c.UploadFromLocal(ctx, outside, "/01-Tai-Lieu", "outside.txt"); err == nil {
		t.Fatal("expected upload outside staging allowlist to fail")
	}
}
