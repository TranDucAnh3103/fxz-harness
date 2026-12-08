package mcpeco

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpproto"
	"github.com/tranducanh3103/harness-agent/internal/pkg/version"
	"github.com/tranducanh3103/harness-agent/internal/store"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

// RegisterTools registers all 19 ecosystem, WaveLink/YouTube, MemoStack, NodePilot, and 9Router quota MCP tools.
func RegisterTools(srv *mcpproto.Server, st *store.Store, v *vault.Vault, logger *slog.Logger) {
	memo := NewMemoClient(v)
	wl := NewWaveLinkClient(v)
	yt := NewYouTubeClient(v)
	np := NewNodePilotClient(v, st, os.Getenv("HSCC_DB_PATH"), os.Getenv("FXZ_OWNER_DISCORD_ID"))
	nr := NewNineRouterClient(os.Getenv("NINEROUTER_BASE_URL"), os.Getenv("NINEROUTER_ENV_FILE"))

	// --- MemoStack (5 tools) ---
	srv.Register(mcpproto.Tool{
		Name:        "memo_list_accounts",
		Description: "List MemoStack accounts (redacted).",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Handler: func(_ context.Context, _ json.RawMessage) (string, error) {
			if v == nil {
				return "", fmt.Errorf("vault chưa khởi tạo")
			}
			accs, err := v.ListMemoAccountsSafe()
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"web_url": MemoStackFrontendURL, "accounts": accs})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "memo_list_notes",
		Description: "List MemoStack notes (secrets masked).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account": map[string]any{"type": "string", "description": "Alias/email."},
				"query":   map[string]any{"type": "string"},
				"tag":     map[string]any{"type": "string"},
				"limit":   map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Account string `json:"account"`
				Query   string `json:"query"`
				Tag     string `json:"tag"`
				Limit   int    `json:"limit"`
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			notes, alias, err := memo.ListNotes(ctx, in.Account, in.Query, in.Tag, in.Limit)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"account": alias, "web_url": MemoStackFrontendURL, "count": len(notes), "notes": notes})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "memo_search_notes",
		Description: "Search MemoStack notes (semantic/keyword; secrets masked).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"query"},
			"properties": map[string]any{
				"account": map[string]any{"type": "string"},
				"query":   map[string]any{"type": "string"},
				"mode":    map[string]any{"type": "string", "description": "semantic|keyword"},
				"limit":   map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Account string `json:"account"`
				Query   string `json:"query"`
				Mode    string `json:"mode"`
				Limit   int    `json:"limit"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if in.Mode == "" {
				in.Mode = "semantic"
			}
			notes, alias, err := memo.SearchNotes(ctx, in.Account, in.Query, in.Mode, in.Limit)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"account": alias, "mode": in.Mode, "count": len(notes), "notes": notes})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "memo_get_note",
		Description: "Read MemoStack note by ID (secrets masked).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"id"},
			"properties": map[string]any{
				"account": map[string]any{"type": "string"},
				"id":      map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Account string `json:"account"`
				ID      string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			note, alias, err := memo.GetNote(ctx, in.Account, in.ID)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"account": alias, "note": note})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "memo_update_note",
		Description: "Update an existing MemoStack note by note_id (PUT /api/notes/:id). ALWAYS use this when editing/updating an existing note instead of memo_create_note.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"note_id"},
			"properties": map[string]any{
				"account": map[string]any{"type": "string"},
				"note_id": map[string]any{"type": "string"},
				"title":   map[string]any{"type": "string"},
				"content": map[string]any{"type": "string"},
				"tags":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Account string   `json:"account"`
				NoteID  string   `json:"note_id"`
				Title   string   `json:"title"`
				Content string   `json:"content"`
				Tags    []string `json:"tags"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			note, alias, err := memo.UpdateNote(ctx, in.Account, in.NoteID, in.Title, in.Content, in.Tags)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"account": alias, "updated": true, "note": note})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "memo_create_note",
		Description: "Create a NEW MemoStack note. Automatically checks for related existing notes unless force_create=true; if related notes exist, returns status='needs_confirmation' instead of creating a duplicate. NEVER use this when asked to edit an existing note (use memo_update_note).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"title", "content"},
			"properties": map[string]any{
				"account":      map[string]any{"type": "string"},
				"title":        map[string]any{"type": "string"},
				"content":      map[string]any{"type": "string"},
				"tags":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"force_create": map[string]any{"type": "boolean", "description": "Set true only after user explicitly chooses creating a new note over editing existing related notes."},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Account     string   `json:"account"`
				Title       string   `json:"title"`
				Content     string   `json:"content"`
				Tags        []string `json:"tags"`
				ForceCreate bool     `json:"force_create"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if !in.ForceCreate {
				if related, alias, relErr := memo.FindRelatedNotes(ctx, in.Account, in.Title, in.Content, 3); relErr == nil && len(related) > 0 {
					relatedItems := make([]map[string]any, 0, len(related))
					for _, r := range related {
						preview := r.Content
						if pr := []rune(strings.TrimSpace(preview)); len(pr) > 120 {
							preview = string(pr[:120]) + "..."
						}
						relatedItems = append(relatedItems, map[string]any{
							"id":         r.ID,
							"title":      r.Title,
							"updated_at": r.UpdatedAt,
							"preview":    preview,
						})
					}
					return marshalJSON(map[string]any{
						"status":        "needs_confirmation",
						"created":       false,
						"reason":        "related_note_exists",
						"account":       alias,
						"related_notes": relatedItems,
						"proposed": map[string]any{
							"account": alias,
							"title":   in.Title,
							"content": in.Content,
							"tags":    in.Tags,
						},
						"message": "Đã tìm thấy ghi chú liên quan trong MemoStack. Cần người dùng chọn Sửa ghi chú cũ hay Tạo mới.",
					})
				}
			}
			note, alias, err := memo.CreateNote(ctx, in.Account, in.Title, in.Content, in.Tags)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"account": alias, "created": true, "note": note})
		},
	})

	// --- YouTube + WaveLink (8 tools) ---
	srv.Register(mcpproto.Tool{
		Name:        "yt_list_my_playlists",
		Description: "List user YouTube OAuth playlists.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"limit": map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Limit int `json:"limit"`
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			pls, err := yt.ListMyPlaylists(ctx, in.Limit)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"count": len(pls), "playlists": pls})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "yt_watch_playlist",
		Description: "Watch YouTube playlist for WaveLink auto-import.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"playlist"},
			"properties": map[string]any{
				"playlist":          map[string]any{"type": "string", "description": "Playlist URL or ID"},
				"title":             map[string]any{"type": "string"},
				"notify_channel_id": map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Playlist        string `json:"playlist"`
				Title           string `json:"title"`
				NotifyChannelID string `json:"notify_channel_id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if in.NotifyChannelID == "" {
				in.NotifyChannelID = os.Getenv("DISCORD_WAVELINK_CHANNEL_ID")
			}
			normID, err := store.NormalizePlaylistID(in.Playlist)
			if err != nil {
				return "", err
			}
			if in.Title == "" {
				if feedTitle, _, err := yt.FetchPlaylistItems(ctx, normID, 1); err == nil && feedTitle != "" {
					in.Title = feedTitle
				}
			}
			pid, err := st.WatchPlaylist(ctx, normID, in.Title, in.NotifyChannelID)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"watching": true, "playlist_id": pid, "title": in.Title})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "yt_unwatch_playlist",
		Description: "Unwatch YouTube playlist.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"playlist"},
			"properties": map[string]any{
				"playlist": map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Playlist string `json:"playlist"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			pid, removed, err := st.UnwatchPlaylist(ctx, in.Playlist)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"playlist_id": pid, "removed": removed})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "yt_list_watched",
		Description: "List watched YouTube playlists and recent WaveLink imports.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
			pls, err := st.ListWatchedPlaylists(ctx)
			if err != nil {
				return "", err
			}
			vids, err := st.ListRecentImportedVideos(ctx, 15)
			if err != nil {
				return "", err
			}
			ytConnected := false
			ytLabel := ""
			if v != nil {
				if ytCfg, err := v.GetYouTubeOAuth(); err == nil && ytCfg.RefreshToken != "" {
					ytConnected = true
					ytLabel = ytCfg.AccountLabel
				}
			}
			return marshalJSON(map[string]any{
				"youtube_oauth_connected": ytConnected,
				"youtube_account":         ytLabel,
				"watched_playlists":       pls,
				"recent_imports":          vids,
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "yt_sync_now",
		Description: "Scan watched YouTube playlists and import new videos into WaveLink.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"playlist": map[string]any{"type": "string", "description": "Optional playlist ID/URL"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Playlist string `json:"playlist"`
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			report, err := SyncYouTubePlaylistsDetailed(ctx, st, yt, wl, in.Playlist, 15)
			if err != nil && len(report.Results) == 0 {
				return "", err
			}
			return marshalJSON(map[string]any{
				"playlists_scanned":        report.PlaylistsScanned,
				"total_playlist_items":     report.TotalPlaylistItems,
				"already_in_wavelink":      report.AlreadyInWaveLink,
				"skipped_unavailable":      report.SkippedUnavailable,
				"imported_count":           report.ImportedCount,
				"duplicate_count":          report.DuplicateCount,
				"failed_count":             report.FailedCount,
				"pending_remaining":        report.PendingRemaining,
				"reconciled_with_wavelink": report.ReconciledWithWaveLink,
				"fetch_sources":            report.FetchSources,
				"playlist_errors":          report.PlaylistErrors,
				"results":                  report.Results,
				"wavelink_web":             WaveLinkFrontendURL,
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "wl_list_audios",
		Description: "List WaveLink audios.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"search": map[string]any{"type": "string"},
				"limit":  map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Search string `json:"search"`
				Limit  int    `json:"limit"`
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			data, err := wl.ListAudios(ctx, in.Search, in.Limit)
			if err != nil {
				return "", err
			}
			return CompactWaveLinkAudioListJSON(data), nil
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "wl_import_youtube",
		Description: "Import YouTube video into WaveLink (auto-tag).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"url"},
			"properties": map[string]any{
				"url":         map[string]any{"type": "string"},
				"category_id": map[string]any{"type": "integer"},
				"tags":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				URL        string   `json:"url"`
				CategoryID uint     `json:"category_id"`
				Tags       []string `json:"tags"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			res, err := wl.ImportYouTube(ctx, in.URL, in.CategoryID, in.Tags)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "wl_reclassify_audio",
		Description: "Auto-tag/classify existing WaveLink audio ID.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"audio_id"},
			"properties": map[string]any{
				"audio_id": map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				AudioID int64 `json:"audio_id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			res, err := wl.ReclassifyAudio(ctx, in.AudioID)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "wl_get_stats",
		Description: "Get WaveLink library stats.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
			data, err := wl.GetStats(ctx)
			if err != nil {
				return "", err
			}
			return string(data), nil
		},
	})

	// --- NodePilot + VPS Control (6 tools) ---
	srv.Register(mcpproto.Tool{
		Name:        "np_overview",
		Description: "NodePilot overview: Root lock, systemd, Docker, targets, tunnels.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
			ov, err := np.Overview(ctx)
			if err != nil {
				return "", err
			}
			return marshalJSON(ov)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "np_metrics_history",
		Description: "NodePilot CPU/RAM/Disk metric history.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"limit": map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Limit int `json:"limit"`
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			hist, err := np.MetricsHistory(ctx, in.Limit)
			if err != nil {
				return "", err
			}
			return marshalJSON(hist)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "np_audit_and_boot_history",
		Description: "NodePilot audit, task, and boot history.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"limit": map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Limit int `json:"limit"`
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			data, err := np.AuditAndBootHistory(ctx, in.Limit)
			if err != nil {
				return "", err
			}
			return marshalJSON(data)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "np_service_logs",
		Description: "Read NodePilot allowlisted systemd/Docker logs.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"target"},
			"properties": map[string]any{
				"target": map[string]any{"type": "string"},
				"lines":  map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Target string `json:"target"`
				Lines  int    `json:"lines"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			logs, err := np.ServiceLogs(ctx, in.Target, in.Lines)
			if err != nil {
				return "", err
			}
			return logs, nil
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "vps_control_service",
		Description: "ROOT-GATED (30d session/PIN): start/stop/restart allowlisted systemd/Docker.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"kind", "target", "action"},
			"properties": map[string]any{
				"kind":   map[string]any{"type": "string", "description": "systemd|docker"},
				"target": map[string]any{"type": "string"},
				"action": map[string]any{"type": "string", "description": "start|stop|restart"},
				"pin":    map[string]any{"type": "string", "description": "6-digit Root PIN"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Kind   string `json:"kind"`
				Target string `json:"target"`
				Action string `json:"action"`
				PIN    string `json:"pin"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			res, err := np.ControlService(ctx, "", in.PIN, in.Kind, in.Target, in.Action)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "vps_control_stack",
		Description: "ROOT-GATED (PIN): start/restart/redeploy stack (memostack, wavelink, nodepilot, tunnels, all).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"stack", "action"},
			"properties": map[string]any{
				"stack":  map[string]any{"type": "string", "description": "memostack|wavelink|nodepilot|tunnels|all"},
				"action": map[string]any{"type": "string", "description": "start|restart|redeploy"},
				"pin":    map[string]any{"type": "string", "description": "6-digit Root PIN"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Stack  string `json:"stack"`
				Action string `json:"action"`
				PIN    string `json:"pin"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			res, err := np.ControlStack(ctx, "", in.PIN, in.Stack, in.Action)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})

	// --- 9Router Quota & Provider Onboarding (5 tools) ---
	srv.Register(mcpproto.Tool{
		Name:        "router_get_quota",
		Description: "Check 9Router provider quota & tier (compact inline summary).",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
			items, err := nr.FetchAllQuotas(ctx)
			if err != nil {
				return "", err
			}
			return marshalJSON(CompactQuotaSummary(items, NineRouterTailscaleURL))
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "router_list_providers",
		Description: "List 9Router-Go provider connections & Tailscale dashboard URL.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
			conns, err := nr.ListConnections(ctx)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{
				"count":         len(conns),
				"connections":   conns,
				"dashboard_url": NineRouterTailscaleURL,
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "router_start_oauth",
		Description: "Start 9Router-Go OAuth/Device login (antigravity, claude, codex, etc.). Returns auth URL.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"provider"},
			"properties": map[string]any{
				"provider":   map[string]any{"type": "string", "description": "antigravity|agy-acp|gemini-cli|claude|codex|xai|cline|github|kiro|kimi|qoder|glm|minimax-code|nous"},
				"channel_id": map[string]any{"type": "string", "description": "Discord channel ID"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Provider  string `json:"provider"`
				ChannelID string `json:"channel_id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if res, err := callInternalBridge(ctx, "/internal/vault/router/oauth-start", map[string]any{
				"provider":   in.Provider,
				"channel_id": in.ChannelID,
			}); err == nil {
				return string(res), nil
			}
			info, err := nr.StartOAuth(ctx, in.Provider)
			if err != nil {
				return "", err
			}
			return marshalJSON(info)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "router_complete_oauth",
		Description: "Complete 9Router-Go OAuth from callback URL or code.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"callback_url"},
			"properties": map[string]any{
				"provider":     map[string]any{"type": "string", "description": "Provider ID (optional)"},
				"callback_url": map[string]any{"type": "string", "description": "Callback URL or code"},
				"session_id":   map[string]any{"type": "string", "description": "OAuth session_id"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Provider    string `json:"provider"`
				CallbackURL string `json:"callback_url"`
				SessionID   string `json:"session_id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if res, err := callInternalBridge(ctx, "/internal/vault/router/oauth-finish", map[string]any{
				"provider":     in.Provider,
				"callback_url": in.CallbackURL,
				"session_id":   in.SessionID,
			}); err == nil {
				return string(res), nil
			}
			out, err := nr.CompleteOAuth(ctx, in.Provider, "", in.CallbackURL, "", "", "")
			if err != nil {
				return "", err
			}
			return marshalJSON(out)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "router_manage_connection",
		Description: "Test, enable, disable, or delete 9Router-Go connection by ID (PIN required for disable/delete).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"connection_id", "action"},
			"properties": map[string]any{
				"connection_id": map[string]any{"type": "string"},
				"action":        map[string]any{"type": "string", "enum": []string{"test", "enable", "disable", "delete"}},
				"pin":           map[string]any{"type": "string", "description": "6-digit Root PIN (required for disable/delete unless session unlocked)"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				ConnectionID string `json:"connection_id"`
				Action       string `json:"action"`
				PIN          string `json:"pin"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			act := strings.ToLower(strings.TrimSpace(in.Action))
			if act == "delete" || act == "disable" {
				pinOK := false
				pinReason := "yêu cầu xác thực Root PIN 6 số còn hạn 5 phút trước khi tắt/xóa kết nối 9Router"
				if v != nil {
					if strings.TrimSpace(in.PIN) != "" {
						if _, err := v.VerifyFreshSensitivePIN("owner", in.PIN, "router_manage_connection "+act+":"+in.ConnectionID); err != nil {
							pinReason = err.Error()
						} else {
							pinOK = true
						}
					} else if _, ok, err := v.HasFreshSensitiveApproval("owner"); err != nil {
						pinReason = err.Error()
					} else {
						pinOK = ok
					}
				} else {
					pinReason = "vault chưa khởi tạo"
				}
				if !pinOK {
					return marshalJSON(map[string]any{
						"blocked_requires_pin": true,
						"action":               act,
						"connection_id":        in.ConnectionID,
						"reason":               pinReason,
						"instruction":          "Xác thực Root PIN 6 số qua `/sec-verify-pin` (hoặc truyền pin trong voice) trước khi tắt/xóa kết nối 9Router.",
					})
				}
			}
			out, err := nr.ManageConnection(ctx, in.ConnectionID, in.Action)
			if err != nil {
				return "", err
			}
			return marshalJSON(out)
		},
	})

	_ = logger
}

// SyncResult describes a single newly discovered and WaveLink-imported video.
type SyncResult struct {
	PlaylistID      string   `json:"playlist_id"`
	PlaylistTitle   string   `json:"playlist_title"`
	VideoID         string   `json:"video_id"`
	Title           string   `json:"title"`
	ChannelTitle    string   `json:"channel_title"`
	WaveLinkAudioID int64    `json:"wavelink_audio_id"`
	CategoryName    string   `json:"category_name,omitempty"`
	Tags            []string `json:"tags,omitempty"`
	WebURL          string   `json:"web_url,omitempty"`
	Status          string   `json:"status"`
	Error           string   `json:"error,omitempty"`
}

var wavelinkImportSpacing = 6200 * time.Millisecond

// SyncReport provides full diagnostics for a YouTube -> WaveLink playlist sync run.
type SyncReport struct {
	PlaylistsScanned       int               `json:"playlists_scanned"`
	TotalPlaylistItems     int               `json:"total_playlist_items"`
	AlreadyInWaveLink      int               `json:"already_in_wavelink"`
	SkippedUnavailable     int               `json:"skipped_unavailable"`
	ImportedCount          int               `json:"imported_count"`
	DuplicateCount         int               `json:"duplicate_count"`
	FailedCount            int               `json:"failed_count"`
	PendingRemaining       int               `json:"pending_remaining"`
	ReconciledWithWaveLink bool              `json:"reconciled_with_wavelink"`
	FetchSources           map[string]string `json:"fetch_sources,omitempty"`
	PlaylistErrors         []string          `json:"playlist_errors,omitempty"`
	Results                []SyncResult      `json:"results,omitempty"`
}

// SyncYouTubePlaylists scans watched playlists (or a single playlistFilter) and imports new videos into WaveLink.
func SyncYouTubePlaylists(ctx context.Context, st *store.Store, yt *YouTubeClient, wl *WaveLinkClient, playlistFilter string, maxPerRun int) ([]SyncResult, error) {
	report, err := SyncYouTubePlaylistsDetailed(ctx, st, yt, wl, playlistFilter, maxPerRun)
	return report.Results, err
}

// SyncYouTubePlaylistsDetailed scans watched playlists, reconciles against WaveLink's live catalog,
// and imports missing videos with full diagnostic reporting.
func SyncYouTubePlaylistsDetailed(ctx context.Context, st *store.Store, yt *YouTubeClient, wl *WaveLinkClient, playlistFilter string, maxNewImports int) (SyncReport, error) {
	if maxNewImports <= 0 {
		maxNewImports = 15
	}
	report := SyncReport{
		FetchSources: make(map[string]string),
	}
	pls, err := st.ListWatchedPlaylists(ctx)
	if err != nil {
		return report, err
	}
	var filterID string
	if strings.TrimSpace(playlistFilter) != "" {
		filterID, _ = store.NormalizePlaylistID(playlistFilter)
	}

	existingWL, wlErr := wl.ListAllYouTubeVideoIDs(ctx)
	if wlErr == nil {
		report.ReconciledWithWaveLink = true
	} else {
		existingWL = make(map[string]int64)
	}

	attempts := 0
	totalCalls := 0
	var lastImportStart time.Time

	for _, pl := range pls {
		if !pl.Enabled {
			continue
		}
		if filterID != "" && pl.PlaylistID != filterID {
			continue
		}
		report.PlaylistsScanned++
		fetchRes, fetchErr := yt.FetchPlaylistItemsDetailed(ctx, pl.PlaylistID, 500)
		if fetchErr != nil {
			report.PlaylistErrors = append(report.PlaylistErrors, fmt.Sprintf("%s: %v", pl.PlaylistID, fetchErr))
			continue
		}
		srcInfo := fetchRes.Source
		if fetchRes.OAuthError != "" {
			srcInfo += " (oauth_err: " + fetchRes.OAuthError + ")"
		}
		report.FetchSources[pl.PlaylistID] = srcInfo
		report.TotalPlaylistItems += len(fetchRes.Items)
		report.SkippedUnavailable += fetchRes.SkippedUnavailable

		plTitle := pl.Title
		if plTitle == "" {
			plTitle = fetchRes.Title
		}
		for _, item := range fetchRes.Items {
			if report.ReconciledWithWaveLink {
				if audioID, exists := existingWL[item.VideoID]; exists {
					report.AlreadyInWaveLink++
					if already, err := st.IsVideoImported(ctx, item.VideoID); err == nil && !already && audioID > 0 {
						_ = st.RecordImportedVideo(ctx, store.ImportedVideo{
							VideoID:         item.VideoID,
							PlaylistID:      pl.PlaylistID,
							Title:           item.Title,
							ChannelTitle:    item.ChannelTitle,
							WaveLinkAudioID: audioID,
							Status:          "imported",
						})
					}
					continue
				}
			} else {
				already, err := st.IsVideoImported(ctx, item.VideoID)
				if err == nil && already {
					report.AlreadyInWaveLink++
					continue
				}
			}

			if attempts >= maxNewImports || totalCalls >= maxNewImports+20 {
				report.PendingRemaining++
				continue
			}

			// Space /import-youtube calls to respect WaveLink's 10 req/min rate limit,
			// subtracting time already spent on the previous import request.
			if !lastImportStart.IsZero() && wavelinkImportSpacing > 0 {
				if wait := wavelinkImportSpacing - time.Since(lastImportStart); wait > 0 {
					select {
					case <-ctx.Done():
						return report, ctx.Err()
					case <-time.After(wait):
					}
				}
			}
			lastImportStart = time.Now()
			totalCalls++

			impRes, impErr := wl.ImportYouTube(ctx, item.URL, 0, nil)
			rec := store.ImportedVideo{
				VideoID:      item.VideoID,
				PlaylistID:   pl.PlaylistID,
				Title:        item.Title,
				ChannelTitle: item.ChannelTitle,
			}
			sr := SyncResult{
				PlaylistID:    pl.PlaylistID,
				PlaylistTitle: plTitle,
				VideoID:       item.VideoID,
				Title:         item.Title,
				ChannelTitle:  item.ChannelTitle,
			}
			if impErr != nil {
				rec.Status = "failed"
				rec.ErrorMsg = impErr.Error()
				sr.Status = "failed"
				sr.Error = impErr.Error()
				attempts++
				report.FailedCount++
			} else if impRes.Duplicate {
				rec.Status = "duplicate"
				rec.WaveLinkAudioID = impRes.AudioID
				sr.Status = "duplicate"
				sr.WaveLinkAudioID = impRes.AudioID
				sr.CategoryName = impRes.CategoryName
				sr.Tags = impRes.Tags
				sr.WebURL = impRes.WebURL
				existingWL[item.VideoID] = impRes.AudioID
				report.DuplicateCount++
			} else {
				rec.Status = "imported"
				rec.WaveLinkAudioID = impRes.AudioID
				sr.Status = "imported"
				sr.WaveLinkAudioID = impRes.AudioID
				sr.CategoryName = impRes.CategoryName
				sr.Tags = impRes.Tags
				sr.WebURL = impRes.WebURL
				existingWL[item.VideoID] = impRes.AudioID
				attempts++
				report.ImportedCount++
			}
			_ = st.RecordImportedVideo(ctx, rec)
			report.Results = append(report.Results, sr)
		}
	}
	return report, nil
}

// NewServer constructs the configured mcp-ecosystem stdio server.
func NewServer(st *store.Store, v *vault.Vault, logger *slog.Logger) *mcpproto.Server {
	srv := mcpproto.NewServer("mcp-ecosystem", version.Version, logger)
	RegisterTools(srv, st, v, logger)
	return srv
}

func marshalJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("marshal ecosystem output: %w", err)
	}
	return string(b), nil
}
