package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/llm"
	"github.com/tranducanh3103/harness-agent/internal/mcpservers/gitsys"
	"github.com/tranducanh3103/harness-agent/internal/pkg/version"
	"github.com/tranducanh3103/harness-agent/internal/store"
	"github.com/tranducanh3103/harness-agent/internal/vault"
	"github.com/tranducanh3103/harness-agent/internal/webhook"
)

func main() {
	showVersion := flag.Bool("version", false, "Print version and exit")
	listenAddr := flag.String("listen", envOr("WEBHOOK_LISTEN_ADDR", "127.0.0.1:8090"), "HTTP listen address (loopback only)")
	dbPath := flag.String("db", envOr("SQLITE_PATH", "./tmp/webhook-bridge.db"), "SQLite database path")
	vaultDir := flag.String("vault-dir", envOr("FXZ_VAULT_DIR", "/opt/harness-agent/secrets"), "Encrypted vault directory")
	announceVer := flag.String("announce-release", "", "Post release notes for tag version (e.g. v0.4.0) to #thong-bao and exit")
	notesFile := flag.String("notes-file", "", "Optional markdown/text release notes file for --announce-release")
	importBackupKey := flag.Bool("import-backup-key-stdin", false, "Read AGE-SECRET-KEY-1... from stdin, store AES-256-GCM encrypted in vault.enc, and exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("webhook-bridge %s (%s)\n", version.Version, version.GitCommit)
		return
	}

	if *importBackupKey {
		runImportBackupKeyStdin(*vaultDir)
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

	notifier := webhook.NewDiscordNotifier(
		os.Getenv("DISCORD_PR_WEBHOOK_URL"),
		os.Getenv("DISCORD_BOT_TOKEN"),
		os.Getenv("DISCORD_NOTIFY_CHANNEL_ID"),
		nil,
	)
	notifier.SetOwnerUserID(os.Getenv("DISCORD_OWNER_USER_ID"))

	if strings.TrimSpace(*announceVer) != "" {
		runReleaseAnnounce(ctx, st, notifier, strings.TrimSpace(*announceVer), strings.TrimSpace(*notesFile))
		return
	}

	v, err := vault.Open(*vaultDir)
	if err != nil {
		logger.Error("failed to open encrypted vault", "error", err)
		os.Exit(1)
	}

	if recovered, recErr := st.RecoverStuckWebhooks(ctx); recErr != nil {
		logger.Warn("failed to recover stuck webhooks", "error", recErr)
	} else if recovered > 0 {
		logger.Info("recovered interrupted webhook records", "count", recovered)
	}

	gitClient := gitsys.NewGitClient(os.Getenv("GITHUB_TOKEN"), os.Getenv("GITLAB_TOKEN"), nil)
	llmClient := llm.NewClient(os.Getenv("LLM_BASE_URL"), os.Getenv("LLM_API_KEY"), os.Getenv("LLM_MODEL_FAST"), nil)

	whSrv := webhook.NewServer(webhook.Config{
		GitHubSecret:  os.Getenv("GITHUB_WEBHOOK_SECRET"),
		GitLabToken:   os.Getenv("GITLAB_WEBHOOK_TOKEN"),
		InternalToken: os.Getenv("VAULT_INTERNAL_TOKEN"),
		Store:         st,
		Vault:         v,
		GitClient:     gitClient,
		LLMClient:     llmClient,
		Notifier:      notifier,
		Logger:        logger,
	})
	workerCtx, workerCancel := context.WithCancel(context.Background())
	whSrv.StartWorkers(workerCtx)

	pollSec := parseIntervalSec("PR_POLL_INTERVAL_SEC", 180, 30)
	whSrv.StartPRWatcher(workerCtx, time.Duration(pollSec)*time.Second)

	if strings.TrimSpace(os.Getenv("YT_POLL_INTERVAL_SEC")) != "0" {
		ytPollSec := parseIntervalSec("YT_POLL_INTERVAL_SEC", 300, 60)
		whSrv.StartYouTubeWatcher(workerCtx, time.Duration(ytPollSec)*time.Second, os.Getenv("DISCORD_WAVELINK_CHANNEL_ID"))
	} else {
		logger.Info("YouTube watcher disabled")
	}

	quotaPollSec := parseIntervalSec("QUOTA_POLL_INTERVAL_SEC", 300, 60)
	quotaCooldownSec := parseIntervalSec("QUOTA_ALERT_COOLDOWN_SEC", 14400, 300)
	whSrv.StartQuotaWatcherWithCooldown(
		workerCtx,
		time.Duration(quotaPollSec)*time.Second,
		time.Duration(quotaCooldownSec)*time.Second,
		os.Getenv("NINEROUTER_BASE_URL"),
		os.Getenv("NINEROUTER_ENV_FILE"),
		os.Getenv("DISCORD_ANNOUNCE_CHANNEL_ID"),
	)

	whSrv.StartBootReporter(workerCtx, os.Getenv("DISCORD_BOOT_CHANNEL_ID"))

	healthPollSec := parseIntervalSec("HEALTH_POLL_INTERVAL_SEC", 120, 30)
	healthCh := envOr("DISCORD_HEALTH_CHANNEL_ID", envOr("DISCORD_ANNOUNCE_CHANNEL_ID", os.Getenv("DISCORD_NOTIFY_CHANNEL_ID")))
	whSrv.StartHealthWatcher(workerCtx, time.Duration(healthPollSec)*time.Second, healthCh)

	artifactsDir := envOr("FXZ_ARTIFACTS_DIR", "/opt/harness-agent/data/picoclaw-workspace/.artifacts/mcp")
	whSrv.StartMaintenanceLoop(workerCtx, 30*time.Minute, artifactsDir)

	httpSrv := &http.Server{
		Addr:              *listenAddr,
		Handler:           whSrv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      150 * time.Second,
		IdleTimeout:       30 * time.Second,
	}

	go func() {
		logger.Info("webhook-bridge listening", "addr", *listenAddr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server failed", "error", err)
			stop()
		}
	}()

	var portalSrv *http.Server
	if portalAddr := strings.TrimSpace(os.Getenv("LINK_PORTAL_LISTEN_ADDR")); portalAddr != "" {
		portalSrv = &http.Server{
			Addr:              portalAddr,
			Handler:           whSrv.LinkPortalHandler(),
			ReadHeaderTimeout: 5 * time.Second,
			WriteTimeout:      15 * time.Second,
			IdleTimeout:       30 * time.Second,
		}
		go func() {
			for {
				if ctx.Err() != nil {
					return
				}
				ln, err := net.Listen("tcp", portalAddr)
				if err != nil {
					logger.Warn("link portal bind waiting; retrying", "addr", portalAddr, "error", err)
					select {
					case <-ctx.Done():
						return
					case <-time.After(3 * time.Second):
						continue
					}
				}
				logger.Info("link portal listening", "addr", portalAddr)
				if err := portalSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
					logger.Warn("link portal stopped; retrying", "addr", portalAddr, "error", err)
					select {
					case <-ctx.Done():
						return
					case <-time.After(3 * time.Second):
						continue
					}
				}
				return
			}
		}()
	}

	<-ctx.Done()
	logger.Info("shutting down webhook-bridge")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	if portalSrv != nil {
		_ = portalSrv.Shutdown(shutdownCtx)
	}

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

func parseIntervalSec(envKey string, fallback, minVal int) int {
	if raw := os.Getenv(envKey); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed >= minVal {
			return parsed
		}
	}
	return fallback
}

func runReleaseAnnounce(ctx context.Context, st *store.Store, notifier *webhook.DiscordNotifier, ver, notesFile string) {
	chID := strings.TrimSpace(os.Getenv("DISCORD_ANNOUNCE_CHANNEL_ID"))
	if chID == "" {
		fmt.Fprintln(os.Stderr, "DISCORD_ANNOUNCE_CHANNEL_ID is required")
		os.Exit(1)
	}
	body := fmt.Sprintf("Phiên bản mới **FXZ harness %s** đã được triển khai trên `homeserver310306`.", ver)
	if notesFile != "" {
		raw, err := os.ReadFile(notesFile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "read notes file %s: %v\n", notesFile, err)
			os.Exit(1)
		}
		if strings.TrimSpace(string(raw)) != "" {
			body = strings.TrimSpace(string(raw))
		}
	}
	claimed, err := st.TryClaimReleaseAnnouncement(ctx, ver)
	if err != nil {
		fmt.Fprintf(os.Stderr, "claim release %s: %v\n", ver, err)
		os.Exit(1)
	}
	if !claimed {
		fmt.Printf("Release %s was already announced.\n", ver)
		return
	}
	embed := webhook.DiscordEmbed{
		Title:               fmt.Sprintf("🚀 Cập nhật phiên bản %s", ver),
		Description:         body,
		Color:               0x5865F2,
		Footer:              &webhook.DiscordEmbedFooter{Text: "homeserver310306 · FXZ harness"},
		NotificationPreview: fmt.Sprintf("🚀 Phát hành FXZ harness %s trên homeserver310306", ver),
	}
	if err := notifier.SendEmbedToChannel(ctx, chID, embed); err != nil {
		fmt.Fprintf(os.Stderr, "send release announcement: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Announced release %s to channel %s\n", ver, chID)
}

func runImportBackupKeyStdin(vaultDir string) {
	if err := importBackupKeyFromReader(vaultDir, os.Stdin); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
	fmt.Println("Backup Age private key encrypted and stored in vault.enc")
}

func importBackupKeyFromReader(vaultDir string, r io.Reader) error {
	v, err := vault.Open(vaultDir)
	if err != nil {
		return fmt.Errorf("open vault %s: %w", vaultDir, err)
	}
	raw, err := io.ReadAll(io.LimitReader(r, 16*1024))
	if err != nil {
		return fmt.Errorf("read stdin: %w", err)
	}
	if err := v.SetBackupAgeKey(string(raw)); err != nil {
		return fmt.Errorf("store backup age key: %w", err)
	}
	return nil
}
