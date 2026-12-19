package mcpeco

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/tranducanh3103/harness-agent/internal/vault"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestPlaylistCoverage(t *testing.T) {
	for _, tc := range []struct {
		id                         string
		first, second, want, total int
		partial                    bool
	}{{"LL", 7, 7, 7, 83, true}, {"LL", 7, 83, 83, 83, false}, {"PLabc", 83, 0, 83, 83, false}, {"PLabc", 7, 0, 7, 83, true}, {"LL", 7, 5051, 5051, 5051, false}, {"PLlarge", 5051, 0, 5051, 5051, false}} {
		t.Run(fmt.Sprint(tc), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				n := tc.first
				switch r.URL.Path {
				case "/token":
					fmt.Fprint(w, `{"access_token":"test"}`)
					return
				case "/playlists":
					fmt.Fprintf(w, `{"items":[{"contentDetails":{"itemCount":%d}}]}`, tc.total)
					return
				case "/videos":
					if tc.id != "LL" || q.Get("myRating") != "like" {
						t.Error("wrong account source")
					}
					n = tc.second
				case "/playlistItems":
				default:
					http.NotFound(w, r)
					return
				}
				start, _ := strconv.Atoi(q.Get("pageToken"))
				next := ""
				if n > start+50 {
					n = start + 50
					next = strconv.Itoa(n)
				}
				items := []any{}
				for i := start; i < n; i++ {
					id := fmt.Sprint(i)
					it := map[string]any{"id": id}
					if r.URL.Path == "/playlistItems" {
						it["contentDetails"] = map[string]string{"videoId": id}
					}
					items = append(items, it)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "nextPageToken": next})
			}))
			defer srv.Close()
			a, b := youtubeAPIBaseURL, youtubeOAuthTokenURL
			defer func() { youtubeAPIBaseURL, youtubeOAuthTokenURL = a, b }()
			youtubeAPIBaseURL, youtubeOAuthTokenURL = srv.URL, srv.URL+"/token"
			v, e := vault.Open(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			if e = v.SetYouTubeClient("c", "s"); e != nil {
				t.Fatal(e)
			}
			if e = v.SetYouTubeRefreshToken("r", "u"); e != nil {
				t.Fatal(e)
			}
			x, e := NewYouTubeClient(v).FetchPlaylistItemsDetailed(context.Background(), tc.id, 0)
			if e != nil || len(x.Items) != tc.want || strings.Contains(x.coverageWarning(), "7/83") != tc.partial || (!tc.partial && x.coverageWarning() != "") {
				t.Fatal(e, len(x.Items), x.coverageWarning())
			}
		})
	}
}

func TestPlaylistRepeatedToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"nextPageToken":"loop","items":[]}`)
	}))
	defer srv.Close()
	old := youtubeAPIBaseURL
	defer func() { youtubeAPIBaseURL = old }()
	youtubeAPIBaseURL = srv.URL
	rows := 0
	_, _, cut, err := NewYouTubeClient(nil).fetchPlaylistItemsOAuth(context.Background(), "token", "PL", 0, &rows, false)
	if err != nil || !cut {
		t.Fatal("repeated token must mark incomplete", err)
	}
}
