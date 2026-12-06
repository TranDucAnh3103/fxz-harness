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
		Description: "Fetch Lark calendar events (ICT, max 14d).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"start_date": map[string]any{
					"type":        "string",
					"description": "YYYY-MM-DD (default today ICT)",
				},
				"end_date": map[string]any{
					"type":        "string",
					"description": "YYYY-MM-DD",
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
		Description: "List personal Lark tasks (ICT due dates).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"completed": map[string]any{
					"type":        "boolean",
					"description": "Default false",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "1-25 (default 20)",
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

	srv.Register(mcpproto.Tool{
		Name:        "lark_list_bitable_tables",
		Description: "List Lark Wiki Bitable tables.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"wiki_token": map[string]any{
					"type":        "string",
					"description": "Wiki node token",
				},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				WikiToken string `json:"wiki_token"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			tables, err := client.ListBitableTables(ctx, in.WikiToken)
			if err != nil {
				return "", err
			}
			b, err := json.Marshal(map[string]any{"tables": tables})
			if err != nil {
				return "", fmt.Errorf("marshal lark bitable tables: %w", err)
			}
			return string(b), nil
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "lark_get_study_schedule",
		Description: "Fetch study schedule rows from Lark Bitable by date range (ICT).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"start_date": map[string]any{
					"type":        "string",
					"description": "YYYY-MM-DD (default today ICT)",
				},
				"end_date": map[string]any{
					"type":        "string",
					"description": "YYYY-MM-DD",
				},
				"table_id": map[string]any{
					"type":        "string",
					"description": "Bitable table_id",
				},
				"table_name": map[string]any{
					"type":        "string",
					"description": "Table name (e.g. Học kỳ IV)",
				},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				StartDate string `json:"start_date"`
				EndDate   string `json:"end_date"`
				TableID   string `json:"table_id"`
				TableName string `json:"table_name"`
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
			sessions, resolvedTable, err := client.GetStudySchedule(ctx, in.StartDate, in.EndDate, in.TableID, in.TableName)
			if err != nil {
				return "", err
			}
			b, err := json.Marshal(map[string]any{
				"start_date": in.StartDate,
				"end_date":   in.EndDate,
				"table_id":   resolvedTable,
				"count":      len(sessions),
				"sessions":   sessions,
			})
			if err != nil {
				return "", fmt.Errorf("marshal lark study schedule: %w", err)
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
