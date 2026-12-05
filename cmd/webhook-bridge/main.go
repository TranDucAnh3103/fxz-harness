package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/llm"
	"github.com/tranducanh3103/harness-agent/internal/mcpservers/gitsys"
	"github.com/tranducanh3103/harness-agent/internal/pkg/version"
	"github.com/tranducanh3103/harness-agent/internal/store"
	"github.com/tranducanh3103/harness-agent/internal/webhook"
)

func main() {
	showVersion := flag.Bool("version", false, "Print version and exit")
	listenAddr := flag.String("listen", envOr("WEBHOOK_LISTEN_ADDR", "127.0.0.1:8090"), "HTTP listen address (loopback only)")
	dbPath := flag.String("db", envOr("SQLITE_PATH", "./tmp/webhook-bridge.db"), "SQLite database path")
	flag.Parse()

	if *showVersion {
		fmt.Printf("webhook-bridge %s (%s)\n", version.Version, version.GitCommit)
		return
	}

	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, *dbPath)
	if err != nil {
		logger.Error("failed to open sqlite store", "error", err)
		os.Exit(1)
	}
	defer func() { _ = st.Close() }()

	if recovered, recErr := st.RecoverStuckWebhooks(ctx); recErr != nil {
		logger.Warn("failed to recover stuck webhooks", "error", recErr)
	} else if recovered > 0 {
		logger.Info("recovered interrupted webhook records", "count", recovered)
	}

	gitClient := gitsys.NewGitClient(os.Getenv("GITHUB_TOKEN"), os.Getenv("GITLAB_TOKEN"), nil)
	llmClient := llm.NewClient(os.Getenv("LLM_BASE_URL"), os.Getenv("LLM_API_KEY"), os.Getenv("LLM_MODEL_FAST"), nil)
	notifier := webhook.NewDiscordNotifier(
		os.Getenv("DISCORD_PR_WEBHOOK_URL"),
		os.Getenv("DISCORD_BOT_TOKEN"),
		os.Getenv("DISCORD_NOTIFY_CHANNEL_ID"),
		nil,
	)

	whSrv := webhook.NewServer(webhook.Config{
		GitHubSecret: os.Getenv("GITHUB_WEBHOOK_SECRET"),
		GitLabToken:  os.Getenv("GITLAB_WEBHOOK_TOKEN"),
		Store:        st,
		GitClient:    gitClient,
		LLMClient:    llmClient,
		Notifier:     notifier,
		Logger:       logger,
	})
	workerCtx, workerCancel := context.WithCancel(context.Background())
	whSrv.StartWorkers(workerCtx)

	pollSec := 180
	if rawPoll := os.Getenv("PR_POLL_INTERVAL_SEC"); rawPoll != "" {
		if parsed, convErr := strconv.Atoi(rawPoll); convErr == nil && parsed >= 30 {
			pollSec = parsed
		}
	}
	whSrv.StartPRWatcher(workerCtx, time.Duration(pollSec)*time.Second)

	httpSrv := &http.Server{
		Addr:              *listenAddr,
		Handler:           whSrv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
	}

	go func() {
		logger.Info("webhook-bridge listening", "addr", *listenAddr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server failed", "error", err)
			stop()
		}
	}()

	<-ctx.Done()
	logger.Info("shutting down webhook-bridge")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)

	done := make(chan struct{})
	go func() {
		defer close(done)
		// Cancel flusher loop first, wait for any in-flight PR job up to drain timeout.
		whSrv.StopWorkers()
	}()
	// Give active workers up to 12s to finish before cancelling workerCtx.
	select {
	case <-done:
		workerCancel()
	case <-time.After(12 * time.Second):
		workerCancel()
		<-done
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
