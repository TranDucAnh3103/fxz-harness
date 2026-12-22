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
	preview, err := scanWatched(ctx, st, yt, nil, "", 10, true, true)
	if err != nil || preview.TotalPlaylistItems != 22 || len(preview.Counts) != 1 || preview.NewVideosAssigned != 0 || preview.ImportedCount != 0 {
		t.Fatalf("read-only count: %+v %v", preview, err)
	}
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

func TestSyncYouTubePlaylistsDetailed_Chunk10SkipAndGrowth(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	st, err := store.Open(ctx, filepath.Join(tmp, "chunk-sync.db"))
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

	var playlistSize atomic.Int32
	playlistSize.Store(8)

	ytServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/token":
			_, _ = w.Write([]byte(`{"access_token":"yt-access-chunk"}`))
		case "/playlistItems":
			n := int(playlistSize.Load())
			items := make([]map[string]any, 0, n)
			for i := 1; i <= n; i++ {
				vid := fmt.Sprintf("cv-%02d", i)
				items = append(items, map[string]any{
					"snippet": map[string]any{
						"title":                  fmt.Sprintf("Chunk Track %02d", i),
						"videoOwnerChannelTitle": "Channel",
					},
					"contentDetails": map[string]any{"videoId": vid},
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ytServer.Close()

	oldTokURL, oldAPIBase := youtubeOAuthTokenURL, youtubeAPIBaseURL
	youtubeOAuthTokenURL = ytServer.URL + "/token"
	youtubeAPIBaseURL = ytServer.URL
	defer func() {
		youtubeOAuthTokenURL = oldTokURL
		youtubeAPIBaseURL = oldAPIBase
	}()

	var catalogCalls atomic.Int32
	var importedOrder []string
	var nextAudioID int64 = 500
	wlServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/auth/login":
			_, _ = w.Write([]byte(`{"token":"wl-jwt-chunk"}`))
		case "/api/v1/audios":
			catalogCalls.Add(1)
			_, _ = w.Write([]byte(`{"data":[]}`))
		case "/api/v1/audios/import-youtube":
			var req struct {
				URL string `json:"url"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			vid := strings.TrimPrefix(req.URL, "https://www.youtube.com/watch?v=")
			importedOrder = append(importedOrder, vid)
			nextAudioID++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"duplicate": false,
					"audio": map[string]any{
						"id":    nextAudioID,
						"title": "Imported " + vid,
						"tags":  []string{"chunk"},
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
	pid, err := st.WatchPlaylist(ctx, "PLchunkSync01", "Chunked Playlist", "chan-1")
	if err != nil {
		t.Fatalf("WatchPlaylist: %v", err)
	}

	oldSpacing := wavelinkImportSpacing
	wavelinkImportSpacing = 0
	defer func() { wavelinkImportSpacing = oldSpacing }()

	yt := NewYouTubeClient(v)
	wl := NewWaveLinkClient(v)

	// Pass 1: 8 videos -> Chunk 1 has 8/10 synced, skip MUST remain false!
	rep1, err := SyncYouTubePlaylistsDetailed(ctx, st, yt, wl, pid, 20)
	if err != nil {
		t.Fatalf("pass 1 failed: %v", err)
	}
	if rep1.ImportedCount != 8 || rep1.SkippedChunks != 0 || rep1.SealedChunksThisRun != 0 {
		t.Fatalf("pass 1 unexpected report: %+v", rep1)
	}
	if chunks := rep1.ChunkSummaries[pid]; len(chunks) != 1 || chunks[0].VideoCount != 8 || chunks[0].Skip {
		t.Fatalf("pass 1 chunk summary unexpected: %+v", chunks)
	}

	// Pass 1b (no new videos): Chunk 1 stays active (<10), zero new imports and ZERO redundant WaveLink catalog fetch!
	prevCat := catalogCalls.Load()
	rep1b, err := SyncYouTubePlaylistsDetailed(ctx, st, yt, wl, pid, 20)
	if err != nil {
		t.Fatalf("pass 1b failed: %v", err)
	}
	if rep1b.ImportedCount != 0 || rep1b.AlreadyInWaveLink != 8 || catalogCalls.Load() != prevCat {
		t.Fatalf("pass 1b should skip WaveLink catalog lookup cleanly: cat=%d prev=%d rep=%+v", catalogCalls.Load(), prevCat, rep1b)
	}

	// Pass 2: Add 2 new videos (cv-09, cv-10) -> fill Chunk 1 -> 10/10 synced -> Chunk 1 seals (skip=true)!
	playlistSize.Store(10)
	importedOrder = nil
	rep2, err := SyncYouTubePlaylistsDetailed(ctx, st, yt, wl, pid, 20)
	if err != nil {
		t.Fatalf("pass 2 failed: %v", err)
	}
	if rep2.ImportedCount != 2 || rep2.SealedChunksThisRun != 1 || rep2.NewVideosAssigned != 2 {
		t.Fatalf("pass 2 unexpected report: %+v", rep2)
	}
	if chunks := rep2.ChunkSummaries[pid]; len(chunks) != 1 || chunks[0].VideoCount != 10 || chunks[0].SyncedCount != 10 || !chunks[0].Skip {
		t.Fatalf("pass 2 expected Chunk 1 sealed 10/10: %+v", chunks)
	}

	// Pass 3: Add 2 more videos (cv-11, cv-12) -> Chunk 1 is skipped (SkippedChunks=1), Chunk 2 holds 2/10 (skip=false).
	playlistSize.Store(12)
	importedOrder = nil
	rep3, err := SyncYouTubePlaylistsDetailed(ctx, st, yt, wl, pid, 20)
	if err != nil {
		t.Fatalf("pass 3 failed: %v", err)
	}
	if rep3.SkippedChunks != 1 || rep3.ActiveChunks != 1 || rep3.ImportedCount != 2 || len(importedOrder) != 2 {
		t.Fatalf("pass 3 unexpected report (importedOrder=%v): %+v", importedOrder, rep3)
	}
	if importedOrder[0] != "cv-11" || importedOrder[1] != "cv-12" {
		t.Fatalf("pass 3 importedOrder = %v, want [cv-11 cv-12]", importedOrder)
	}
	if chunks := rep3.ChunkSummaries[pid]; len(chunks) != 2 || !chunks[0].Skip || chunks[1].VideoCount != 2 || chunks[1].Skip {
		t.Fatalf("pass 3 chunk summaries unexpected: %+v", chunks)
	}
	// Removed videos remain in historical chunks. A force rescan can retry
	// only videos present in the latest successful source response.
	playlistSize.Store(7)
	importedOrder = nil
	rep4, err := SyncYouTubePlaylistsWithOptions(ctx, st, yt, wl, pid, 20, true)
	if err != nil || len(rep4.PlaylistErrors) != 0 || rep4.ImportedCount != 7 || len(importedOrder) != 7 {
		t.Fatalf("force rescan imported outside current source: imports=%v report=%+v err=%v", importedOrder, rep4, err)
	}
	for i, vid := range importedOrder {
		if vid != fmt.Sprintf("cv-%02d", i+1) {
			t.Fatalf("force rescan imported removed video %s (all imports: %v)", vid, importedOrder)
		}
	}
	playlistSize.Store(0)
	importedOrder = nil
	rep5, err := SyncYouTubePlaylistsWithOptions(ctx, st, yt, wl, pid, 20, true)
	if err != nil || len(rep5.PlaylistErrors) != 0 || rep5.ImportedCount != 0 || len(importedOrder) != 0 {
		t.Fatalf("empty source must not replay history: imports=%v report=%+v err=%v", importedOrder, rep5, err)
	}

}

func TestSyncYouTubePlaylistsRoutesLikedVideosByAccount(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	v, err := vault.Open(filepath.Join(dir, "vault"))
	if err != nil {
		t.Fatal(err)
	}

	keys := make(map[string]string)
	for _, id := range []string{"UC-account-a", "UC-account-b"} {
		auth := vault.YouTubeOAuth{ClientID: "client", ClientSecret: "secret", RefreshToken: id, AccountLabel: id}
		if err := v.SaveYouTubeAccount(id, auth); err != nil {
			t.Fatal(err)
		}
		key, err := st.WatchYouTubePlaylist(ctx, "LL", id, "", id)
		if err != nil {
			t.Fatal(err)
		}
		keys[id] = key
	}
	if keys["UC-account-a"] == keys["UC-account-b"] {
		t.Fatal("liked videos share a watch key")
	}

	requests := make(chan string, 2)
	ytServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if err := r.ParseForm(); err != nil {
				http.Error(w, "bad form", 400)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": r.Form.Get("refresh_token")})
		case "/playlistItems":
			if r.URL.Query().Get("playlistId") != "LL" {
				http.Error(w, "wrong playlist", 400)
				return
			}
			requests <- strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			_, _ = w.Write([]byte(`{"items":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ytServer.Close()
	oldTokenURL, oldAPIBase := youtubeOAuthTokenURL, youtubeAPIBaseURL
	youtubeOAuthTokenURL, youtubeAPIBaseURL = ytServer.URL+"/token", ytServer.URL
	defer func() { youtubeOAuthTokenURL, youtubeAPIBaseURL = oldTokenURL, oldAPIBase }()

	targetReport, targetErr := SyncYouTubePlaylistsDetailed(ctx, st, NewYouTubeClient(v), NewWaveLinkClient(v), keys["UC-account-b"], 10)
	if targetErr != nil || len(targetReport.PlaylistErrors) != 0 || targetReport.PlaylistsScanned != 1 || targetReport.FetchSources[keys["UC-account-b"]] != "oauth" {
		t.Fatalf("targeted sync report=%+v err=%v", targetReport, targetErr)
	}
	if len(requests) != 1 || <-requests != "UC-account-b" {
		t.Fatal("targeted sync must use only the selected OAuth account")
	}

	report, err := SyncYouTubePlaylistsDetailed(ctx, st, NewYouTubeClient(v), NewWaveLinkClient(v), "", 10)
	if err != nil || len(report.PlaylistErrors) != 0 {
		t.Fatalf("sync report=%+v err=%v", report, err)
	}
	seen := make(map[string]bool)
	for len(requests) > 0 {
		seen[<-requests] = true
	}
	for id, key := range keys {
		if !seen[id] || report.FetchSources[key] != "oauth" {
			t.Errorf("expected OAuth request for %s: accounts=%v sources=%v", id, seen, report.FetchSources)
		}
	}
}
