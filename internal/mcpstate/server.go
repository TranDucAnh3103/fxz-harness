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
	RegisterToolsWithSyncer(srv, st, nil)
}

// RegisterToolsWithSyncer registers persistent SQLite state, watch-list, and adaptive memory MCP tools onto srv.
func RegisterToolsWithSyncer(srv *mcpproto.Server, st *store.Store, syncer *MemorySyncer) {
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

	srv.Register(mcpproto.Tool{
		Name:        "state_learn_memory",
		Description: "Autonomously learn or reinforce a durable fact/preference/habit/goal about Stephen (categories: work, study, tech, habit, goal, preference) and sync to workspace MEMORY.md.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"category", "key", "fact"},
			"properties": map[string]any{
				"category":   map[string]any{"type": "string", "description": "One of: work, study, tech, habit, goal, preference."},
				"key":        map[string]any{"type": "string", "description": "Stable snake_case identifier (e.g. jira_priority_style, current_backend_focus)."},
				"fact":       map[string]any{"type": "string", "description": "Concise single-line fact or rule learned directly from Stephen."},
				"confidence": map[string]any{"type": "integer", "description": "Confidence level 1-5 (default 3; use 4-5 for explicit preferences)."},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Category   string `json:"category"`
				Key        string `json:"key"`
				Fact       string `json:"fact"`
				Confidence int    `json:"confidence"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			mem, err := st.UpsertLearnedMemory(ctx, in.Category, in.Key, in.Fact, in.Confidence, "discord")
			if err != nil {
				return "", err
			}
			var syncErr string
			if syncer != nil {
				if err := syncer.SyncLongTerm(ctx, st); err != nil {
					syncErr = err.Error()
				}
			}
			return marshalJSON(map[string]any{
				"learned":       mem,
				"memory_synced": syncErr == "",
				"sync_error":    syncErr,
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "state_log_daily_observation",
		Description: "Log a concise daily observation (progress, blocker, decision, habit event) from today's chat and sync to today's daily memory note.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"category", "summary"},
			"properties": map[string]any{
				"category": map[string]any{"type": "string", "description": "One of: work, study, tech, habit, goal, preference."},
				"summary":  map[string]any{"type": "string", "description": "Concise single-line summary of what happened today."},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Category string `json:"category"`
				Summary  string `json:"summary"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			nowICT := time.Now().In(loc)
			obs, err := st.AddDailyObservation(ctx, nowICT.Format("2006-01-02"), in.Category, in.Summary)
			if err != nil {
				return "", err
			}
			var syncErr string
			if syncer != nil {
				if err := syncer.SyncDaily(ctx, st, nowICT); err != nil {
					syncErr = err.Error()
				}
			}
			return marshalJSON(map[string]any{
				"observation":   obs,
				"memory_synced": syncErr == "",
				"sync_error":    syncErr,
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "state_list_memories",
		Description: "List FXZ harness learned long-term memories and recent daily observations.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"category": map[string]any{"type": "string", "description": "Optional filter: work, study, tech, habit, goal, preference."},
				"days":     map[string]any{"type": "integer", "description": "Lookback days for daily observations (default 3)."},
				"limit":    map[string]any{"type": "integer", "description": "Max learned memories to return (default 25)."},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Category string `json:"category"`
				Days     int    `json:"days"`
				Limit    int    `json:"limit"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			if in.Days <= 0 || in.Days > 60 {
				in.Days = 3
			}
			if in.Limit <= 0 || in.Limit > 100 {
				in.Limit = 25
			}
			memories, err := st.ListLearnedMemories(ctx, in.Category, in.Limit)
			if err != nil {
				return "", err
			}
			since := time.Now().In(loc).AddDate(0, 0, -(in.Days - 1)).Format("2006-01-02")
			observations, err := st.ListDailyObservations(ctx, since, 30)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{
				"learned_count":      len(memories),
				"learned_memories":   memories,
				"since_date":         since,
				"observations_count": len(observations),
				"daily_observations": observations,
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "state_forget_memory",
		Description: "Delete an outdated or incorrect learned memory by its numeric ID and re-sync MEMORY.md.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"id"},
			"properties": map[string]any{
				"id": map[string]any{"type": "integer", "description": "Numeric ID of the learned memory to remove."},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				ID int64 `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			removed, err := st.DeleteLearnedMemory(ctx, in.ID)
			if err != nil {
				return "", err
			}
			var syncErr string
			if removed && syncer != nil {
				if err := syncer.SyncLongTerm(ctx, st); err != nil {
					syncErr = err.Error()
				}
			}
			return marshalJSON(map[string]any{
				"id":            in.ID,
				"removed":       removed,
				"memory_synced": syncErr == "",
				"sync_error":    syncErr,
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "state_get_reflection_context",
		Description: "Fetch recent daily observations, user notes, and learned memories for nightly consolidation (prunes observations older than 60 days).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"days": map[string]any{"type": "integer", "description": "Lookback days for daily observations (default 2)."},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Days int `json:"days"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			if in.Days <= 0 || in.Days > 30 {
				in.Days = 2
			}
			nowICT := time.Now().In(loc)
			cutoff := nowICT.AddDate(0, 0, -60).Format("2006-01-02")
			pruned, _ := st.PruneOldObservations(ctx, cutoff)

			since := nowICT.AddDate(0, 0, -(in.Days - 1)).Format("2006-01-02")
			observations, err := st.ListDailyObservations(ctx, since, 50)
			if err != nil {
				return "", err
			}
			memories, err := st.ListLearnedMemories(ctx, "", 40)
			if err != nil {
				return "", err
			}
			notes, err := st.SearchNotes(ctx, "")
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{
				"date_ict":            nowICT.Format("2006-01-02"),
				"pruned_observations": pruned,
				"daily_observations":  observations,
				"user_notes":          notes,
				"learned_memories":    memories,
			})
		},
	})
}

// NewServer constructs a configured SQLite State MCP stdio server without filesystem memory sync.
func NewServer(st *store.Store, logger *slog.Logger) *mcpproto.Server {
	return NewServerWithSyncer(st, nil, logger)
}

// NewServerWithSyncer constructs a configured SQLite State MCP stdio server with workspace memory sync.
func NewServerWithSyncer(st *store.Store, syncer *MemorySyncer, logger *slog.Logger) *mcpproto.Server {
	srv := mcpproto.NewServer("mcp-state", version.Version, logger)
	RegisterToolsWithSyncer(srv, st, syncer)
	return srv
}

func marshalJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("marshal state output: %w", err)
	}
	return string(b), nil
}
