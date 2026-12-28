package mcpeco

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	cr := NewCloudreveClient(v)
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
		Description: "List MemoStack notes with optional search, tag, folder, archive, or trash filters (secrets masked).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":     map[string]any{"type": "string", "description": "Alias/email."},
				"query":       map[string]any{"type": "string"},
				"tag":         map[string]any{"type": "string"},
				"folder_id":   map[string]any{"type": "string"},
				"is_archived": map[string]any{"type": "boolean"},
				"is_deleted":  map[string]any{"type": "boolean", "description": "Set true to list notes currently in Trash."},
				"limit":       map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Account    string `json:"account"`
				Query      string `json:"query"`
				Tag        string `json:"tag"`
				FolderID   string `json:"folder_id"`
				IsArchived *bool  `json:"is_archived"`
				IsDeleted  *bool  `json:"is_deleted"`
				Limit      int    `json:"limit"`
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			notes, alias, err := memo.ListNotesWithOptions(ctx, in.Account, MemoListOptions{
				Query:      in.Query,
				Tag:        in.Tag,
				FolderID:   in.FolderID,
				IsArchived: in.IsArchived,
				IsDeleted:  in.IsDeleted,
				Limit:      in.Limit,
			})
			if err != nil {
				return "", err
			}
			resp := map[string]any{"account": alias, "web_url": MemoStackFrontendURL, "count": len(notes), "notes": notes}
			if len(notes) > 0 {
				resp["preview_warning"] = "Note content in list output is a truncated/masked preview (max 220 chars). NEVER pass it to memo_update_note(content=...); omit content when changing folder/tags/color/title, or call memo_get_note first if rewriting text."
			}
			return marshalJSON(resp)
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
			resp := map[string]any{"account": alias, "mode": in.Mode, "count": len(notes), "notes": notes}
			if len(notes) > 0 {
				resp["preview_warning"] = "Search output contains chunks/previews only (content_truncated=true when capped). NEVER pass search previews to memo_update_note(content=...); use memo_move_notes for folders or omit content when updating metadata, and call memo_get_note before editing body text."
			}
			return marshalJSON(resp)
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
		Description: "Update an existing MemoStack note by note_id (PUT /api/notes/:id), including title, content, tags, folder_id, color, pin, or archive state. ALWAYS omit content when only updating folder_id, tags, color, title, pin, or archive (or use memo_move_notes for folders). Passing truncated/masked content is blocked unless allow_shrink=true.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"note_id"},
			"properties": map[string]any{
				"account":      map[string]any{"type": "string"},
				"note_id":      map[string]any{"type": "string"},
				"title":        map[string]any{"type": "string"},
				"content":      map[string]any{"type": "string", "description": "Optional full body text. OMIT completely unless intentionally editing note body text."},
				"allow_shrink": map[string]any{"type": "boolean", "description": "Set true only if intentionally shortening existing note content by >40%."},
				"tags":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"folder_id":    map[string]any{"type": "string", "description": "Target folder ID or exact folder name."},
				"clear_folder": map[string]any{"type": "boolean"},
				"color":        map[string]any{"type": "string"},
				"clear_color":  map[string]any{"type": "boolean"},
				"is_pinned":    map[string]any{"type": "boolean"},
				"is_archived":  map[string]any{"type": "boolean"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Account     string   `json:"account"`
				NoteID      string   `json:"note_id"`
				Title       string   `json:"title"`
				Content     string   `json:"content"`
				AllowShrink bool     `json:"allow_shrink"`
				Tags        []string `json:"tags"`
				FolderID    string   `json:"folder_id"`
				ClearFolder bool     `json:"clear_folder"`
				Color       string   `json:"color"`
				ClearColor  bool     `json:"clear_color"`
				IsPinned    *bool    `json:"is_pinned"`
				IsArchived  *bool    `json:"is_archived"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			note, alias, err := memo.UpdateNoteWithOptions(ctx, in.Account, in.NoteID, MemoNoteWriteOptions{
				Title:       in.Title,
				Content:     in.Content,
				AllowShrink: in.AllowShrink,
				Tags:        in.Tags,
				FolderID:    in.FolderID,
				ClearFolder: in.ClearFolder,
				Color:       in.Color,
				ClearColor:  in.ClearColor,
				IsPinned:    in.IsPinned,
				IsArchived:  in.IsArchived,
			})
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"account": alias, "updated": true, "note": note})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "memo_create_note",
		Description: "Create a NEW MemoStack note. Automatically checks for related existing notes unless force_create=true; if related notes exist, returns status='needs_confirmation' instead of creating a duplicate. NEVER use this when asked to edit/merge an existing note (use memo_update_note).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"title", "content"},
			"properties": map[string]any{
				"account":      map[string]any{"type": "string"},
				"title":        map[string]any{"type": "string"},
				"content":      map[string]any{"type": "string"},
				"tags":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"folder_id":    map[string]any{"type": "string"},
				"color":        map[string]any{"type": "string"},
				"force_create": map[string]any{"type": "boolean", "description": "Set true only after user explicitly chooses creating a new note over editing existing related notes."},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Account     string   `json:"account"`
				Title       string   `json:"title"`
				Content     string   `json:"content"`
				Tags        []string `json:"tags"`
				FolderID    string   `json:"folder_id"`
				Color       string   `json:"color"`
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
							"account":   alias,
							"title":     in.Title,
							"content":   in.Content,
							"tags":      in.Tags,
							"folder_id": in.FolderID,
							"color":     in.Color,
						},
						"message": "Đã tìm thấy ghi chú liên quan trong MemoStack. Cần người dùng chọn Sửa ghi chú cũ hay Tạo mới.",
					})
				}
			}
			note, alias, err := memo.CreateNoteWithOptions(ctx, in.Account, MemoNoteWriteOptions{
				Title:    in.Title,
				Content:  in.Content,
				Tags:     in.Tags,
				FolderID: in.FolderID,
				Color:    in.Color,
			})
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"account": alias, "created": true, "note": note})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "memo_delete_note",
		Description: "Soft-delete a MemoStack note to Trash (DELETE /api/notes/:id, recoverable via memo_restore_note). Refuses sensitive/credential notes unless allow_sensitive=true.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"note_id"},
			"properties": map[string]any{
				"account":         map[string]any{"type": "string"},
				"note_id":         map[string]any{"type": "string"},
				"allow_sensitive": map[string]any{"type": "boolean", "description": "Must be true to delete notes tagged or detected as containing secrets/credentials."},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Account        string `json:"account"`
				NoteID         string `json:"note_id"`
				AllowSensitive bool   `json:"allow_sensitive"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			note, alias, err := memo.DeleteNote(ctx, in.Account, in.NoteID, in.AllowSensitive)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{
				"account":      alias,
				"deleted":      true,
				"soft_deleted": true,
				"note_id":      note.ID,
				"title":        note.Title,
				"restore_hint": "Đã chuyển vào Thùng rác MemoStack; có thể khôi phục bằng memo_restore_note.",
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "memo_restore_note",
		Description: "Restore a soft-deleted MemoStack note from Trash (PATCH /api/notes/:id/restore).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"note_id"},
			"properties": map[string]any{
				"account": map[string]any{"type": "string"},
				"note_id": map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Account string `json:"account"`
				NoteID  string `json:"note_id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			note, alias, err := memo.RestoreNote(ctx, in.Account, in.NoteID)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"account": alias, "restored": true, "note": note})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "memo_move_notes",
		Description: "Move one or more MemoStack notes into a real Folder (folder != tag; NEVER overwrite note content or replace folders with tags) via PATCH /api/notes/move. Accepts folder ID or exact folder name.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"note_ids"},
			"properties": map[string]any{
				"account":   map[string]any{"type": "string"},
				"note_ids":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"folder_id": map[string]any{"type": "string", "description": "Target folder ID or exact folder name; omit or leave empty to unassign from folder."},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Account  string   `json:"account"`
				NoteIDs  []string `json:"note_ids"`
				FolderID string   `json:"folder_id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			moved, alias, err := memo.MoveNotesToFolder(ctx, in.Account, in.NoteIDs, in.FolderID)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"account": alias, "moved_count": moved, "folder_id": strings.TrimSpace(in.FolderID)})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "memo_list_folders",
		Description: "List MemoStack folders/categories with ID, name, hex color, icon, and note count (GET /api/folders).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account": map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Account string `json:"account"`
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			folders, alias, err := memo.ListFolders(ctx, in.Account)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"account": alias, "count": len(folders), "folders": folders})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "memo_create_folder",
		Description: "Create a real MemoStack folder/category (POST /api/folders; NOT a tag). Returns the existing folder if one with the same name already exists.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"name"},
			"properties": map[string]any{
				"account": map[string]any{"type": "string"},
				"name":    map[string]any{"type": "string"},
				"color":   map[string]any{"type": "string", "description": "Optional hex color #RRGGBB."},
				"icon":    map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Account string `json:"account"`
				Name    string `json:"name"`
				Color   string `json:"color"`
				Icon    string `json:"icon"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			folder, alias, err := memo.CreateFolder(ctx, in.Account, in.Name, in.Color, in.Icon)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"account": alias, "created": true, "folder": folder})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "memo_update_folder",
		Description: "Rename or change hex color/icon of an existing MemoStack folder (PUT /api/folders/:id).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"folder_id"},
			"properties": map[string]any{
				"account":   map[string]any{"type": "string"},
				"folder_id": map[string]any{"type": "string"},
				"name":      map[string]any{"type": "string"},
				"color":     map[string]any{"type": "string", "description": "Optional hex color #RRGGBB."},
				"icon":      map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Account  string `json:"account"`
				FolderID string `json:"folder_id"`
				Name     string `json:"name"`
				Color    string `json:"color"`
				Icon     string `json:"icon"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			folder, alias, err := memo.UpdateFolder(ctx, in.Account, in.FolderID, in.Name, in.Color, in.Icon)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"account": alias, "updated": true, "folder": folder})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "memo_delete_folder",
		Description: "Delete a MemoStack folder (DELETE /api/folders/:id; notes inside remain intact without folder).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"folder_id"},
			"properties": map[string]any{
				"account":   map[string]any{"type": "string"},
				"folder_id": map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Account  string `json:"account"`
				FolderID string `json:"folder_id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			alias, err := memo.DeleteFolder(ctx, in.Account, in.FolderID)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"account": alias, "deleted": true, "folder_id": strings.TrimSpace(in.FolderID)})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "memo_chunks",
		Description: "Search, list, rebuild, or sort MemoStack 10-note chunks grouped by folder, tag, or similar note titles for fast lookup and deduplication.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":               map[string]any{"type": "string"},
				"action":                map[string]any{"type": "string", "enum": []string{"list", "search", "rebuild", "sort"}},
				"type":                  map[string]any{"type": "string", "enum": []string{"all", "folder", "tag", "title_group"}},
				"query":                 map[string]any{"type": "string"},
				"group_key":             map[string]any{"type": "string"},
				"only_merge_candidates": map[string]any{"type": "boolean"},
				"sort_by":               map[string]any{"type": "string", "enum": []string{"updatedAt", "createdAt", "title", "contentLength", "isPinned", "order", "totalGroupNotes", "noteCount", "label"}},
				"order":                 map[string]any{"type": "string", "enum": []string{"asc", "desc"}},
				"persist_order":         map[string]any{"type": "boolean", "description": "When action=sort, persist sorted note order back to MongoDB."},
				"limit":                 map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Account             string `json:"account"`
				Action              string `json:"action"`
				Type                string `json:"type"`
				Query               string `json:"query"`
				GroupKey            string `json:"group_key"`
				OnlyMergeCandidates bool   `json:"only_merge_candidates"`
				SortBy              string `json:"sort_by"`
				Order               string `json:"order"`
				PersistOrder        bool   `json:"persist_order"`
				Limit               int    `json:"limit"`
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			switch strings.ToLower(strings.TrimSpace(in.Action)) {
			case "rebuild":
				res, alias, err := memo.RebuildNoteChunks(ctx, in.Account, 10)
				if err != nil {
					return "", err
				}
				return marshalJSON(map[string]any{"account": alias, "rebuilt": true, "summary": res})
			case "sort":
				res, alias, err := memo.SortNoteChunk(ctx, in.Account, in.Type, in.GroupKey, in.SortBy, in.Order, in.PersistOrder)
				if err != nil {
					return "", err
				}
				return marshalJSON(map[string]any{"account": alias, "sorted": res})
			default:
				chunks, alias, err := memo.GetNoteChunks(ctx, in.Account, MemoChunkQuery{
					Type:                in.Type,
					GroupKey:            in.GroupKey,
					Query:               in.Query,
					OnlyMergeCandidates: in.OnlyMergeCandidates,
					Sort:                in.SortBy,
					Order:               in.Order,
					Limit:               in.Limit,
				})
				if err != nil {
					return "", err
				}
				return marshalJSON(map[string]any{"account": alias, "count": len(chunks), "chunks": chunks})
			}
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "memo_merge_notes",
		Description: "Preview (dry_run=true default) or merge >=2 related/similar-title MemoStack notes in a chunk or note_ids list into one unified note.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":           map[string]any{"type": "string"},
				"group_key":         map[string]any{"type": "string"},
				"type":              map[string]any{"type": "string", "enum": []string{"title_group", "folder", "tag"}},
				"note_ids":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"target_note_id":    map[string]any{"type": "string", "description": "Existing note ID to merge into, or 'new'."},
				"title":             map[string]any{"type": "string"},
				"folder_id":         map[string]any{"type": "string"},
				"tags":              map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"archive_originals": map[string]any{"type": "boolean"},
				"delete_originals":  map[string]any{"type": "boolean"},
				"dry_run":           map[string]any{"type": "boolean", "description": "Defaults to true for safe preview before mutating."},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			in := struct {
				Account          string   `json:"account"`
				GroupKey         string   `json:"group_key"`
				Type             string   `json:"type"`
				NoteIDs          []string `json:"note_ids"`
				TargetNoteID     string   `json:"target_note_id"`
				Title            string   `json:"title"`
				FolderID         string   `json:"folder_id"`
				Tags             []string `json:"tags"`
				ArchiveOriginals *bool    `json:"archive_originals"`
				DeleteOriginals  bool     `json:"delete_originals"`
				DryRun           *bool    `json:"dry_run"`
			}{}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			dryRun := true
			if in.DryRun != nil {
				dryRun = *in.DryRun
			}
			archiveOrig := true
			if in.ArchiveOriginals != nil {
				archiveOrig = *in.ArchiveOriginals
			}
			res, alias, err := memo.MergeNoteChunk(ctx, in.Account, MemoMergeOptions{
				GroupKey:         in.GroupKey,
				Type:             in.Type,
				NoteIDs:          in.NoteIDs,
				TargetNoteID:     in.TargetNoteID,
				Title:            in.Title,
				FolderID:         in.FolderID,
				Tags:             in.Tags,
				ArchiveOriginals: archiveOrig,
				DeleteOriginals:  in.DeleteOriginals,
				DryRun:           dryRun,
			})
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"account": alias, "result": res})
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
		Description: "List watched YouTube playlists, 10-video sync chunk status, and recent WaveLink imports.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
			pls, err := st.ListWatchedPlaylists(ctx)
			if err != nil {
				return "", err
			}
			chunksByPL := make(map[string][]store.PlaylistChunk, len(pls))
			for _, pl := range pls {
				if chunks, cErr := st.ListPlaylistChunks(ctx, pl.PlaylistID, false); cErr == nil && len(chunks) > 0 {
					chunksByPL[pl.PlaylistID] = chunks
				}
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
				"playlist_chunks":         chunksByPL,
				"recent_imports":          vids,
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "yt_sync_now",
		Description: "For count questions use scan_only=true (no imports). Answer using playlist_counts.youtube_total, never fetched counts or historical chunks. Read all available YouTube pages (set force_rescan=true when asked to rescan, including sealed chunks) and import new videos into WaveLink. Always report coverage_warnings. Report status and confirmed counters. Never claim a full scan if coverage_warnings or playlist_errors exist. pending_remaining is for a later run. Do not imply the batch keeps running or estimate completion after the result.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"playlist":     map[string]any{"type": "string", "description": "Optional playlist ID/URL"},
				"scheduled":    map[string]any{"type": "boolean", "description": "Only for hourly cron. Always omit for manual requests, even during rest hours."},
				"scan_only":    map[string]any{"type": "boolean", "description": "Count current YouTube items without modifying chunks or importing audio"},
				"force_rescan": map[string]any{"type": "boolean", "description": "Recheck sealed chunks for videos still in the current YouTube playlist"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Playlist    string `json:"playlist"`
				ForceRescan bool   `json:"force_rescan"`
				ScanOnly    bool   `json:"scan_only"`
				Scheduled   bool   `json:"scheduled"`
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			if in.Scheduled {
				if in.ScanOnly || in.ForceRescan || in.Playlist != "" {
					return "", fmt.Errorf("scheduled scans cover all watched playlists")
				}
				return hourlySync(ctx, st, time.Now(), func() (SyncReport, error) { return scanWatched(ctx, st, yt, wl, "", 15, false, false) })
			}
			report, err := scanWatched(ctx, st, yt, wl, in.Playlist, 15, in.ForceRescan, in.ScanOnly)
			if err != nil && !errors.Is(err, context.DeadlineExceeded) {
				if errors.Is(err, store.ErrYouTubeSyncBusy) {
					return `{"status":"busy","message":"Đã có lượt đồng bộ đang chạy. Chưa bắt đầu lượt mới."}`, nil
				}
				return "", err
			}
			lastSum := buildLastSyncSummary(report, err)
			return marshalJSON(map[string]any{
				"status":            report.Status(err),
				"coverage_warnings": report.CoverageWarnings,
				"playlists_scanned": report.PlaylistsScanned,
				"playlist_counts":   report.Counts, "scan_only": in.ScanOnly, "fetched_unique_available": report.TotalPlaylistItems,
				"already_in_wavelink":      report.AlreadyInWaveLink,
				"skipped_unavailable":      report.SkippedUnavailable,
				"skipped_chunks":           report.SkippedChunks,
				"active_chunks":            report.ActiveChunks,
				"sealed_chunks_this_run":   report.SealedChunksThisRun,
				"new_videos_assigned":      report.NewVideosAssigned,
				"imported_count":           report.ImportedCount,
				"duplicate_count":          report.DuplicateCount,
				"failed_count":             report.FailedCount,
				"pending_remaining":        report.PendingRemaining,
				"reconciled_with_wavelink": report.ReconciledWithWaveLink,
				"imported":                 lastSum.Imported,
				"duplicates":               lastSum.Duplicates,
				"failed":                   lastSum.Failed,
				"playlist_errors":          report.PlaylistErrors,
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

	registerWaveLinkAdminTools(srv, wl)
	registerCloudreveTools(srv, cr, v)
	registerDiscordHistoryTools(srv, cr)
	registerYouTubeLastSyncTool(srv, st)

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
			return marshalJSON(CompactQuotaSummary(items, NineRouterPublicURL))
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "router_list_providers",
		Description: "List 9Router-Go provider connections & public dashboard URL (https://9router.stephen.id.vn).",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
			conns, err := nr.ListConnections(ctx)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{
				"count":         len(conns),
				"connections":   conns,
				"dashboard_url": NineRouterPublicURL,
				"tailscale_url": NineRouterTailscaleURL,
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
type PlaylistCount struct {
	YouTubeTotal *int `json:"youtube_total"`
	Rows         int  `json:"rows_received"`
	Available    int  `json:"unique_available"`
	Complete     bool `json:"complete"`
}

// YouTubeSyncRunTimeout bounds a batch across both MCP and HTTP callers.
const YouTubeSyncRunTimeout = 5 * time.Minute

type SyncReport struct {
	Counts                 map[string]PlaylistCount         `json:"playlist_counts"`
	CoverageWarnings       []string                         `json:"coverage_warnings,omitempty"`
	PlaylistsScanned       int                              `json:"playlists_scanned"`
	TotalPlaylistItems     int                              `json:"total_playlist_items"`
	AlreadyInWaveLink      int                              `json:"already_in_wavelink"`
	SkippedUnavailable     int                              `json:"skipped_unavailable"`
	SkippedChunks          int                              `json:"skipped_chunks"`
	ActiveChunks           int                              `json:"active_chunks"`
	SealedChunksThisRun    int                              `json:"sealed_chunks_this_run"`
	NewVideosAssigned      int                              `json:"new_videos_assigned"`
	ChunkSummaries         map[string][]store.PlaylistChunk `json:"chunk_summaries,omitempty"`
	ImportedCount          int                              `json:"imported_count"`
	DuplicateCount         int                              `json:"duplicate_count"`
	FailedCount            int                              `json:"failed_count"`
	PendingRemaining       int                              `json:"pending_remaining"`
	ReconciledWithWaveLink bool                             `json:"reconciled_with_wavelink"`
	FetchSources           map[string]string                `json:"fetch_sources,omitempty"`
	PlaylistErrors         []string                         `json:"playlist_errors,omitempty"`
	Results                []SyncResult                     `json:"results,omitempty"`
}

// Status describes what this specific scan confirmed.
func (r SyncReport) Status(err error) string {
	switch {
	case errors.Is(err, store.ErrYouTubeSyncBusy):
		return "busy"
	case errors.Is(err, context.DeadlineExceeded):
		return "timed_out"
	case err != nil:
		return "failed"
	case len(r.PlaylistErrors) > 0 || len(r.CoverageWarnings) > 0 || r.FailedCount > 0:
		return "partial"
	case r.PendingRemaining > 0:
		return "pending"
	case r.PlaylistsScanned == 0:
		return "no_sources"
	default:
		return "completed"
	}
}

// SyncYouTubePlaylists scans watched playlists (or a single playlistFilter) and imports new videos into WaveLink.
func SyncYouTubePlaylists(ctx context.Context, st *store.Store, yt *YouTubeClient, wl *WaveLinkClient, playlistFilter string, maxPerRun int) ([]SyncResult, error) {
	report, err := SyncYouTubePlaylistsDetailed(ctx, st, yt, wl, playlistFilter, maxPerRun)
	return report.Results, err
}

// SyncYouTubePlaylistsDetailed scans watched playlists in 10-video chunks (skipping sealed 10/10 chunks),
// reconciles active chunks against WaveLink's live catalog, and imports missing videos.
func SyncYouTubePlaylistsDetailed(ctx context.Context, st *store.Store, yt *YouTubeClient, wl *WaveLinkClient, playlistFilter string, maxNewImports int) (SyncReport, error) {
	return SyncYouTubePlaylistsWithOptions(ctx, st, yt, wl, playlistFilter, maxNewImports, false)
}

// SyncYouTubePlaylistsWithOptions scans watched playlists using persistent 10-video chunks.
// Force rescan rechecks current playlist videos against the WaveLink catalog.
func SyncYouTubePlaylistsWithOptions(ctx context.Context, st *store.Store, yt *YouTubeClient, wl *WaveLinkClient, playlistFilter string, maxNewImports int, forceRescan bool) (SyncReport, error) {
	return scanWatched(ctx, st, yt, wl, playlistFilter, maxNewImports, forceRescan, false)
}
func scanWatched(ctx context.Context, st *store.Store, yt *YouTubeClient, wl *WaveLinkClient, playlistFilter string, maxNewImports int, forceRescan, scanOnly bool) (SyncReport, error) {
	ctx, cancel := context.WithTimeout(ctx, YouTubeSyncRunTimeout)
	defer cancel()
	if !scanOnly {
		release, err := st.ClaimYouTubeSync(ctx)
		if err != nil {
			return SyncReport{}, err
		}
		defer release()
	}
	if maxNewImports <= 0 {
		maxNewImports = 15
	}
	report := SyncReport{
		Counts: make(map[string]PlaylistCount), FetchSources: make(map[string]string),
		ChunkSummaries: make(map[string][]store.PlaylistChunk),
	}
	pls, err := st.ListWatchedPlaylists(ctx)
	if err != nil {
		return report, err
	}
	var filterID string
	if strings.TrimSpace(playlistFilter) != "" {
		var filterErr error
		filterID, filterErr = store.NormalizePlaylistID(playlistFilter)
		if filterErr != nil {
			return report, filterErr
		}
	}

	var existingWL map[string]int64
	catalogFetched := false
	ensureCatalog := func() {
		if catalogFetched {
			return
		}
		catalogFetched = true
		if cat, wlErr := wl.ListAllYouTubeVideoIDs(ctx); wlErr == nil {
			existingWL = cat
			report.ReconciledWithWaveLink = true
		} else {
			existingWL = make(map[string]int64)
		}
	}

	attempts := 0
	totalCalls := 0
	var lastImportStart time.Time

	accountClients := make(map[string]*YouTubeClient)
	for _, pl := range pls {
		if !pl.Enabled {
			continue
		}
		if filterID != "" && pl.PlaylistID != filterID {
			continue
		}
		report.PlaylistsScanned++

		client := yt
		if strings.HasPrefix(pl.PlaylistID, "likes-") && (pl.AccountID == "" || pl.SourcePlaylistID == "") {
			report.PlaylistErrors = append(report.PlaylistErrors, fmt.Sprintf("%s: thiếu liên kết tài khoản hoặc playlist YouTube; hãy chọn lại nguồn trong /yt-watch", pl.PlaylistID))
			continue
		}
		if pl.AccountID != "" {
			client = accountClients[pl.AccountID]
			if client == nil {
				auth, err := yt.vault.GetYouTubeAccount(pl.AccountID)
				if err != nil {
					report.PlaylistErrors = append(report.PlaylistErrors, fmt.Sprintf("%s: %v", pl.PlaylistID, err))
					continue
				}
				client = yt.WithAccount(auth)
				accountClients[pl.AccountID] = client
			}
		}
		sourceID := pl.SourcePlaylistID
		if sourceID == "" {
			sourceID = pl.PlaylistID
		}
		fetchRes, fetchErr := client.FetchPlaylistItemsDetailed(ctx, sourceID, 0)
		if fetchErr != nil {
			report.PlaylistErrors = append(report.PlaylistErrors, fmt.Sprintf("%s: %v", pl.PlaylistID, fetchErr))
			continue
		}
		likes := sourceID == "LL" && pl.AccountID != ""
		if likes && fetchRes.Expected != nil && len(fetchRes.Items) < *fetchRes.Expected {
			if err := client.recoverRatedLikes(ctx, st, pl.PlaylistID, &fetchRes); err != nil {
				report.CoverageWarnings = append(report.CoverageWarnings, pl.PlaylistID+" chưa kiểm tra được lượt thích đã lưu: "+err.Error())
			}
		}
		srcInfo := fetchRes.Source
		if warning := fetchRes.coverageWarning(); warning != "" {
			report.CoverageWarnings = append(report.CoverageWarnings, pl.PlaylistID+" "+warning)
		}
		if fetchRes.OAuthError != "" {
			srcInfo += " (oauth_err: " + fetchRes.OAuthError + ")"
		}
		report.FetchSources[pl.PlaylistID] = srcInfo
		report.TotalPlaylistItems += len(fetchRes.Items)
		report.SkippedUnavailable += fetchRes.SkippedUnavailable
		report.Counts[pl.PlaylistID] = PlaylistCount{YouTubeTotal: fetchRes.Expected, Rows: fetchRes.Rows, Available: len(fetchRes.Items), Complete: fetchRes.coverageWarning() == ""}
		if scanOnly {
			continue
		}

		// Reconcile every live like, even in sealed chunks. A stale local row is
		// neither proof of membership nor proof the audio still exists.
		reconcile := forceRescan || likes
		if likes && len(fetchRes.Items) > 0 {
			ensureCatalog()
			if !report.ReconciledWithWaveLink {
				report.PlaylistErrors = append(report.PlaylistErrors, pl.PlaylistID+" không đọc được WaveLink, hoãn import để tránh trùng")
				report.PendingRemaining += len(fetchRes.Items)
				continue
			}
		}
		plTitle := pl.Title
		if plTitle == "" {
			plTitle = fetchRes.Title
		}

		currentVideos := make(map[string]struct{}, len(fetchRes.Items))
		chunkInputs := make([]store.PlaylistChunkItem, 0, len(fetchRes.Items))
		for _, it := range fetchRes.Items {
			currentVideos[it.VideoID] = struct{}{}
			chunkInputs = append(chunkInputs, store.PlaylistChunkItem{
				VideoID:      it.VideoID,
				Title:        it.Title,
				ChannelTitle: it.ChannelTitle,
				URL:          it.URL,
			})
		}
		if assigned, err := st.AssignVideosToPlaylistChunks(ctx, pl.PlaylistID, chunkInputs, store.DefaultYTChunkCapacity); err == nil {
			report.NewVideosAssigned += assigned
		} else {
			report.PlaylistErrors = append(report.PlaylistErrors, fmt.Sprintf("%s assign chunks: %v", pl.PlaylistID, err))
			continue
		}

		chunks, err := st.ListPlaylistChunks(ctx, pl.PlaylistID, false)
		if err != nil {
			report.PlaylistErrors = append(report.PlaylistErrors, fmt.Sprintf("%s chunks: %v", pl.PlaylistID, err))
			continue
		}

		for _, ch := range chunks {
			// Full 10/10 synced chunk with skip=true is skipped immediately in O(1) without querying WaveLink.
			if ch.Skip && !reconcile {
				report.SkippedChunks++
				continue
			}

			report.ActiveChunks++
			chItems, err := st.ListPlaylistChunkItems(ctx, pl.PlaylistID, ch.ChunkIndex)
			if err != nil {
				report.PlaylistErrors = append(report.PlaylistErrors, fmt.Sprintf("%s chunk#%d: %v", pl.PlaylistID, ch.ChunkIndex, err))
				continue
			}

			needsCatalogCheck := reconcile
			if !needsCatalogCheck {
				for _, it := range chItems {
					if _, current := currentVideos[it.VideoID]; current && it.Status != "imported" && it.Status != "duplicate" {
						needsCatalogCheck = true
						break
					}
				}
			}
			if needsCatalogCheck {
				ensureCatalog()
			}

			for _, item := range chItems {
				// Chunk records also contain videos removed from the source since an earlier sync.
				if _, current := currentVideos[item.VideoID]; !current {
					continue
				}
				if !reconcile && (item.Status == "imported" || item.Status == "duplicate") {
					report.AlreadyInWaveLink++
					continue
				}

				if report.ReconciledWithWaveLink {
					if audioID, exists := existingWL[item.VideoID]; exists {
						report.AlreadyInWaveLink++
						_ = st.UpdatePlaylistChunkItemStatus(ctx, pl.PlaylistID, item.VideoID, "imported", audioID)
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
						_ = st.UpdatePlaylistChunkItemStatus(ctx, pl.PlaylistID, item.VideoID, "imported", item.WaveLinkAudioID)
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
				chunkStatus := "failed"
				var chunkAudioID int64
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
					chunkStatus = "duplicate"
					chunkAudioID = impRes.AudioID
					sr.Status = "duplicate"
					sr.WaveLinkAudioID = impRes.AudioID
					sr.CategoryName = impRes.CategoryName
					sr.Tags = impRes.Tags
					sr.WebURL = impRes.WebURL
					if existingWL != nil {
						existingWL[item.VideoID] = impRes.AudioID
					}
					report.DuplicateCount++
				} else {
					rec.Status = "imported"
					rec.WaveLinkAudioID = impRes.AudioID
					chunkStatus = "imported"
					chunkAudioID = impRes.AudioID
					sr.Status = "imported"
					sr.WaveLinkAudioID = impRes.AudioID
					sr.CategoryName = impRes.CategoryName
					sr.Tags = impRes.Tags
					sr.WebURL = impRes.WebURL
					if existingWL != nil {
						existingWL[item.VideoID] = impRes.AudioID
					}
					attempts++
					report.ImportedCount++
				}
				_ = st.UpdatePlaylistChunkItemStatus(ctx, pl.PlaylistID, item.VideoID, chunkStatus, chunkAudioID)
				_ = st.RecordImportedVideo(ctx, rec)
				report.Results = append(report.Results, sr)
			}

			updatedCh, recErr := st.RecomputePlaylistChunkState(ctx, pl.PlaylistID, ch.ChunkIndex)
			if recErr == nil && !ch.Skip && updatedCh.Skip {
				report.SealedChunksThisRun++
			}
		}

		if finalChunks, err := st.ListPlaylistChunks(ctx, pl.PlaylistID, false); err == nil {
			report.ChunkSummaries[pl.PlaylistID] = finalChunks
		}
	}
	if !scanOnly {
		saveLastSyncSummary(ctx, st, report, ctx.Err())
	}
	return report, ctx.Err()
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
