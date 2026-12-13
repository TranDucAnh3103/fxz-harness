package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/llm"
	"github.com/tranducanh3103/harness-agent/internal/mcpservers/gitsys"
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
	var llmCalls atomic.Int32
	var mu sync.Mutex
	var discordPayloads []string
	mockBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			llmCalls.Add(1)
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"should not be called"}}]}`))
		case "/discord-hook":
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			discordPayloads = append(discordPayloads, string(body))
			mu.Unlock()
			discordSent.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockBackend.Close()

	n := NewDiscordNotifier(mockBackend.URL+"/discord-hook", "", "", mockBackend.Client())
	n.SetOwnerUserID("833694103602331688")
	srv := NewServer(Config{
		GitHubSecret: "topsecret",
		GitLabToken:  "glsecret",
		Store:        st,
		LLMClient:    llm.NewClient(mockBackend.URL+"/v1", "k", "gpt-4o-mini", mockBackend.Client()),
		Notifier:     n,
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
			"base": {"ref": "main"},
			"head": {"sha": "abc1234", "ref": "feat/mcp-filter"}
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
	if llmCalls.Load() != 0 {
		t.Fatalf("expected 0 LLM calls in notification-only mode, got %d", llmCalls.Load())
	}
	mu.Lock()
	gotPayload := strings.Join(discordPayloads, "\n")
	mu.Unlock()
	for _, want := range []string{
		"PR mới PR #42",
		"tranducanh3103/harness-agent",
		"stephen",
		"feat/mcp-filter → main",
		"abc1234",
		"https://github.com/tranducanh3103/harness-agent/pull/42",
		`"users":["833694103602331688"]`,
	} {
		if !strings.Contains(gotPayload, want) {
			t.Fatalf("expected notification payload to contain %q, got: %s", want, gotPayload)
		}
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(gotPayload), &decoded); err != nil {
		t.Fatalf("unmarshal webhook discord payload: %v", err)
	}
	wantContent := "🔀 PR mới #42 (harness-agent): Add MCP pre-filter · stephen · <@833694103602331688>"
	if decoded["content"] != wantContent {
		t.Fatalf("expected content %q, got %v", wantContent, decoded["content"])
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

func TestEvaluateWatchedPRNotificationOnlyNoLLM(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "wh-watch.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	var llmCalls atomic.Int32
	var mu sync.Mutex
	var discordPayloads []string

	mockBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			llmCalls.Add(1)
			http.Error(w, "LLM must not be called for PR notifications", http.StatusInternalServerError)
		case "/discord-hook":
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			discordPayloads = append(discordPayloads, string(body))
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockBackend.Close()

	srv := NewServer(Config{
		Store:     st,
		LLMClient: llm.NewClient(mockBackend.URL+"/v1", "k", "gpt-4o-mini", mockBackend.Client()),
		Notifier:  NewDiscordNotifier(mockBackend.URL+"/discord-hook", "", "", mockBackend.Client()),
	})

	todayICT := "2026-12-05"
	limit := 2
	pr1 := gitsys.OpenPR{
		Number:     7,
		Title:      "Add adaptive memory sync",
		Author:     "TranDucAnh3103",
		BaseBranch: "main",
		HeadBranch: "feat/adaptive-memory",
		HeadSHA:    "1111111abcdef",
		URL:        "https://github.com/TranDucAnh3103/fxz-harness/pull/7",
	}
	srv.evaluateWatchedPR(ctx, "TranDucAnh3103/fxz-harness", pr1, todayICT, limit)

	pr2 := pr1
	pr2.HeadSHA = "2222222abcdef"
	srv.evaluateWatchedPR(ctx, "TranDucAnh3103/fxz-harness", pr2, todayICT, limit)

	pr3 := pr1
	pr3.HeadSHA = "3333333abcdef"
	srv.evaluateWatchedPR(ctx, "TranDucAnh3103/fxz-harness", pr3, todayICT, limit)

	if llmCalls.Load() != 0 {
		t.Fatalf("expected 0 LLM calls during PR watcher notifications, got %d", llmCalls.Load())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(discordPayloads) != 3 {
		t.Fatalf("expected 3 discord notifications (new PR, new commit, cap reached), got %d", len(discordPayloads))
	}
	if !strings.Contains(discordPayloads[0], "PR mới PR #7") || !strings.Contains(discordPayloads[0], "feat/adaptive-memory → main") {
		t.Fatalf("unexpected 1st notification payload: %s", discordPayloads[0])
	}
	if !strings.Contains(discordPayloads[1], "Commit mới PR #7") || !strings.Contains(discordPayloads[1], "2222222") {
		t.Fatalf("unexpected 2nd notification payload: %s", discordPayloads[1])
	}
	if !strings.Contains(discordPayloads[2], "Tạm dừng thông báo PR #7") {
		t.Fatalf("unexpected 3rd cap notification payload: %s", discordPayloads[2])
	}
}
