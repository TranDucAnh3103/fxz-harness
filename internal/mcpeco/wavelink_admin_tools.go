package mcpeco

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tranducanh3103/harness-agent/internal/mcpproto"
)

func registerWaveLinkAdminTools(srv *mcpproto.Server, wl *WaveLinkClient) {
	// --- Read-Only WaveLink Admin Tools (7) ---
	srv.Register(mcpproto.Tool{
		Name:        "wl_admin_dashboard",
		Description: "Get WaveLink admin dashboard overview (users, VIPs, revenue, orders, tickets, and optional stream/import stats).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"include_stream": map[string]any{"type": "boolean", "description": "Include stream extractor/cache and import stats (default true)."},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			includeStream := true
			if len(bytes.TrimSpace(raw)) > 0 {
				var in struct {
					IncludeStream *bool `json:"include_stream"`
				}
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
				if in.IncludeStream != nil {
					includeStream = *in.IncludeStream
				}
			}
			res, err := wl.AdminDashboard(ctx, includeStream)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "wl_admin_list_audios",
		Description: "List WaveLink audios with admin filters (status ACTIVE/HIDDEN, stream OK/FAILED/UNKNOWN, access vip/free, category_id, source admin/user).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"q":           map[string]any{"type": "string"},
				"status":      map[string]any{"type": "string", "description": "ACTIVE | HIDDEN"},
				"stream":      map[string]any{"type": "string", "description": "OK | FAILED | UNKNOWN"},
				"access":      map[string]any{"type": "string", "description": "vip | free"},
				"tag":         map[string]any{"type": "string"},
				"category_id": map[string]any{"type": "integer"},
				"source":      map[string]any{"type": "string", "description": "admin | user"},
				"sort":        map[string]any{"type": "string", "description": "newest | oldest | title"},
				"page":        map[string]any{"type": "integer"},
				"page_size":   map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Q          string `json:"q"`
				Status     string `json:"status"`
				Stream     string `json:"stream"`
				Access     string `json:"access"`
				Tag        string `json:"tag"`
				CategoryID uint   `json:"category_id"`
				Source     string `json:"source"`
				Sort       string `json:"sort"`
				Page       int    `json:"page"`
				PageSize   int    `json:"page_size"`
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			return wl.AdminListAudios(ctx, WaveLinkAdminAudioQuery{
				Query:      in.Q,
				Status:     in.Status,
				Stream:     in.Stream,
				Access:     in.Access,
				Tag:        in.Tag,
				CategoryID: in.CategoryID,
				Source:     in.Source,
				Sort:       in.Sort,
				Page:       in.Page,
				PageSize:   in.PageSize,
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "wl_admin_list_users",
		Description: "List or search WaveLink users (all/vip/free/admin/banned).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"q":         map[string]any{"type": "string"},
				"filter":    map[string]any{"type": "string", "description": "all | vip | free | admin | banned"},
				"sort":      map[string]any{"type": "string"},
				"page":      map[string]any{"type": "integer"},
				"page_size": map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Q        string `json:"q"`
				Filter   string `json:"filter"`
				Sort     string `json:"sort"`
				Page     int    `json:"page"`
				PageSize int    `json:"page_size"`
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			return wl.AdminListUsers(ctx, in.Q, in.Filter, in.Sort, in.Page, in.PageSize)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "wl_admin_list_orders",
		Description: "List WaveLink membership VIP orders and revenue stats (ALL/PENDING/PAID/CANCELLED/EXPIRED/REFUNDED).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"q":         map[string]any{"type": "string"},
				"status":    map[string]any{"type": "string", "description": "ALL | PENDING | PAID | CANCELLED | EXPIRED | REFUNDED"},
				"page":      map[string]any{"type": "integer"},
				"page_size": map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Q        string `json:"q"`
				Status   string `json:"status"`
				Page     int    `json:"page"`
				PageSize int    `json:"page_size"`
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			return wl.AdminListOrders(ctx, in.Q, in.Status, in.Page, in.PageSize)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "wl_admin_list_tickets",
		Description: "List WaveLink support/refund tickets filtered by status and kind.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"q":         map[string]any{"type": "string"},
				"status":    map[string]any{"type": "string", "description": "ALL | PENDING | IN_PROGRESS | RESOLVED | REJECTED"},
				"kind":      map[string]any{"type": "string"},
				"page":      map[string]any{"type": "integer"},
				"page_size": map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Q        string `json:"q"`
				Status   string `json:"status"`
				Kind     string `json:"kind"`
				Page     int    `json:"page"`
				PageSize int    `json:"page_size"`
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			return wl.AdminListTickets(ctx, in.Q, in.Status, in.Kind, in.Page, in.PageSize)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "wl_admin_list_taxonomy",
		Description: "List WaveLink categories (optionally including hidden) and tags with audio counts.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"include_hidden": map[string]any{"type": "boolean"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				IncludeHidden bool `json:"include_hidden"`
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			res, err := wl.AdminListTaxonomy(ctx, in.IncludeHidden)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "wl_admin_get_system",
		Description: "Inspect WaveLink system settings, stream extractor status, APK links, and admin audit logs.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"section":     map[string]any{"type": "string", "description": "settings | stream | audit | apk | all (default all)"},
				"audit_query": map[string]any{"type": "string"},
				"page":        map[string]any{"type": "integer"},
				"page_size":   map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Section    string `json:"section"`
				AuditQuery string `json:"audit_query"`
				Page       int    `json:"page"`
				PageSize   int    `json:"page_size"`
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			res, err := wl.AdminGetSystem(ctx, in.Section, in.AuditQuery, in.Page, in.PageSize)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})

	// --- Mutating WaveLink Admin & Content Tools (8) ---
	srv.Register(mcpproto.Tool{
		Name:        "wl_update_audio",
		Description: "Update WaveLink audio metadata/status/VIP setting, or trigger refresh/check_stream on an audio ID.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"audio_id"},
			"properties": map[string]any{
				"audio_id":               map[string]any{"type": "integer"},
				"action":                 map[string]any{"type": "string", "description": "update (default) | refresh | check_stream"},
				"title":                  map[string]any{"type": "string"},
				"author":                 map[string]any{"type": "string"},
				"description":            map[string]any{"type": "string"},
				"category_id":            map[string]any{"type": "integer"},
				"tags":                   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"status":                 map[string]any{"type": "string", "description": "ACTIVE | HIDDEN"},
				"is_vip_only":            map[string]any{"type": "boolean"},
				"free_episodes_count":    map[string]any{"type": "integer"},
				"youtube_url":            map[string]any{"type": "string"},
				"youtube_video_id":       map[string]any{"type": "string"},
				"thumbnail_url":          map[string]any{"type": "string"},
				"total_duration_seconds": map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				AudioID              int64    `json:"audio_id"`
				Action               string   `json:"action"`
				Title                string   `json:"title"`
				Author               *string  `json:"author"`
				Description          *string  `json:"description"`
				CategoryID           uint     `json:"category_id"`
				Tags                 []string `json:"tags"`
				Status               string   `json:"status"`
				IsVIPOnly            *bool    `json:"is_vip_only"`
				FreeEpisodesCount    *int     `json:"free_episodes_count"`
				YoutubeURL           string   `json:"youtube_url"`
				YoutubeVideoID       string   `json:"youtube_video_id"`
				ThumbnailURL         *string  `json:"thumbnail_url"`
				TotalDurationSeconds *int     `json:"total_duration_seconds"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			return wl.UpdateAudio(ctx, in.AudioID, WaveLinkAudioUpdateOptions{
				Action:               in.Action,
				Title:                in.Title,
				Author:               in.Author,
				Description:          in.Description,
				CategoryID:           in.CategoryID,
				Tags:                 in.Tags,
				Status:               in.Status,
				IsVIPOnly:            in.IsVIPOnly,
				FreeEpisodesCount:    in.FreeEpisodesCount,
				YoutubeURL:           in.YoutubeURL,
				YoutubeVideoID:       in.YoutubeVideoID,
				ThumbnailURL:         in.ThumbnailURL,
				TotalDurationSeconds: in.TotalDurationSeconds,
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "wl_delete_audio",
		Description: "Delete a WaveLink audio by ID (DELETE /api/v1/audios/:id). Requires fresh 5-minute Root PIN.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"audio_id"},
			"properties": map[string]any{
				"audio_id": map[string]any{"type": "integer"},
				"pin":      map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				AudioID int64  `json:"audio_id"`
				PIN     string `json:"pin"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if blocked := wl.checkFreshSensitivePIN(in.PIN, fmt.Sprintf("wl_delete_audio %d", in.AudioID)); blocked != nil {
				return marshalJSON(blocked)
			}
			return wl.DeleteAudio(ctx, in.AudioID)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "wl_admin_bulk_audios",
		Description: "Run bulk audio actions (hide, show, vip, free, set_category, add_tag, reclassify, delete, reclassify_all, check_streams). Action delete requires fresh 5-minute Root PIN.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]any{
				"action":      map[string]any{"type": "string", "description": "hide | show | vip | free | set_category | add_tag | reclassify | delete | reclassify_all | check_streams"},
				"ids":         map[string]any{"type": "array", "items": map[string]any{"type": "integer"}},
				"category_id": map[string]any{"type": "integer"},
				"tag":         map[string]any{"type": "string"},
				"status":      map[string]any{"type": "string"},
				"stream":      map[string]any{"type": "string"},
				"access":      map[string]any{"type": "string"},
				"source":      map[string]any{"type": "string"},
				"q":           map[string]any{"type": "string"},
				"pin":         map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Action     string `json:"action"`
				IDs        []uint `json:"ids"`
				CategoryID uint   `json:"category_id"`
				Tag        string `json:"tag"`
				Status     string `json:"status"`
				Stream     string `json:"stream"`
				Access     string `json:"access"`
				Source     string `json:"source"`
				Q          string `json:"q"`
				PIN        string `json:"pin"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if strings.EqualFold(strings.TrimSpace(in.Action), "delete") {
				if blocked := wl.checkFreshSensitivePIN(in.PIN, "wl_admin_bulk_audios delete"); blocked != nil {
					return marshalJSON(blocked)
				}
			}
			return wl.AdminBulkAudios(ctx, WaveLinkBulkAudiosRequest{
				IDs:        in.IDs,
				Action:     in.Action,
				CategoryID: in.CategoryID,
				Tag:        in.Tag,
				Status:     in.Status,
				Stream:     in.Stream,
				Access:     in.Access,
				Source:     in.Source,
				Query:      in.Q,
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "wl_admin_manage_user",
		Description: "Manage a WaveLink user (grant_vip, revoke_vip, ban, unban, notify, reset_password, delete). Sensitive actions (ban, revoke_vip, reset_password, delete) require fresh 5-minute Root PIN.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"user_id", "action"},
			"properties": map[string]any{
				"user_id":  map[string]any{"type": "integer"},
				"action":   map[string]any{"type": "string", "description": "grant_vip | revoke_vip | ban | unban | notify | reset_password | delete"},
				"days":     map[string]any{"type": "integer", "description": "Required for grant_vip (>=1)"},
				"reason":   map[string]any{"type": "string", "description": "Optional reason for ban"},
				"password": map[string]any{"type": "string", "description": "Required for reset_password (min 6 chars)"},
				"title":    map[string]any{"type": "string", "description": "Required for notify"},
				"message":  map[string]any{"type": "string", "description": "Required for notify"},
				"link":     map[string]any{"type": "string"},
				"pin":      map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				UserID   uint   `json:"user_id"`
				Action   string `json:"action"`
				Days     int    `json:"days"`
				Reason   string `json:"reason"`
				Password string `json:"password"`
				Title    string `json:"title"`
				Message  string `json:"message"`
				Link     string `json:"link"`
				PIN      string `json:"pin"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			act := strings.ToLower(strings.TrimSpace(in.Action))
			switch act {
			case "ban", "revoke_vip", "reset_password", "delete":
				if blocked := wl.checkFreshSensitivePIN(in.PIN, fmt.Sprintf("wl_admin_manage_user %s:%d", act, in.UserID)); blocked != nil {
					return marshalJSON(blocked)
				}
			}
			return wl.AdminManageUser(ctx, in.UserID, in.Action, WaveLinkManageUserOptions{
				Days:     in.Days,
				Reason:   in.Reason,
				Password: in.Password,
				Title:    in.Title,
				Message:  in.Message,
				Link:     in.Link,
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "wl_admin_manage_order",
		Description: "Confirm, cancel, or refund a WaveLink VIP membership order by order_code. Requires fresh 5-minute Root PIN.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"order_code", "action"},
			"properties": map[string]any{
				"order_code": map[string]any{"type": "string"},
				"action":     map[string]any{"type": "string", "description": "confirm | cancel | refund"},
				"pin":        map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				OrderCode string `json:"order_code"`
				Action    string `json:"action"`
				PIN       string `json:"pin"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if blocked := wl.checkFreshSensitivePIN(in.PIN, fmt.Sprintf("wl_admin_manage_order %s:%s", in.Action, in.OrderCode)); blocked != nil {
				return marshalJSON(blocked)
			}
			return wl.AdminManageOrder(ctx, in.OrderCode, in.Action)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "wl_admin_manage_ticket",
		Description: "Update status (PENDING/IN_PROGRESS/RESOLVED/REJECTED) and admin note on a WaveLink support ticket.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"ticket_id"},
			"properties": map[string]any{
				"ticket_id":  map[string]any{"type": "integer"},
				"status":     map[string]any{"type": "string", "description": "PENDING | IN_PROGRESS | RESOLVED | REJECTED"},
				"admin_note": map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				TicketID  uint   `json:"ticket_id"`
				Status    string `json:"status"`
				AdminNote string `json:"admin_note"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			return wl.AdminUpdateTicket(ctx, in.TicketID, in.Status, in.AdminNote)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "wl_admin_manage_system",
		Description: "Manage WaveLink system settings, APK links, global broadcast, or clear stream cache. Actions update_settings, update_apk_links, and broadcast require fresh 5-minute Root PIN.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]any{
				"action":                  map[string]any{"type": "string", "description": "update_settings | update_apk_links | clear_stream_cache | broadcast"},
				"free_import_daily_limit": map[string]any{"type": "integer"},
				"allow_user_import":       map[string]any{"type": "boolean"},
				"allow_guest_chat":        map[string]any{"type": "boolean"},
				"maintenance_mode":        map[string]any{"type": "boolean"},
				"maintenance_message":     map[string]any{"type": "string"},
				"apk_arm64_url":           map[string]any{"type": "string"},
				"apk_all_cpu_url":         map[string]any{"type": "string"},
				"video_id":                map[string]any{"type": "string", "description": "Optional YouTube video ID for clear_stream_cache (omit to clear all)"},
				"title":                   map[string]any{"type": "string", "description": "Broadcast title"},
				"message":                 map[string]any{"type": "string", "description": "Broadcast message"},
				"type":                    map[string]any{"type": "string", "description": "SYSTEM | PROMOTION"},
				"audience":                map[string]any{"type": "string", "description": "all | vip | free | admin"},
				"link":                    map[string]any{"type": "string"},
				"pin":                     map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Action               string  `json:"action"`
				FreeImportDailyLimit *int    `json:"free_import_daily_limit"`
				AllowUserImport      *bool   `json:"allow_user_import"`
				AllowGuestChat       *bool   `json:"allow_guest_chat"`
				MaintenanceMode      *bool   `json:"maintenance_mode"`
				MaintenanceMessage   *string `json:"maintenance_message"`
				ApkArm64URL          *string `json:"apk_arm64_url"`
				ApkAllCPUURL         *string `json:"apk_all_cpu_url"`
				VideoID              string  `json:"video_id"`
				Title                string  `json:"title"`
				Message              string  `json:"message"`
				Type                 string  `json:"type"`
				Audience             string  `json:"audience"`
				Link                 string  `json:"link"`
				PIN                  string  `json:"pin"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			act := strings.ToLower(strings.TrimSpace(in.Action))
			switch act {
			case "update_settings", "update_apk_links", "broadcast":
				if blocked := wl.checkFreshSensitivePIN(in.PIN, "wl_admin_manage_system "+act); blocked != nil {
					return marshalJSON(blocked)
				}
			}

			switch act {
			case "update_settings":
				return wl.AdminUpdateSettings(ctx, WaveLinkSettingsPatch{
					FreeImportDailyLimit: in.FreeImportDailyLimit,
					AllowUserImport:      in.AllowUserImport,
					AllowGuestChat:       in.AllowGuestChat,
					MaintenanceMode:      in.MaintenanceMode,
					MaintenanceMessage:   in.MaintenanceMessage,
					ApkArm64URL:          in.ApkArm64URL,
					ApkAllCPUURL:         in.ApkAllCPUURL,
				})
			case "update_apk_links":
				var arm64, allCPU string
				if in.ApkArm64URL != nil {
					arm64 = *in.ApkArm64URL
				}
				if in.ApkAllCPUURL != nil {
					allCPU = *in.ApkAllCPUURL
				}
				return wl.AdminUpdateApkLinks(ctx, arm64, allCPU)
			case "clear_stream_cache":
				return wl.AdminClearStreamCache(ctx, in.VideoID)
			case "broadcast":
				return wl.AdminBroadcast(ctx, in.Title, in.Message, in.Type, in.Audience, in.Link)
			default:
				return "", fmt.Errorf("action %q không hợp lệ (update_settings, update_apk_links, clear_stream_cache, broadcast)", in.Action)
			}
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "wl_admin_manage_taxonomy",
		Description: "Create, update, delete, merge, or clean up WaveLink categories and tags. Actions delete, merge, and cleanup_unused require fresh 5-minute Root PIN.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"target", "action"},
			"properties": map[string]any{
				"target":      map[string]any{"type": "string", "description": "category | tag"},
				"action":      map[string]any{"type": "string", "description": "create | update | delete | merge | cleanup_unused (tag only)"},
				"id":          map[string]any{"type": "integer"},
				"source_id":   map[string]any{"type": "integer", "description": "Source category ID for category merge"},
				"source_ids":  map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "Source tag IDs for tag merge"},
				"target_id":   map[string]any{"type": "integer", "description": "Target category/tag ID for merge"},
				"name":        map[string]any{"type": "string"},
				"slug":        map[string]any{"type": "string"},
				"description": map[string]any{"type": "string"},
				"color":       map[string]any{"type": "string"},
				"pin":         map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Target      string `json:"target"`
				Action      string `json:"action"`
				ID          uint   `json:"id"`
				SourceID    uint   `json:"source_id"`
				SourceIDs   []uint `json:"source_ids"`
				TargetID    uint   `json:"target_id"`
				Name        string `json:"name"`
				Slug        string `json:"slug"`
				Description string `json:"description"`
				Color       string `json:"color"`
				PIN         string `json:"pin"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			act := strings.ToLower(strings.TrimSpace(in.Action))
			switch act {
			case "delete", "merge", "cleanup_unused":
				if blocked := wl.checkFreshSensitivePIN(in.PIN, fmt.Sprintf("wl_admin_manage_taxonomy %s:%s", in.Target, act)); blocked != nil {
					return marshalJSON(blocked)
				}
			}
			return wl.AdminManageTaxonomy(ctx, in.Target, in.Action, WaveLinkTaxonomyOptions{
				ID:          in.ID,
				SourceID:    in.SourceID,
				SourceIDs:   in.SourceIDs,
				TargetID:    in.TargetID,
				Name:        in.Name,
				Slug:        in.Slug,
				Description: in.Description,
				Color:       in.Color,
			})
		},
	})
}
