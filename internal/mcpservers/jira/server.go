package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"

	"github.com/tranducanh3103/harness-agent/internal/mcpproto"
	"github.com/tranducanh3103/harness-agent/internal/pkg/version"
)

var issueKeyPattern = regexp.MustCompile(`^[A-Z0-9]+-\d+$`)

// RegisterTools wires all Jira MCP tools onto the provided mcpproto.Server.
func RegisterTools(srv *mcpproto.Server, client *Client) {
	srv.Register(mcpproto.Tool{
		Name:        "jira_get_my_issues",
		Description: "Fetch Jira issues assigned to the current user with bloated metadata stripped.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"status_category": map[string]any{
					"type":        "string",
					"enum":        []string{"todo", "in_progress", "active", "all"},
					"description": "Filter by Jira status category (default: active).",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Max issues to return (1-25, default 15).",
				},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				StatusCategory string `json:"status_category"`
				Limit          int    `json:"limit"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			jql := buildMyIssuesJQL(in.StatusCategory)
			res, err := client.SearchJQL(ctx, jql, in.Limit)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "jira_search_jql",
		Description: "Search Jira issues using a JQL query and return pre-filtered compact fields.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"jql"},
			"properties": map[string]any{
				"jql": map[string]any{
					"type":        "string",
					"description": "Valid Jira JQL expression.",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Max issues to return (1-25, default 10).",
				},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				JQL   string `json:"jql"`
				Limit int    `json:"limit"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if in.JQL == "" {
				return "", errors.New("jql is required")
			}
			if in.Limit <= 0 {
				in.Limit = 10
			}
			res, err := client.SearchJQL(ctx, in.JQL, in.Limit)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "jira_get_issue_detail",
		Description: "Fetch compact details, Markdown description, and up to 5 recent comments for a Jira key.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"issue_key"},
			"properties": map[string]any{
				"issue_key": map[string]any{
					"type":        "string",
					"description": "Jira issue key (e.g. PROJ-123).",
				},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				IssueKey string `json:"issue_key"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if !issueKeyPattern.MatchString(in.IssueKey) {
				return "", errors.New("invalid issue_key format (expected e.g. PROJ-123)")
			}
			res, err := client.GetIssueDetail(ctx, in.IssueKey)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})
}

// NewServer constructs a configured Jira MCP stdio server.
func NewServer(client *Client, logger *slog.Logger) *mcpproto.Server {
	srv := mcpproto.NewServer("mcp-jira", version.Version, logger)
	RegisterTools(srv, client)
	return srv
}

func buildMyIssuesJQL(category string) string {
	switch category {
	case "todo":
		return "assignee = currentUser() AND statusCategory = \"To Do\" ORDER BY priority DESC, updated DESC"
	case "in_progress":
		return "assignee = currentUser() AND statusCategory = \"In Progress\" ORDER BY priority DESC, updated DESC"
	case "all":
		return "assignee = currentUser() ORDER BY updated DESC"
	default:
		return "assignee = currentUser() AND statusCategory != Done ORDER BY priority DESC, updated DESC"
	}
}

func marshalJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("marshal jira output: %w", err)
	}
	return string(b), nil
}
