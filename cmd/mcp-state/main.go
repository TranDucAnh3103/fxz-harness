package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/tranducanh3103/harness-agent/internal/mcpstate"
	"github.com/tranducanh3103/harness-agent/internal/pkg/version"
	"github.com/tranducanh3103/harness-agent/internal/store"
)

func main() {
	showVersion := flag.Bool("version", false, "Print version and exit")
	dbPath := flag.String("db", envOr("SQLITE_PATH", "/opt/harness-agent/data/webhook-bridge.db"), "SQLite database path")
	memoryDir := flag.String("memory-dir", envOr("FXZ_MEMORY_DIR", "/opt/harness-agent/data/picoclaw-workspace/memory"), "PicoClaw workspace memory directory")
	flag.Parse()
	if *showVersion {
		fmt.Fprintf(os.Stderr, "mcp-state %s (%s)\n", version.Version, version.GitCommit)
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

	syncer := mcpstate.NewMemorySyncer(*memoryDir)
	srv := mcpstate.NewServerWithSyncer(st, syncer, logger)
	if err := srv.ServeStdio(ctx); err != nil {
		logger.Error("mcp-state stopped with error", "error", err)
		os.Exit(1)
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
