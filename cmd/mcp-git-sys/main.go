package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/tranducanh3103/harness-agent/internal/mcpservers/gitsys"
	"github.com/tranducanh3103/harness-agent/internal/pkg/version"
)

func main() {
	showVersion := flag.Bool("version", false, "Print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Fprintf(os.Stderr, "mcp-git-sys %s (%s)\n", version.Version, version.GitCommit)
		return
	}

	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	gitClient := gitsys.NewGitClient(os.Getenv("GITHUB_TOKEN"), os.Getenv("GITLAB_TOKEN"), nil)
	tunnelPaths := gitsys.ParseTunnelLogEnv(os.Getenv("TUNNEL_LOG_PATHS"))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	srv := gitsys.NewServer(gitClient, tunnelPaths, logger)
	if err := srv.ServeStdio(ctx); err != nil {
		logger.Error("mcp-git-sys stopped with error", "error", err)
		os.Exit(1)
	}
}
