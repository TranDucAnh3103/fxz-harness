package gitsys

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/tranducanh3103/harness-agent/internal/mcpproto"
	"github.com/tranducanh3103/harness-agent/internal/pkg/version"
)

// RegisterTools registers Git PR and homeserver system vitals tools onto srv.
func RegisterTools(srv *mcpproto.Server, gitClient *GitClient, tunnelPaths map[string]string) {
	srv.Register(mcpproto.Tool{
		Name:        "git_get_pr_metadata",
		Description: "Fetch concise GitHub PR or GitLab MR metadata.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"provider", "repo", "pr_number"},
			"properties": map[string]any{
				"provider":  map[string]any{"type": "string", "enum": []string{"github", "gitlab"}},
				"repo":      map[string]any{"type": "string", "description": "owner/repo or GitLab project path"},
				"pr_number": map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Provider string `json:"provider"`
				Repo     string `json:"repo"`
				PRNumber int    `json:"pr_number"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if in.Repo == "" || in.PRNumber <= 0 {
				return "", errors.New("repo and positive pr_number are required")
			}
			meta, err := gitClient.GetPRMetadata(ctx, in.Provider, in.Repo, in.PRNumber)
			if err != nil {
				return "", err
			}
			return marshalJSON(meta)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "git_get_pr_diff",
		Description: "Fetch PR/MR unified diff with lockfiles, minified assets, and binaries stripped and size capped.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"provider", "repo", "pr_number"},
			"properties": map[string]any{
				"provider":  map[string]any{"type": "string", "enum": []string{"github", "gitlab"}},
				"repo":      map[string]any{"type": "string"},
				"pr_number": map[string]any{"type": "integer"},
				"max_bytes": map[string]any{"type": "integer", "description": "Optional diff byte budget (default 12000)"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Provider string `json:"provider"`
				Repo     string `json:"repo"`
				PRNumber int    `json:"pr_number"`
				MaxBytes int    `json:"max_bytes"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if in.Repo == "" || in.PRNumber <= 0 {
				return "", errors.New("repo and positive pr_number are required")
			}
			diff, err := gitClient.GetPRDiff(ctx, in.Provider, in.Repo, in.PRNumber, in.MaxBytes)
			if err != nil {
				return "", err
			}
			return marshalJSON(diff)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "sys_get_vitals",
		Description: "Read homeserver310306 CPU load, RAM/Swap, disk usage, systemd services, and Docker container statuses.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"include_services": map[string]any{"type": "boolean"},
				"include_docker":   map[string]any{"type": "boolean"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			in := struct {
				IncludeServices bool `json:"include_services"`
				IncludeDocker   bool `json:"include_docker"`
			}{IncludeServices: true, IncludeDocker: true}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			vitals, err := ReadSystemVitals(ctx, in.IncludeServices, in.IncludeDocker)
			if err != nil {
				return "", err
			}
			return marshalJSON(vitals)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "sys_get_tunnel_urls",
		Description: "Read current Cloudflare Quick Tunnel URLs from homeserver310306 tunnel log files.",
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		},
		Handler: func(_ context.Context, _ json.RawMessage) (string, error) {
			return marshalJSON(ReadTunnelURLs(tunnelPaths))
		},
	})

	weatherClient := NewWeatherClient(nil)
	srv.Register(mcpproto.Tool{
		Name:        "sys_get_weather",
		Description: "Fetch free Open-Meteo weather forecast (Asia/Ho_Chi_Minh). Defaults to Thủ Đức and Quận 1, TP.HCM.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"locations": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Optional list of cities/districts (defaults to Thủ Đức & Quận 1, TP.HCM).",
				},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Locations []string `json:"locations"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			rep, err := weatherClient.FetchWeather(ctx, in.Locations)
			if err != nil {
				return "", err
			}
			return marshalJSON(rep)
		},
	})
}

// NewServer constructs a configured Git & System Vitals MCP stdio server.
func NewServer(gitClient *GitClient, tunnelPaths map[string]string, logger *slog.Logger) *mcpproto.Server {
	srv := mcpproto.NewServer("mcp-git-sys", version.Version, logger)
	RegisterTools(srv, gitClient, tunnelPaths)
	return srv
}

func marshalJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("marshal gitsys output: %w", err)
	}
	return string(b), nil
}
