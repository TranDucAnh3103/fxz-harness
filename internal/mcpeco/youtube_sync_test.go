package mcpeco

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/store"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

func TestSyncYouTubePlaylistsDetailed_PaginationAndMiddleVideoReconciliation(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	st, err := store.Open(ctx, filepath.Join(tmp, "sync.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	v, err := vault.Open(filepath.Join(tmp, "vault"))
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}
	if err := v.SetYouTubeClient("cid", "csec"); err != nil {
		t.Fatalf("SetYouTubeClient: %v", err)
	}
	if err := v.SetYouTubeRefreshToken("rtok", "StephenYT"); err != nil {
		t.Fatalf("SetYouTubeRefreshToken: %v", err)
	}

	// Mock YouTube OAuth + paginated playlistItems (22 items across 2 pages).
	ytServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"yt-access-1"}`))
			return
		}
		if r.URL.Path == "/playlistItems" {
			pt := r.URL.Query().Get("pageToken")
			start := 1
			end := 15
			nextToken := "page2"
			if pt == "page2" {
				start = 16
				end = 22
				nextToken = ""
			}
			var items []map[string]any
			for i := start; i <= end; i++ {
				vid := fmt.Sprintf("vid-%02d", i)
				items = append(items, map[string]any{
					"snippet": map[string]any{
						"title":                  fmt.Sprintf("Track %02d", i),
						"videoOwnerChannelTitle": "Channel",
					},
					"contentDetails": map[string]any{
						"videoId": vid,
					},
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"nextPageToken": nextToken,
				"items":         items,
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer ytServer.Close()

	oldTokURL, oldAPIBase := youtubeOAuthTokenURL, youtubeAPIBaseURL
	youtubeOAuthTokenURL = ytServer.URL + "/token"
	youtubeAPIBaseURL = ytServer.URL
	defer func() {
		youtubeOAuthTokenURL = oldTokURL
		youtubeAPIBaseURL = oldAPIBase
	}()

	// Mock WaveLink server:
	// Videos 1..20 exist in WaveLink catalog.
	// Video 21 (the middle of 20,21,22) and Video 22 are MISSING from WaveLink,
	// even though Video 21 was erroneously recorded in local SQLite!
	var importedIDs []string
	var nextAudioID int64 = 100
	wlServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/auth/login":
			_, _ = w.Write([]byte(`{"token":"wl-jwt-1"}`))
		case "/api/v1/audios":
			var catalog []map[string]any
			for i := 1; i <= 20; i++ {
				catalog = append(catalog, map[string]any{
					"id":             i,
					"youtubeVideoId": fmt.Sprintf("vid-%02d", i),
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": catalog})
		case "/api/v1/audios/import-youtube":
			var req struct {
				URL string `json:"url"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			vid := strings.TrimPrefix(req.URL, "https://www.youtube.com/watch?v=")
			importedIDs = append(importedIDs, vid)
			nextAudioID++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"duplicate": false,
					"audio": map[string]any{
						"id":           nextAudioID,
						"title":        "Imported " + vid,
						"categoryName": "Tech",
						"tags":         []string{"sync"},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer wlServer.Close()

	if err := v.SetWaveLinkAccount("stephen", "pw", wlServer.URL); err != nil {
		t.Fatalf("SetWaveLinkAccount: %v", err)
	}
	pid, err := st.WatchPlaylist(ctx, "PLtest_sync_01", "My Playlist", "chan-1")
	if err != nil {
		t.Fatalf("WatchPlaylist: %v", err)
	}
	// Simulate stale local SQLite entry for middle video vid-21 (deleted/missing in WaveLink)
	if err := st.RecordImportedVideo(ctx, store.ImportedVideo{
		VideoID:         "vid-21",
		PlaylistID:      pid,
		Title:           "Track 21",
		WaveLinkAudioID: 9999,
		Status:          "imported",
	}); err != nil {
		t.Fatalf("seed stale SQLite record: %v", err)
	}

	oldSpacing := wavelinkImportSpacing
	wavelinkImportSpacing = 0
	defer func() { wavelinkImportSpacing = oldSpacing }()

	yt := NewYouTubeClient(v)
	wl := NewWaveLinkClient(v)
	report, err := SyncYouTubePlaylistsDetailed(ctx, st, yt, wl, "", 10)
	if err != nil {
		t.Fatalf("SyncYouTubePlaylistsDetailed failed: %v", err)
	}
	if !report.ReconciledWithWaveLink {
		t.Fatal("expected ReconciledWithWaveLink=true")
	}
	if report.TotalPlaylistItems != 22 {
		t.Fatalf("TotalPlaylistItems = %d, want 22", report.TotalPlaylistItems)
	}
	if report.AlreadyInWaveLink != 20 {
		t.Fatalf("AlreadyInWaveLink = %d, want 20", report.AlreadyInWaveLink)
	}
	if report.ImportedCount != 2 || len(importedIDs) != 2 {
		t.Fatalf("ImportedCount = %d (ids=%v), want 2 [vid-21, vid-22]", report.ImportedCount, importedIDs)
	}
	if importedIDs[0] != "vid-21" || importedIDs[1] != "vid-22" {
		t.Fatalf("importedIDs = %v, want [vid-21 vid-22]", importedIDs)
	}
}

func TestWaveLinkClient_RetryOn401And429(t *testing.T) {
	ctx := context.Background()
	v, err := vault.Open(filepath.Join(t.TempDir(), "vault"))
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}

	oldBackoff := wavelinkRateLimitBackoff
	wavelinkRateLimitBackoff = time.Millisecond
	defer func() { wavelinkRateLimitBackoff = oldBackoff }()

	var loginCount atomic.Int32
	var importCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/auth/login":
			n := loginCount.Add(1)
			_, _ = w.Write([]byte(fmt.Sprintf(`{"token":"tok-%d"}`, n)))
		case "/api/v1/audios/import-youtube":
			n := importCalls.Add(1)
			if n == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"expired"}`))
				return
			}
			if n == 2 {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"rate limit"}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":{"duplicate":false,"audio":{"id":55,"title":"Retried OK","tags":["ok"]}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	if err := v.SetWaveLinkAccount("stephen", "pw", srv.URL); err != nil {
		t.Fatalf("SetWaveLinkAccount: %v", err)
	}

	wl := NewWaveLinkClient(v)
	res, err := wl.ImportYouTube(ctx, "https://www.youtube.com/watch?v=abc123", 0, nil)
	if err != nil {
		t.Fatalf("ImportYouTube failed after 401+429 retries: %v", err)
	}
	if res.AudioID != 55 || res.Title != "Retried OK" {
		t.Fatalf("unexpected import result: %+v", res)
	}
	if loginCount.Load() != 2 || importCalls.Load() != 3 {
		t.Fatalf("expected 2 logins and 3 import calls, got logins=%d calls=%d", loginCount.Load(), importCalls.Load())
	}
}

func TestSyncYouTubePlaylistsDetailed_DuplicatesDoNotConsumeBudgetAndReportsPending(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(tmp, "dup.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	v, err := vault.Open(filepath.Join(tmp, "vault"))
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}

	atomServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/atom+xml")
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns:yt="http://www.youtube.com/xml/schemas/2015" xmlns="http://www.w3.org/2005/Atom">
  <title>Test Atom</title>
  <entry><yt:videoId>v1</yt:videoId><title>V1</title><author><name>A</name></author></entry>
  <entry><yt:videoId>v2</yt:videoId><title>V2</title><author><name>A</name></author></entry>
  <entry><yt:videoId>v3</yt:videoId><title>V3</title><author><name>A</name></author></entry>
  <entry><yt:videoId>v4</yt:videoId><title>V4</title><author><name>A</name></author></entry>
</feed>`))
	}))
	defer atomServer.Close()

	oldAtom := youtubeAtomBaseURL
	youtubeAtomBaseURL = atomServer.URL
	defer func() { youtubeAtomBaseURL = oldAtom }()

	wlServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/auth/login":
			_, _ = w.Write([]byte(`{"token":"wl-tok"}`))
		case "/api/v1/audios":
			_, _ = w.Write([]byte(`{"data":[]}`))
		case "/api/v1/audios/import-youtube":
			var req struct {
				URL string `json:"url"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if strings.HasSuffix(req.URL, "v1") {
				_, _ = w.Write([]byte(`{"data":{"duplicate":true,"audio":{"id":10,"title":"V1"}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":{"duplicate":false,"audio":{"id":11,"title":"Imported","tags":["t"]}}}`))
		}
	}))
	defer wlServer.Close()

	if err := v.SetWaveLinkAccount("stephen", "pw", wlServer.URL); err != nil {
		t.Fatalf("SetWaveLinkAccount: %v", err)
	}
	if _, err := st.WatchPlaylist(ctx, "PLatom01", "Test Atom", "chan-1"); err != nil {
		t.Fatalf("WatchPlaylist: %v", err)
	}

	oldSpacing := wavelinkImportSpacing
	wavelinkImportSpacing = 0
	defer func() { wavelinkImportSpacing = oldSpacing }()

	report, err := SyncYouTubePlaylistsDetailed(ctx, st, NewYouTubeClient(v), NewWaveLinkClient(v), "", 2)
	if err != nil {
		t.Fatalf("SyncYouTubePlaylistsDetailed: %v", err)
	}
	if report.DuplicateCount != 1 || report.ImportedCount != 2 || report.PendingRemaining != 1 {
		t.Fatalf("unexpected report counts: %+v", report)
	}
}
