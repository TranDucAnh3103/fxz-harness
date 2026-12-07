package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpeco"
	"github.com/tranducanh3103/harness-agent/internal/mcpjarvis"
	"github.com/tranducanh3103/harness-agent/internal/mcpproto"
	"github.com/tranducanh3103/harness-agent/internal/mcpsec"
	"github.com/tranducanh3103/harness-agent/internal/mcpservers/gitsys"
	"github.com/tranducanh3103/harness-agent/internal/mcpservers/jira"
	"github.com/tranducanh3103/harness-agent/internal/mcpservers/lark"
	"github.com/tranducanh3103/harness-agent/internal/mcpstate"
	"github.com/tranducanh3103/harness-agent/internal/pkg/version"
	"github.com/tranducanh3103/harness-agent/internal/store"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

func main() {
	showVersion := flag.Bool("version", false, "Print version and exit")
	mode := flag.String("mode", envOr("FXZ_MCP_MODE", "extended"), "MCP server mode: git-sys | extended | all | state | ecosystem | jarvis | security | jira | lark")
	flag.Parse()

	if *showVersion {
		fmt.Printf("fxz-mcp %s (%s)\n", version.Version, version.GitCommit)
		return
	}

	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	m := strings.ToLower(strings.TrimSpace(*mode))
	srv := mcpproto.NewServer("fxz-mcp-"+m, version.Version, logger)

	needStore := m == "extended" || m == "all" || m == "state" || m == "ecosystem" || m == "jarvis" || m == "security"
	needVault := m == "extended" || m == "all" || m == "ecosystem" || m == "jarvis" || m == "security"

	var st *store.Store
	if needStore {
		dbPath := envOr("SQLITE_PATH", "/opt/harness-agent/data/webhook-bridge.db")
		var err error
		st, err = store.Open(ctx, dbPath)
		if err != nil {
			logger.Error("failed to open sqlite store", "path", dbPath, "error", err)
			os.Exit(1)
		}
		defer func() { _ = st.Close() }()
	}

	var v *vault.Vault
	if needVault {
		vaultDir := envOr("FXZ_VAULT_DIR", "/opt/harness-agent/secrets")
		var err error
		v, err = vault.Open(vaultDir)
		if err != nil {
			logger.Error("failed to open encrypted vault", "dir", vaultDir, "error", err)
			os.Exit(1)
		}
	}

	registerGitSys := func() {
		gitClient := gitsys.NewGitClient(os.Getenv("GITHUB_TOKEN"), os.Getenv("GITLAB_TOKEN"), nil)
		tunnelPaths := gitsys.ParseTunnelLogEnv(os.Getenv("TUNNEL_LOG_PATHS"))
		gitsys.RegisterTools(srv, gitClient, tunnelPaths)
	}

	registerJira := func() {
		baseURL := strings.TrimSpace(os.Getenv("JIRA_BASE_URL"))
		email := strings.TrimSpace(os.Getenv("JIRA_EMAIL"))
		token := strings.TrimSpace(os.Getenv("JIRA_API_TOKEN"))
		if baseURL == "" || email == "" || token == "" {
			logger.Warn("skipping jira tools: missing JIRA_BASE_URL/JIRA_EMAIL/JIRA_API_TOKEN")
			return
		}
		client := jira.NewClient(baseURL, email, token, nil)
		jira.RegisterTools(srv, client)
	}

	registerLark := func() {
		appID := strings.TrimSpace(os.Getenv("LARK_APP_ID"))
		appSecret := strings.TrimSpace(os.Getenv("LARK_APP_SECRET"))
		if appID == "" || appSecret == "" {
			logger.Warn("skipping lark tools: missing LARK_APP_ID/LARK_APP_SECRET")
			return
		}
		baseURL := envOr("LARK_BASE_URL", "https://open.larksuite.com")
		tokens := lark.NewTokenManager(baseURL, appID, appSecret, nil)
		client := lark.NewClient(baseURL, tokens, nil)
		client.ConfigureBitable(os.Getenv("LARK_WIKI_TOKEN"), os.Getenv("LARK_BITABLE_TABLE_ID"))
		lark.RegisterTools(srv, client)
	}

	registerState := func() {
		var syncer *mcpstate.MemorySyncer
		if memDir := strings.TrimSpace(os.Getenv("FXZ_MEMORY_DIR")); memDir != "" {
			syncer = mcpstate.NewMemorySyncer(memDir)
		}
		mcpstate.RegisterToolsWithSyncer(srv, st, syncer)
	}

	switch m {
	case "git-sys":
		registerGitSys()
	case "jira":
		registerJira()
	case "lark":
		registerLark()
	case "state":
		registerState()
	case "ecosystem":
		mcpeco.RegisterTools(srv, st, v, logger)
	case "jarvis":
		mcpjarvis.RegisterTools(srv, st, v, logger)
	case "security":
		mcpsec.RegisterTools(srv, st, v, logger)
	case "extended":
		gitsys.RegisterLocalGitTools(srv, gitsys.ParseGitLocalDirs(os.Getenv("FXZ_GIT_LOCAL_DIRS")))
		registerState()
		mcpeco.RegisterTools(srv, st, v, logger)
		mcpjarvis.RegisterTools(srv, st, v, logger)
		mcpsec.RegisterTools(srv, st, v, logger)
		registerJira()
		registerLark()
	case "all":
		registerGitSys()
		gitsys.RegisterLocalGitTools(srv, gitsys.ParseGitLocalDirs(os.Getenv("FXZ_GIT_LOCAL_DIRS")))
		registerState()
		mcpeco.RegisterTools(srv, st, v, logger)
		mcpjarvis.RegisterTools(srv, st, v, logger)
		mcpsec.RegisterTools(srv, st, v, logger)
		registerJira()
		registerLark()
	default:
		logger.Error("unknown fxz-mcp mode", "mode", m)
		os.Exit(2)
	}

	// Short-TTL bounded in-memory caching for expensive idempotent read-only tools.
	// Mutating tools automatically invalidate this cache on success.
	srv.SetReadCacheTTL("router_get_quota", 45*time.Second)
	srv.SetReadCacheTTL("sys_get_weather", 180*time.Second)
	srv.SetReadCacheTTL("lark_get_study_schedule", 120*time.Second)
	srv.SetReadCacheTTL("np_overview", 10*time.Second)
	srv.SetReadCacheTTL("sys_get_vitals", 5*time.Second)
	srv.SetReadCacheTTL("vps_system_snapshot", 5*time.Second)
	srv.SetReadCacheTTL("git_local_status", 5*time.Second)
	srv.SetReadCacheTTL("git_local_log", 15*time.Second)
	srv.SetReadCacheTTL("git_local_diff", 5*time.Second)
	srv.SetReadCacheTTL("sqlite_query_readonly", 5*time.Second)

	if err := srv.ServeStdio(ctx); err != nil && ctx.Err() == nil {
		logger.Error("fxz-mcp exited with error", "mode", m, "error", err)
		os.Exit(1)
	}
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
