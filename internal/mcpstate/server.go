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
		Description: "Watch GitHub repo for PR notices.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"repo"},
			"properties": map[string]any{
				"repo": map[string]any{"type": "string", "description": "owner/repo or URL"},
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
		Description: "Unwatch GitHub repo.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"repo"},
			"properties": map[string]any{
				"repo": map[string]any{"type": "string", "description": "owner/repo or URL"},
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
		Description: "Watch GitHub PR.",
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
		Description: "Unwatch GitHub PR.",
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
		Description: "List watched GitHub repos, PRs, daily counts & limit.",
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
		Description: "Set PR daily notification cap (1-20, default 5).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"limit"},
			"properties": map[string]any{
				"limit": map[string]any{"type": "integer", "description": "1-20"},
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
		Description: "Save SQLite KV preference.",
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
		Description: "Read SQLite KV preferences.",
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
		Description: "Save study/user note in SQLite.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"title", "content"},
			"properties": map[string]any{
				"category": map[string]any{"type": "string", "description": "study|repo|rule|general"},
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
		Description: "Search SQLite notes (max 15).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{"type": "string", "description": "Keyword/category"},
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
		Description: "Learn/update Stephen fact/preference/habit/goal; sync MEMORY.md.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"category", "key", "fact"},
			"properties": map[string]any{
				"category":   map[string]any{"type": "string", "description": "work|study|tech|habit|goal|preference"},
				"key":        map[string]any{"type": "string", "description": "snake_case key"},
				"fact":       map[string]any{"type": "string", "description": "Single-line fact"},
				"confidence": map[string]any{"type": "integer", "description": "1-5 (default 3)"},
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
				"memory_synced": syncer != nil && syncErr == "",
				"sync_error":    syncErr,
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "state_log_daily_observation",
		Description: "Log concise daily observation to SQLite & daily memory note.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"category", "summary"},
			"properties": map[string]any{
				"category": map[string]any{"type": "string", "description": "work|study|tech|habit|goal|preference"},
				"summary":  map[string]any{"type": "string", "description": "Single-line summary"},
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
				"memory_synced": syncer != nil && syncErr == "",
				"sync_error":    syncErr,
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "state_list_memories",
		Description: "List learned long-term memories and daily observations.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"category": map[string]any{"type": "string", "description": "work|study|tech|habit|goal|preference"},
				"days":     map[string]any{"type": "integer", "description": "Default 3"},
				"limit":    map[string]any{"type": "integer", "description": "Default 25"},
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
			if in.Limit <= 0 || in.Limit > 50 {
				in.Limit = 25
			}
			memories, err := st.ListLearnedMemories(ctx, in.Category, in.Limit)
			if err != nil {
				return "", err
			}
			since := time.Now().In(loc).AddDate(0, 0, -(in.Days - 1)).Format("2006-01-02")
			observations, err := st.ListDailyObservations(ctx, since, 15)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{
				"learned_count":      len(memories),
				"learned_memories":   compactMemories(memories),
				"since_date":         since,
				"observations_count": len(observations),
				"daily_observations": compactObservations(observations),
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "state_forget_memory",
		Description: "Delete learned memory by ID and sync MEMORY.md.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"id"},
			"properties": map[string]any{
				"id": map[string]any{"type": "integer", "description": "Memory ID"},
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
				"memory_synced": syncer != nil && syncErr == "",
				"sync_error":    syncErr,
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "state_get_reflection_context",
		Description: "Fetch observations, notes, memories for reflection (prunes >60d).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"days": map[string]any{"type": "integer", "description": "Default 2"},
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
			observations, err := st.ListDailyObservations(ctx, since, 20)
			if err != nil {
				return "", err
			}
			memories, err := st.ListLearnedMemories(ctx, "", 25)
			if err != nil {
				return "", err
			}
			notes, err := st.SearchNotes(ctx, "")
			if err != nil {
				return "", err
			}
			if len(notes) > 10 {
				notes = notes[:10]
			}
			return marshalJSON(map[string]any{
				"date_ict":            nowICT.Format("2006-01-02"),
				"pruned_observations": pruned,
				"daily_observations":  compactObservations(observations),
				"user_notes":          notes,
				"learned_memories":    compactMemories(memories),
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "state_set_fact",
		Description: "Save/update invariant fact (fixed port, path, service, URL); syncs FACTS.md. Never store secrets.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"key", "value"},
			"properties": map[string]any{
				"category": map[string]any{"type": "string", "description": "ports|host|paths|services|containers|urls|infra"},
				"key":      map[string]any{"type": "string", "description": "snake_case key"},
				"value":    map[string]any{"type": "string", "description": "Invariant value"},
				"note":     map[string]any{"type": "string", "description": "Optional context"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Category string `json:"category"`
				Key      string `json:"key"`
				Value    string `json:"value"`
				Note     string `json:"note"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			fact, err := st.UpsertStaticFact(ctx, in.Category, in.Key, in.Value, in.Note)
			if err != nil {
				return "", err
			}
			var syncErr string
			if syncer != nil {
				if err := syncer.SyncStaticFacts(ctx, st); err != nil {
					syncErr = err.Error()
				}
			}
			return marshalJSON(map[string]any{
				"fact":         fact,
				"facts_synced": syncer != nil && syncErr == "",
				"sync_error":   syncErr,
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "state_get_facts",
		Description: "Query saved static facts (ports, paths, services, URLs) from SQLite.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"category": map[string]any{"type": "string", "description": "Optional category filter"},
				"query":    map[string]any{"type": "string", "description": "Optional substring query"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Category string `json:"category"`
				Query    string `json:"query"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			facts, err := st.ListStaticFacts(ctx, in.Category, in.Query)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"count": len(facts), "facts": facts})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "state_delete_fact",
		Description: "Delete obsolete static fact and sync FACTS.md.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"key"},
			"properties": map[string]any{
				"key": map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Key string `json:"key"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			removed, err := st.DeleteStaticFact(ctx, in.Key)
			if err != nil {
				return "", err
			}
			var syncErr string
			if removed && syncer != nil {
				if err := syncer.SyncStaticFacts(ctx, st); err != nil {
					syncErr = err.Error()
				}
			}
			return marshalJSON(map[string]any{
				"key":          in.Key,
				"removed":      removed,
				"facts_synced": syncer != nil && syncErr == "",
				"sync_error":   syncErr,
			})
		},
	})

	RegisterSQLiteReadOnlyTool(srv, nil)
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

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

func compactMemories(in []store.LearnedMemory) []map[string]any {
	out := make([]map[string]any, 0, len(in))
	for _, m := range in {
		out = append(out, map[string]any{
			"id":   m.ID,
			"cat":  m.Category,
			"key":  m.MemKey,
			"fact": truncateRunes(m.Fact, 160),
			"conf": m.Confidence,
		})
	}
	return out
}

func compactObservations(in []store.DailyObservation) []map[string]any {
	out := make([]map[string]any, 0, len(in))
	for _, o := range in {
		out = append(out, map[string]any{
			"date": o.ObsDate,
			"cat":  o.Category,
			"sum":  truncateRunes(o.Summary, 140),
		})
	}
	return out
}

func marshalJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("marshal state output: %w", err)
	}
	return string(b), nil
}
