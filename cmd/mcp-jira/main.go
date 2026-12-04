package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/tranducanh3103/harness-agent/internal/mcpservers/jira"
	"github.com/tranducanh3103/harness-agent/internal/pkg/version"
)

func main() {
	showVersion := flag.Bool("version", false, "Print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Fprintf(os.Stderr, "mcp-jira %s (%s)\n", version.Version, version.GitCommit)
		return
	}

	// os.Stdout is reserved strictly for JSON-RPC 2.0 frames.
	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	baseURL := os.Getenv("JIRA_BASE_URL")
	email := os.Getenv("JIRA_EMAIL")
	token := os.Getenv("JIRA_API_TOKEN")
	if baseURL == "" || email == "" || token == "" {
		logger.Warn("jira credentials missing; tool calls will fail until JIRA_BASE_URL, JIRA_EMAIL, JIRA_API_TOKEN are set")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	client := jira.NewClient(baseURL, email, token, nil)
	srv := jira.NewServer(client, logger)
	if err := srv.ServeStdio(ctx); err != nil {
		logger.Error("mcp-jira stopped with error", "error", err)
		os.Exit(1)
	}
}
