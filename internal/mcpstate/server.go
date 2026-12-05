package mcpstate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpproto"
	"github.com/tranducanh3103/harness-agent/internal/pkg/version"
	"github.com/tranducanh3103/harness-agent/internal/store"
)

// RegisterTools registers persistent SQLite state & watch-list MCP tools onto srv.
func RegisterTools(srv *mcpproto.Server, st *store.Store) {
	loc, err := time.LoadLocation("Asia/Ho_Chi_Minh")
	if err != nil {
		loc = time.FixedZone("ICT", 7*3600)
	}

	srv.Register(mcpproto.Tool{
		Name:        "state_watch_repo",
		Description: "Add a GitHub repository (URL or owner/repo) to the automatic PR watcher.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"repo"},
			"properties": map[string]any{
				"repo": map[string]any{"type": "string", "description": "GitHub repository URL or owner/repo."},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Repo string `json:"repo"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			norm, err := st.WatchRepo(ctx, in.Repo)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"status": "watching", "repo": norm})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "state_unwatch_repo",
		Description: "Remove a GitHub repository from the automatic PR watcher.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"repo"},
			"properties": map[string]any{
				"repo": map[string]any{"type": "string", "description": "GitHub repository URL or owner/repo."},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Repo string `json:"repo"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			norm, removed, err := st.UnwatchRepo(ctx, in.Repo)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"repo": norm, "removed": removed})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "state_watch_pr",
		Description: "Add a specific GitHub Pull Request to the automatic PR watcher.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"repo", "pr_number"},
			"properties": map[string]any{
				"repo":      map[string]any{"type": "string"},
				"pr_number": map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Repo     string `json:"repo"`
				PRNumber int    `json:"pr_number"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			norm, err := st.WatchPR(ctx, in.Repo, in.PRNumber)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"status": "watching", "repo": norm, "pr_number": in.PRNumber})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "state_unwatch_pr",
		Description: "Remove a specific GitHub Pull Request from the automatic PR watcher.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"repo", "pr_number"},
			"properties": map[string]any{
				"repo":      map[string]any{"type": "string"},
				"pr_number": map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Repo     string `json:"repo"`
				PRNumber int    `json:"pr_number"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			norm, removed, err := st.UnwatchPR(ctx, in.Repo, in.PRNumber)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"repo": norm, "pr_number": in.PRNumber, "removed": removed})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "state_list_watch",
		Description: "List all watched GitHub repos, watched PRs, daily review counts (today ICT), and configured daily limit.",
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		},
		Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
			repos, err := st.ListWatchedRepos(ctx)
			if err != nil {
				return "", err
			}
			prs, err := st.ListWatchedPRs(ctx)
			if err != nil {
				return "", err
			}
			limit, err := st.GetPRDailyLimit(ctx)
			if err != nil {
				return "", err
			}
			today := time.Now().In(loc).Format("2006-01-02")
			type prWithCount struct {
				Repo       string `json:"repo"`
				PRNumber   int    `json:"pr_number"`
				AddedAt    string `json:"added_at"`
				TodayCount int    `json:"today_count"`
			}
			enrichedPRs := make([]prWithCount, 0, len(prs))
			for _, p := range prs {
				cnt, _ := st.GetPRDailyReviewCount(ctx, p.Repo, p.PRNumber, today)
				enrichedPRs = append(enrichedPRs, prWithCount{
					Repo:       p.Repo,
					PRNumber:   p.PRNumber,
					AddedAt:    p.AddedAt,
					TodayCount: cnt,
				})
			}
			return marshalJSON(map[string]any{
				"date_ict":       today,
				"pr_daily_limit": limit,
				"watched_repos":  repos,
				"watched_prs":    enrichedPRs,
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "state_set_pr_daily_limit",
		Description: "Set the maximum automatic AI reviews per PR per day (1-20, default 5).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"limit"},
			"properties": map[string]any{
				"limit": map[string]any{"type": "integer", "description": "Daily cap per PR (1-20)."},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Limit int `json:"limit"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if err := st.SetPRDailyLimit(ctx, in.Limit); err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"pr_daily_limit": in.Limit})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "state_set_pref",
		Description: "Save a persistent preference key-value pair (e.g. weather_locations, github_username) in SQLite.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"key", "value"},
			"properties": map[string]any{
				"key":   map[string]any{"type": "string"},
				"value": map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Key   string `json:"key"`
				Value string `json:"value"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if err := st.SetKV(ctx, in.Key, in.Value); err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"saved": true, "key": in.Key, "value": in.Value})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "state_get_prefs",
		Description: "Read all persistent Harness preferences stored in SQLite.",
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		},
		Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
			prefs, err := st.GetAllKV(ctx)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"preferences": prefs})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "state_save_note",
		Description: "Save user information, study notes, or rules sent via Discord into persistent SQLite.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"title", "content"},
			"properties": map[string]any{
				"category": map[string]any{"type": "string", "description": "Category (e.g. study, repo, rule, general)."},
				"title":    map[string]any{"type": "string"},
				"content":  map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Category string `json:"category"`
				Title    string `json:"title"`
				Content  string `json:"content"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if in.Title == "" || in.Content == "" {
				return "", errors.New("title and content are required")
			}
			id, err := st.SaveNote(ctx, in.Category, in.Title, in.Content)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"saved": true, "id": id, "title": in.Title})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "state_search_notes",
		Description: "Search saved Discord notes and rules in SQLite (returns up to 15 latest matches).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{"type": "string", "description": "Optional keyword or category filter."},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Query string `json:"query"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			notes, err := st.SearchNotes(ctx, in.Query)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"count": len(notes), "notes": notes})
		},
	})
}

// NewServer constructs a configured SQLite State MCP stdio server.
func NewServer(st *store.Store, logger *slog.Logger) *mcpproto.Server {
	srv := mcpproto.NewServer("mcp-state", version.Version, logger)
	RegisterTools(srv, st)
	return srv
}

func marshalJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("marshal state output: %w", err)
	}
	return string(b), nil
}
