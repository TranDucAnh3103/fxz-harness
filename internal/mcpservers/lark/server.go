package lark

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpproto"
	"github.com/tranducanh3103/harness-agent/internal/pkg/version"
)

// RegisterTools registers all Lark MCP tools onto srv.
func RegisterTools(srv *mcpproto.Server, client *Client) {
	srv.Register(mcpproto.Tool{
		Name:        "lark_get_schedule",
		Description: "Fetch Lark calendar events converted to Asia/Ho_Chi_Minh local time (max 14 days).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"start_date": map[string]any{
					"type":        "string",
					"description": "Start date YYYY-MM-DD (defaults to today in Asia/Ho_Chi_Minh).",
				},
				"end_date": map[string]any{
					"type":        "string",
					"description": "End date YYYY-MM-DD (defaults to start_date).",
				},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				StartDate string `json:"start_date"`
				EndDate   string `json:"end_date"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			today := time.Now().In(client.loc).Format("2006-01-02")
			if in.StartDate == "" {
				in.StartDate = today
			}
			if in.EndDate == "" {
				in.EndDate = in.StartDate
			}
			events, err := client.GetSchedule(ctx, in.StartDate, in.EndDate)
			if err != nil {
				return "", err
			}
			b, err := json.Marshal(map[string]any{
				"start_date": in.StartDate,
				"end_date":   in.EndDate,
				"events":     events,
			})
			if err != nil {
				return "", fmt.Errorf("marshal lark schedule: %w", err)
			}
			return string(b), nil
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "lark_list_tasks",
		Description: "List personal Lark tasks with pre-filtered fields and Asia/Ho_Chi_Minh due dates.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"completed": map[string]any{
					"type":        "boolean",
					"description": "Whether to return completed tasks (default: false).",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Max tasks to return (1-25, default: 20).",
				},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Completed bool `json:"completed"`
				Limit     int  `json:"limit"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			tasks, err := client.ListTasks(ctx, in.Completed, in.Limit)
			if err != nil {
				return "", err
			}
			b, err := json.Marshal(map[string]any{"tasks": tasks})
			if err != nil {
				return "", fmt.Errorf("marshal lark tasks: %w", err)
			}
			return string(b), nil
		},
	})
}

// NewServer constructs a configured Lark MCP stdio server.
func NewServer(client *Client, logger *slog.Logger) *mcpproto.Server {
	srv := mcpproto.NewServer("mcp-lark", version.Version, logger)
	RegisterTools(srv, client)
	return srv
}
