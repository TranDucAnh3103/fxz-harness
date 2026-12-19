package mcpeco

import (
	"context"
	"fmt"
	"github.com/tranducanh3103/harness-agent/internal/vault"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestWatchTrial(t *testing.T) {
	for _, initial := range []string{"none", "like", "dislike"} {
		t.Run(initial, func(t *testing.T) {
			writes := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/channels":
					fmt.Fprint(w, `{"items":[{"id":"owner"}]}`)
				case "/videos/getRating":
					state := initial
					if writes > 0 {
						state = "like"
					}
					fmt.Fprintf(w, `{"items":[{"videoId":"abcdefghijk","rating":"%s"}]}`, state)
				case "/videos/rate":
					if r.Method != "POST" || r.URL.Query().Get("rating") != "like" || r.URL.Query().Get("id") != "abcdefghijk" {
						t.Error("invalid rate")
					}
					writes++
					w.WriteHeader(204)
				case "/playlistItems":
					fmt.Fprint(w, `{"items":[{"id":"item"}]}`)
				default:
					t.Error(r.URL.Path)
				}
			}))
			defer srv.Close()
			old := youtubeAPIBaseURL
			youtubeAPIBaseURL = srv.URL
			defer func() { youtubeAPIBaseURL = old }()
			c := NewYouTubeClient(nil).WithAccount(&vault.YouTubeOAuth{})
			c.cachedTok = "test"
			c.tokExpiry = time.Now().Add(time.Hour)
			if _, err := c.TrySingleLike(context.Background(), "wrong", "abcdefghijk"); err == nil || writes > 0 {
				t.Fatal("channel check")
			}
			if _, err := c.TrySingleLike(context.Background(), "owner", "abcdefghijk"); err != nil {
				t.Fatal(err)
			}
			if initial == "none" && writes != 1 || initial != "none" && writes != 0 {
				t.Fatal(writes)
			}
		})
	}
}
