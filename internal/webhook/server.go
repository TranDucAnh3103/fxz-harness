package webhook

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/llm"
	"github.com/tranducanh3103/harness-agent/internal/mcpservers/gitsys"
	"github.com/tranducanh3103/harness-agent/internal/pkg/version"
	"github.com/tranducanh3103/harness-agent/internal/store"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

const (
	maxWebhookBodyBytes = 1 << 20 // 1 MiB
	queueCapacity       = 32
	workerCount         = 2
	outboxFlushInterval = 15 * time.Second
)

// Server hosts GitHub/GitLab webhook endpoints and local /healthz + /metrics.
type Server struct {
	githubSecret  string
	gitlabToken   string
	internalToken string
	store         *store.Store
	vault         *vault.Vault
	gitClient     *gitsys.GitClient
	llmClient     *llm.Client
	notifier      *DiscordNotifier
	logger        *slog.Logger
	startedAt     time.Time
	linkPortal    *LinkPortal

	jobs        chan PREvent
	stopFlusher chan struct{}
	wg          sync.WaitGroup
	closeOnce   sync.Once

	receivedCount atomic.Uint64
	dedupedCount  atomic.Uint64
	failedCount   atomic.Uint64
}

// Config configures the webhook HTTP server.
type Config struct {
	GitHubSecret  string
	GitLabToken   string
	InternalToken string
	Store         *store.Store
	Vault         *vault.Vault
	GitClient     *gitsys.GitClient
	LLMClient     *llm.Client
	Notifier      *DiscordNotifier
	Logger        *slog.Logger
}

// NewServer creates a webhook server with a bounded 2-worker processing pool.
func NewServer(cfg Config) *Server {
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	s := &Server{
		githubSecret:  cfg.GitHubSecret,
		gitlabToken:   cfg.GitLabToken,
		internalToken: cfg.InternalToken,
		store:         cfg.Store,
		vault:         cfg.Vault,
		gitClient:     cfg.GitClient,
		llmClient:     cfg.LLMClient,
		notifier:      cfg.Notifier,
		logger:        cfg.Logger,
		startedAt:     time.Now(),
		jobs:          make(chan PREvent, queueCapacity),
		stopFlusher:   make(chan struct{}),
	}
	s.linkPortal = NewLinkPortal(s)
	return s
}

// LinkPortalHandler returns the HTTP handler for the one-time Tailscale link portal.
func (s *Server) LinkPortalHandler() http.Handler {
	return s.linkPortal.Handler()
}

// StartWorkers launches bounded background workers and the outbox retry flusher.
func (s *Server) StartWorkers(ctx context.Context) {
	for i := 0; i < workerCount; i++ {
		s.wg.Add(1)
		go func(workerID int) {
			defer s.wg.Done()
			for job := range s.jobs {
				s.processJob(ctx, workerID, job)
			}
		}(i + 1)
	}

	if s.store != nil && s.notifier != nil {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.runOutboxFlusher(ctx)
		}()
	}
}

// StopWorkers closes the job queue and waits for in-flight workers and the outbox flusher to finish.
func (s *Server) StopWorkers() {
	s.closeOnce.Do(func() {
		close(s.jobs)
		close(s.stopFlusher)
	})
	s.wg.Wait()
}

// Handler returns the stdlib http.ServeMux routing table.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /webhooks/github", s.handleGitHub)
	mux.HandleFunc("POST /webhooks/gitlab", s.handleGitLab)
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /metrics", s.handleMetrics)
	s.registerVaultRoutes(mux)
	return mux
}

func (s *Server) handleGitHub(w http.ResponseWriter, r *http.Request) {
	body, ok := s.readLimitedBody(w, r)
	if !ok {
		return
	}
	if !VerifyGitHubSignature(s.githubSecret, body, r.Header.Get("X-Hub-Signature-256")) {
		http.Error(w, "invalid signature", http.StatusUnauthorized)
		return
	}

	deliveryID := r.Header.Get("X-GitHub-Delivery")
	if deliveryID == "" {
		deliveryID = fmt.Sprintf("gh-%d", time.Now().UnixNano())
	}
	ev, interested, err := ParseGitHubPR(body, r.Header.Get("X-GitHub-Event"), deliveryID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !interested {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ignored"}`))
		return
	}
	s.enqueueEvent(w, r, ev)
}

func (s *Server) handleGitLab(w http.ResponseWriter, r *http.Request) {
	if !VerifyGitLabToken(s.gitlabToken, r.Header.Get("X-Gitlab-Token")) {
		http.Error(w, "invalid token", http.StatusUnauthorized)
		return
	}
	body, ok := s.readLimitedBody(w, r)
	if !ok {
		return
	}

	deliveryID := r.Header.Get("X-Gitlab-Event-UUID")
	if deliveryID == "" {
		deliveryID = fmt.Sprintf("gl-%d", time.Now().UnixNano())
	}
	ev, interested, err := ParseGitLabMR(body, r.Header.Get("X-Gitlab-Event"), deliveryID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !interested {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ignored"}`))
		return
	}
	s.enqueueEvent(w, r, ev)
}

func (s *Server) readLimitedBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxWebhookBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "payload too large or unreadable", http.StatusRequestEntityTooLarge)
		return nil, false
	}
	return body, true
}

func (s *Server) enqueueEvent(w http.ResponseWriter, r *http.Request, ev PREvent) {
	s.receivedCount.Add(1)

	claimed, err := s.store.TryClaimWebhook(r.Context(), ev.Provider, ev.DeliveryID, ev.DedupKey(), ev.Action, ev.Repo, ev.PRNumber)
	if err != nil {
		s.logger.Error("dedup check failed", "error", err)
		http.Error(w, "internal store error", http.StatusInternalServerError)
		return
	}
	if !claimed {
		s.dedupedCount.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"deduplicated"}`))
		return
	}

	select {
	case s.jobs <- ev:
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"status":"accepted"}`))
	default:
		_ = s.store.UpdateWebhookStatus(r.Context(), ev.Provider, ev.DeliveryID, "failed", "queue full")
		http.Error(w, "worker queue full", http.StatusServiceUnavailable)
	}
}

func (s *Server) processJob(ctx context.Context, workerID int, ev PREvent) {
	jobCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	_ = s.store.UpdateWebhookStatus(jobCtx, ev.Provider, ev.DeliveryID, "processing", "")

	var metaSummary strings.Builder
	fmt.Fprintf(&metaSummary, "Repo: %s | PR #%d (%s)\nTitle: %s\nAuthor: %s\nURL: %s\n",
		ev.Repo, ev.PRNumber, ev.Action, ev.Title, ev.Author, ev.URL)

	diffText := ""
	if s.gitClient != nil {
		diff, err := s.gitClient.GetPRDiff(jobCtx, ev.Provider, ev.Repo, ev.PRNumber, 12000)
		if err != nil {
			s.logger.Warn("fetch pr diff failed, falling back to metadata only", "worker", workerID, "error", err)
		} else {
			fmt.Fprintf(&metaSummary, "Included files: %s\n", strings.Join(diff.FilesIncluded, ", "))
			if len(diff.OmittedFiles) > 0 {
				fmt.Fprintf(&metaSummary, "Omitted files: %s\n", strings.Join(diff.OmittedFiles, ", "))
			}
			diffText = diff.DiffText
		}
	}

	summary := "*(Không kết nối được 9Router — hiển thị thông báo thô)*"
	if s.llmClient != nil {
		aiText, err := s.llmClient.SummarizePR(jobCtx, metaSummary.String(), diffText)
		if err != nil {
			s.logger.Warn("9router summarize failed, sending raw alert", "worker", workerID, "error", err)
		} else {
			summary = aiText
		}
	}

	msg := fmt.Sprintf("**[FXZ harness] PR #%d — `%s`**\n- **Tiêu đề:** %s (`%s` | `%s`)\n- **Link:** %s\n\n%s",
		ev.PRNumber, ev.Repo, ev.Title, ev.Author, ev.Action, ev.URL, summary)

	if s.notifier != nil {
		if err := s.notifier.SendAlert(jobCtx, msg); err != nil {
			s.failedCount.Add(1)
			s.logger.Error("discord push failed; queuing in outbox", "worker", workerID, "error", err)
			if s.store != nil {
				sourceRef := fmt.Sprintf("%s:%s#%d", ev.Provider, ev.Repo, ev.PRNumber)
				if _, outErr := s.store.EnqueueOutbox(jobCtx, "default", msg, sourceRef); outErr != nil {
					s.logger.Error("failed to enqueue outbox", "worker", workerID, "error", outErr)
					_ = s.store.UpdateWebhookStatus(jobCtx, ev.Provider, ev.DeliveryID, "failed", err.Error())
					return
				}
				_ = s.store.UpdateWebhookStatus(jobCtx, ev.Provider, ev.DeliveryID, "failed", "queued in outbox: "+err.Error())
				return
			}
			_ = s.store.UpdateWebhookStatus(jobCtx, ev.Provider, ev.DeliveryID, "failed", err.Error())
			return
		}
	}

	_ = s.store.UpdateWebhookStatus(jobCtx, ev.Provider, ev.DeliveryID, "completed", "")
}

func (s *Server) runOutboxFlusher(ctx context.Context) {
	ticker := time.NewTicker(outboxFlushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stopFlusher:
			return
		case <-ticker.C:
			s.flushOutboxOnce(ctx)
		}
	}
}

func (s *Server) flushOutboxOnce(ctx context.Context) {
	flushCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	items, err := s.store.ClaimDueOutbox(flushCtx, 5)
	if err != nil {
		s.logger.Warn("claim outbox failed", "error", err)
		return
	}
	for _, it := range items {
		if err := s.notifier.SendAlert(flushCtx, it.PayloadText); err != nil {
			backoff := outboxBackoff(it.Attempts)
			if mErr := s.store.MarkOutboxRetryOrDead(flushCtx, it.ID, err.Error(), backoff); mErr != nil {
				s.logger.Error("mark outbox retry failed", "id", it.ID, "error", mErr)
			}
			continue
		}
		if err := s.store.MarkOutboxSent(flushCtx, it.ID); err != nil {
			s.logger.Error("mark outbox sent failed", "id", it.ID, "error", err)
		}
	}
}

func outboxBackoff(attempts int) time.Duration {
	switch attempts {
	case 0:
		return 15 * time.Second
	case 1:
		return 45 * time.Second
	case 2:
		return 135 * time.Second
	default:
		return 300 * time.Second
	}
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	sqliteOK := s.store.Ping(r.Context()) == nil
	status := http.StatusOK
	label := "ok"
	if !sqliteOK {
		status = http.StatusServiceUnavailable
		label = "degraded"
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":     label,
		"version":    version.Version,
		"uptime_sec": int64(time.Since(s.startedAt).Seconds()),
		"sqlite_ok":  sqliteOK,
	})
}

func (s *Server) handleMetrics(w http.ResponseWriter, _ *http.Request) {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"go_goroutines":           runtime.NumGoroutine(),
		"go_heap_alloc_mb":        float64(ms.HeapAlloc) / (1024 * 1024),
		"go_sys_mb":               float64(ms.Sys) / (1024 * 1024),
		"webhooks_received_total": s.receivedCount.Load(),
		"webhooks_deduped_total":  s.dedupedCount.Load(),
		"webhooks_failed_total":   s.failedCount.Load(),
		"webhook_queue_depth":     len(s.jobs),
	})
}
