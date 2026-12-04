package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/llm"
	"github.com/tranducanh3103/harness-agent/internal/store"
)

func signGitHub(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestWebhookSignatureAndEndToEndFlow(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "wh.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	var discordSent atomic.Int32
	mockBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"- Tóm tắt PR test"}}]}`))
		case "/discord-hook":
			discordSent.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockBackend.Close()

	srv := NewServer(Config{
		GitHubSecret: "topsecret",
		GitLabToken:  "glsecret",
		Store:        st,
		LLMClient:    llm.NewClient(mockBackend.URL+"/v1", "k", "gpt-4o-mini", mockBackend.Client()),
		Notifier:     NewDiscordNotifier(mockBackend.URL+"/discord-hook", "", "", mockBackend.Client()),
	})
	srv.StartWorkers(ctx)
	defer srv.StopWorkers()

	handler := srv.Handler()
	payload := []byte(`{
		"action": "opened",
		"number": 42,
		"pull_request": {
			"title": "Add MCP pre-filter",
			"html_url": "https://github.com/tranducanh3103/harness-agent/pull/42",
			"user": {"login": "stephen"},
			"head": {"sha": "abc1234"}
		},
		"repository": {"full_name": "tranducanh3103/harness-agent"}
	}`)

	// 1. Invalid signature must return 401.
	reqBad := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewReader(payload))
	reqBad.Header.Set("X-GitHub-Event", "pull_request")
	reqBad.Header.Set("X-Hub-Signature-256", "sha256=deadbeef")
	recBad := httptest.NewRecorder()
	handler.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad signature, got %d", recBad.Code)
	}

	// 2. Valid signature must return 202 Accepted and push to Discord asynchronously.
	reqOK := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewReader(payload))
	reqOK.Header.Set("X-GitHub-Event", "pull_request")
	reqOK.Header.Set("X-GitHub-Delivery", "deliv-100")
	reqOK.Header.Set("X-Hub-Signature-256", signGitHub("topsecret", payload))
	recOK := httptest.NewRecorder()
	handler.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted, got %d (%s)", recOK.Code, recOK.Body.String())
	}

	// 3. Duplicate delivery must return 200 deduplicated.
	reqDup := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewReader(payload))
	reqDup.Header.Set("X-GitHub-Event", "pull_request")
	reqDup.Header.Set("X-GitHub-Delivery", "deliv-100")
	reqDup.Header.Set("X-Hub-Signature-256", signGitHub("topsecret", payload))
	recDup := httptest.NewRecorder()
	handler.ServeHTTP(recDup, reqDup)
	if recDup.Code != http.StatusOK || !strings.Contains(recDup.Body.String(), "deduplicated") {
		t.Fatalf("expected 200 deduplicated, got %d (%s)", recDup.Code, recDup.Body.String())
	}

	// Wait briefly for worker completion.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if discordSent.Load() == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if discordSent.Load() != 1 {
		t.Fatalf("expected 1 discord alert sent, got %d", discordSent.Load())
	}
}
