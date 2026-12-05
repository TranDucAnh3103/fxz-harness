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

func TestWebhookOutboxRetryOnDiscordFailure(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "wh-outbox.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	var attempts atomic.Int32
	mockBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"- Tóm tắt outbox test"}}]}`))
		case "/discord-hook":
			if attempts.Add(1) == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`rate limited`))
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockBackend.Close()

	srv := NewServer(Config{
		GitHubSecret: "topsecret",
		Store:        st,
		LLMClient:    llm.NewClient(mockBackend.URL+"/v1", "k", "gpt-4o-mini", mockBackend.Client()),
		Notifier:     NewDiscordNotifier(mockBackend.URL+"/discord-hook", "", "", mockBackend.Client()),
	})
	srv.StartWorkers(ctx)
	defer srv.StopWorkers()

	payload := []byte(`{
		"action": "opened",
		"number": 99,
		"pull_request": {
			"title": "Outbox retry PR",
			"html_url": "https://github.com/tranducanh3103/harness-agent/pull/99",
			"user": {"login": "stephen"},
			"head": {"sha": "def5678"}
		},
		"repository": {"full_name": "tranducanh3103/harness-agent"}
	}`)

	req := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewReader(payload))
	req.Header.Set("X-GitHub-Event", "pull_request")
	req.Header.Set("X-GitHub-Delivery", "deliv-outbox-1")
	req.Header.Set("X-Hub-Signature-256", signGitHub("topsecret", payload))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", rec.Code)
	}

	// Wait until first Discord attempt fails and item enters outbox.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		due, err := st.ClaimDueOutbox(ctx, 5)
		if err == nil && len(due) == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	due, err := st.ClaimDueOutbox(ctx, 5)
	if err != nil || len(due) != 1 {
		t.Fatalf("expected 1 outbox item queued after Discord 429, got %d err=%v", len(due), err)
	}

	// Flush manually -> second attempt succeeds and clears outbox.
	srv.flushOutboxOnce(ctx)
	if attempts.Load() != 2 {
		t.Fatalf("expected 2 total Discord attempts after flush, got %d", attempts.Load())
	}
	dueAfter, err := st.ClaimDueOutbox(ctx, 5)
	if err != nil || len(dueAfter) != 0 {
		t.Fatalf("expected 0 pending outbox items after flush, got %d err=%v", len(dueAfter), err)
	}
}
