package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/tranducanh3103/harness-agent/internal/mcpservers/lark"
	"github.com/tranducanh3103/harness-agent/internal/pkg/version"
)

func main() {
	showVersion := flag.Bool("version", false, "Print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Fprintf(os.Stderr, "mcp-lark %s (%s)\n", version.Version, version.GitCommit)
		return
	}

	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	baseURL := os.Getenv("LARK_BASE_URL")
	appID := os.Getenv("LARK_APP_ID")
	appSecret := os.Getenv("LARK_APP_SECRET")
	calendarID := os.Getenv("LARK_CALENDAR_ID")
	if appID == "" || appSecret == "" {
		logger.Warn("lark credentials missing; tool calls will fail until LARK_APP_ID and LARK_APP_SECRET are set")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	tokens := lark.NewTokenManager(baseURL, appID, appSecret, nil)
	client := lark.NewClient(baseURL, calendarID, tokens, nil)
	client.ConfigureBitable(os.Getenv("LARK_WIKI_TOKEN"), os.Getenv("LARK_BITABLE_TABLE_ID"))
	srv := lark.NewServer(client, logger)
	if err := srv.ServeStdio(ctx); err != nil {
		logger.Error("mcp-lark stopped with error", "error", err)
		os.Exit(1)
	}
}
