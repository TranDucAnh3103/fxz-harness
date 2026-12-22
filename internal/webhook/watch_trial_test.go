package webhook

import (
	"github.com/tranducanh3103/harness-agent/internal/vault"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestWatchScopeIsolation(t *testing.T) {
	lp := &LinkPortal{}
	for _, a := range []*vault.YouTubeOAuth{nil, {}, nil} {
		e, _, _, _, err := lp.createGoogleOAuthSession("client", "", "", "", false, true, a)
		if err != nil {
			t.Fatal(err)
		}
		for _, raw := range []string{e.AuthURL, e.ForceConsentURL} {
			u, _ := url.Parse(raw)
			q := u.Query()
			if q.Get("access_type") != "offline" {
				t.Fatal("offline")
			}
			if a != nil {
				if q.Get("scope") != youtubeWatchScope || q.Get("include_granted_scopes") != "" || !strings.Contains(q.Get("prompt"), "consent") {
					t.Fatal("watch")
				}
			} else if !strings.Contains(q.Get("scope"), "youtube.readonly") || strings.Contains(q.Get("scope"), "force-ssl") {
				t.Fatal("google-connect")
			}
		}
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/", strings.NewReader("sid="+e.SessionID+"&video=abcdefghijk"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		lp.handleWatchLike(w, req)
		if w.Code != 403 {
			t.Fatal(w.Code)
		}
	}
}
