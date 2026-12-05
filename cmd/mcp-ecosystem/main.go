package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/tranducanh3103/harness-agent/internal/mcpeco"
	"github.com/tranducanh3103/harness-agent/internal/pkg/version"
	"github.com/tranducanh3103/harness-agent/internal/store"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

func main() {
	showVersion := flag.Bool("version", false, "Print version and exit")
	dbPath := flag.String("db", envOr("SQLITE_PATH", "/opt/harness-agent/data/webhook-bridge.db"), "SQLite database path")
	vaultDir := flag.String("vault-dir", envOr("FXZ_VAULT_DIR", "/opt/harness-agent/secrets"), "Encrypted vault directory")
	flag.Parse()
	if *showVersion {
		fmt.Fprintf(os.Stderr, "mcp-ecosystem %s (%s)\n", version.Version, version.GitCommit)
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

	v, err := vault.Open(*vaultDir)
	if err != nil {
		logger.Error("failed to open encrypted vault", "error", err)
		os.Exit(1)
	}

	srv := mcpeco.NewServer(st, v, logger)
	if err := srv.ServeStdio(ctx); err != nil {
		logger.Error("mcp-ecosystem stopped with error", "error", err)
		os.Exit(1)
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
