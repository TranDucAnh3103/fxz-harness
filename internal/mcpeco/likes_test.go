package mcpeco

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/store"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

func TestLikesReconcile91(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	v, err := vault.Open(filepath.Join(dir, "vault"))
	if err != nil {
		t.Fatal(err)
	}
	const owner = "UC-test"
	if err = v.SaveYouTubeAccount(owner, vault.YouTubeOAuth{ClientID: "id", ClientSecret: "secret", RefreshToken: "rt"}); err != nil {
		t.Fatal(err)
	}
	key, err := st.WatchYouTubePlaylist(ctx, "LL", "test", "", owner)
	if err != nil {
		t.Fatal(err)
	}
	id := func(i int) string { return fmt.Sprintf("v%010d", i) }
	var seed []store.PlaylistChunkItem
	for i := 10; i <= 92; i++ {
		seed = append(seed, store.PlaylistChunkItem{VideoID: id(i), Title: id(i), URL: "https://www.youtube.com/watch?v=" + id(i)})
	}
	if _, err = st.AssignVideosToPlaylistChunks(ctx, key, seed, 10); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	bad := true
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		var rows []any
		switch r.URL.Path {
		case "/token":
			fmt.Fprint(w, `{"access_token":"test"}`)
			return
		case "/playlists":
			fmt.Fprint(w, `{"items":[{"contentDetails":{"itemCount":91}}]}`)
			return
		case "/playlistItems":
			for i := 1; i <= 8; i++ {
				rows = append(rows, map[string]any{"contentDetails": map[string]string{"videoId": id(i)}})
			}
		case "/videos":
			for i := 2; i <= 9; i++ {
				rows = append(rows, map[string]string{"id": id(i)})
			}
		case "/videos/getRating":
			ids := strings.Split(r.URL.Query().Get("id"), ",")
			if len(ids) > 50 || r.Header.Get("Authorization") != "Bearer test" {
				t.Error("bad rating request")
			}
			for _, k := range ids {
				rating := "like"
				if k == id(92) {
					rating = "none"
				}
				rows = append(rows, map[string]string{"videoId": k, "rating": rating})
			}
		case "/api/v1/auth/login":
			fmt.Fprint(w, `{"token":"wl"}`)
			return
		case "/api/v1/audios":
			if bad {
				fmt.Fprint(w, `{"error":"missing catalog"}`)
				return
			}
			for i := 1; i <= 90+posts; i++ {
				rows = append(rows, map[string]any{"id": i, "youtubeVideoId": id(i)})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": rows})
			return
		case "/api/v1/audios/import-youtube":
			var body struct{ URL string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			if !strings.HasSuffix(body.URL, id(91)) {
				t.Errorf("unexpected import %s", body.URL)
			}
			posts++
			fmt.Fprint(w, `{"data":{"audio":{"id":91},"duplicate":false}}`)
			return
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": rows})
	}))
	defer srv.Close()
	if err = v.SetWaveLinkAccount("user", "password", srv.URL); err != nil {
		t.Fatal(err)
	}
	a, b := youtubeAPIBaseURL, youtubeOAuthTokenURL
	defer func() { youtubeAPIBaseURL, youtubeOAuthTokenURL = a, b }()
	youtubeAPIBaseURL, youtubeOAuthTokenURL = srv.URL, srv.URL+"/token"
	for i := 0; i < 3; i++ {
		r, e := scanWatched(ctx, st, NewYouTubeClient(v), NewWaveLinkClient(v), key, 15, false, false)
		if e != nil || r.Counts[key].Available != 91 || !r.Counts[key].Complete {
			t.Fatalf("run %d: %v %+v", i, e, r.Counts)
		}
		mu.Lock()
		count := posts
		bad = false
		mu.Unlock()
		if i == 0 && (count != 0 || len(r.PlaylistErrors) == 0) || i > 0 && (count != 1 || r.AlreadyInWaveLink != 89+i || r.ImportedCount != 2-i) {
			t.Fatalf("run %d: %d posts, %d existing, %d new, %v", i, count, r.AlreadyInWaveLink, r.ImportedCount, r.PlaylistErrors)
		}
	}
}
func TestPartialLikesDoNotBackOff(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "cron.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for h := 6; h <= 10; h++ {
		called := false
		_, err = hourlySync(ctx, st, time.Date(2026, 12, 20, h, 0, 0, 0, time.FixedZone("ICT", 25200)), func() (SyncReport, error) {
			called = true
			return SyncReport{PlaylistsScanned: 1, CoverageWarnings: []string{"8/91"}}, nil
		})
		if err != nil || !called {
			t.Fatalf("hour %d: %v", h, err)
		}
	}
}
