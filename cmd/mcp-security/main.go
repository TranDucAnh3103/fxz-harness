package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/tranducanh3103/harness-agent/internal/mcpsec"
	"github.com/tranducanh3103/harness-agent/internal/store"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	var st *store.Store
	if dbPath := strings.TrimSpace(os.Getenv("SQLITE_PATH")); dbPath != "" {
		s, err := store.Open(ctx, dbPath)
		if err != nil {
			logger.Warn("failed to open sqlite for security audit", "error", err)
		} else {
			st = s
			defer func() { _ = st.Close() }()
		}
	}

	var v *vault.Vault
	if vaultDir := strings.TrimSpace(os.Getenv("FXZ_VAULT_DIR")); vaultDir != "" {
		vv, err := vault.Open(vaultDir)
		if err != nil {
			logger.Warn("failed to open vault for mcp-security", "error", err)
		} else {
			v = vv
		}
	}

	srv := mcpsec.NewServer(st, v, logger)
	if err := srv.ServeStdio(ctx); err != nil {
		logger.Error("mcp-security exited with error", "error", err)
		os.Exit(1)
	}
}
