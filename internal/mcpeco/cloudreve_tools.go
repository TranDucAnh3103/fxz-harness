package mcpeco

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tranducanh3103/harness-agent/internal/mcpproto"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

func requireCloudreveFreshPIN(v *vault.Vault, pin, purpose string) (bool, string) {
	if v == nil {
		return false, "vault chưa khởi tạo"
	}
	if strings.TrimSpace(pin) != "" {
		if _, err := v.VerifyFreshSensitivePIN("owner", pin, purpose); err != nil {
			return false, err.Error()
		}
		return true, ""
	}
	if _, ok, err := v.HasFreshSensitiveApproval("owner"); err != nil {
		return false, err.Error()
	} else if ok {
		return true, ""
	}
	return false, "yêu cầu xác thực Root PIN 6 số còn hạn 5 phút (/sec-verify-pin) cho thao tác phá hủy trên Cloudreve"
}

func registerCloudreveTools(srv *mcpproto.Server, cr *CloudreveClient, v *vault.Vault) {
	// --- Cloudreve (self-hosted project/work document storage) ---
	srv.Register(mcpproto.Tool{
		Name:        "cr_status",
		Description: "Cloudreve connection status, version, user quota capacity, and web/Tailscale URLs.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
			out := map[string]any{
				"web_url":       CloudreveWebURL,
				"tailscale_url": CloudreveTailscaleURL,
				"role":          "Kho lưu trữ tài liệu, file, folder công việc & dự án (ảnh/video cá nhân giữ ở MediaVault :8092)",
			}
			if ver, err := cr.Ping(ctx); err == nil {
				out["reachable"] = true
				out["version"] = ver
			} else {
				out["reachable"] = false
				out["ping_error"] = err.Error()
			}
			if v != nil {
				if acc, err := v.GetCloudreveAccountSafe(); err == nil {
					out["connected"] = true
					out["account"] = acc
				} else {
					out["connected"] = false
				}
			}
			if capRes, err := cr.GetCapacity(ctx); err == nil {
				out["capacity"] = capRes
			} else {
				out["capacity_error"] = err.Error()
			}
			return marshalJSON(out)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "cr_list_storage_pools",
		Description: "List Cloudreve isolated storage pools (admin read-only).",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
			data, err := cr.ListStoragePools(ctx)
			if err != nil {
				return "", err
			}
			return string(data), nil
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "cr_list_dir",
		Description: "List files and folders inside a Cloudreve directory path (e.g. '/', '/01-Tai-Lieu').",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":      map[string]any{"type": "string", "description": "Folder path (default '/')"},
				"page":      map[string]any{"type": "integer"},
				"page_size": map[string]any{"type": "integer"},
				"order_by":  map[string]any{"type": "string"},
				"order_dir": map[string]any{"type": "string", "enum": []string{"asc", "desc"}},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Path     string `json:"path"`
				Page     int    `json:"page"`
				PageSize int    `json:"page_size"`
				OrderBy  string `json:"order_by"`
				OrderDir string `json:"order_dir"`
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			res, err := cr.ListDir(ctx, in.Path, in.Page, in.PageSize, in.OrderBy, in.OrderDir)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "cr_search_files",
		Description: "Search Cloudreve files/folders by keyword (uses FTS if enabled, else bounded BFS name scan).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"query"},
			"properties": map[string]any{
				"query":  map[string]any{"type": "string"},
				"offset": map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Query  string `json:"query"`
				Offset int    `json:"offset"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			items, mode, err := cr.SearchFiles(ctx, in.Query, in.Offset)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"mode": mode, "count": len(items), "items": items})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "cr_get_file_info",
		Description: "Get extended metadata and folder summary for a Cloudreve file/folder (blocked for /99-Rieng-Tu).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"path"},
			"properties": map[string]any{
				"path": map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Path string `json:"path"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			data, err := cr.GetFileInfo(ctx, in.Path)
			if err != nil {
				return "", err
			}
			return string(data), nil
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "cr_create_folder",
		Description: "Create a folder in Cloudreve (idempotent).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"path"},
			"properties": map[string]any{
				"path": map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Path string `json:"path"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			item, err := cr.CreateFolder(ctx, in.Path)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"created": true, "folder": item})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "cr_rename_file",
		Description: "Rename a file or folder in Cloudreve.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"path", "new_name"},
			"properties": map[string]any{
				"path":     map[string]any{"type": "string"},
				"new_name": map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Path    string `json:"path"`
				NewName string `json:"new_name"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			item, err := cr.RenameFile(ctx, in.Path, in.NewName)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"renamed": true, "item": item})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "cr_move_or_copy",
		Description: "Move or copy one or more files/folders into dst folder in Cloudreve.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"paths", "dst"},
			"properties": map[string]any{
				"paths": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"dst":   map[string]any{"type": "string"},
				"copy":  map[string]any{"type": "boolean"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Paths []string `json:"paths"`
				Dst   string   `json:"dst"`
				Copy  bool     `json:"copy"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if err := cr.MoveOrCopy(ctx, in.Paths, in.Dst, in.Copy); err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"ok": true, "copied": in.Copy, "dst": in.Dst, "count": len(in.Paths)})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "cr_get_download_url",
		Description: "Get a signed temporary preview/download URL for a Cloudreve file (blocked for /99-Rieng-Tu).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"path"},
			"properties": map[string]any{
				"path":     map[string]any{"type": "string"},
				"download": map[string]any{"type": "boolean"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Path     string `json:"path"`
				Download bool   `json:"download"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			u, exp, err := cr.GetDownloadURL(ctx, in.Path, in.Download)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"url": u, "expires": exp, "tailscale_url": CloudreveTailscaleURL})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "cr_upload_from_local",
		Description: "Stream-upload a file from an allowlisted local staging directory into Cloudreve.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"local_path", "dst_dir"},
			"properties": map[string]any{
				"local_path": map[string]any{"type": "string"},
				"dst_dir":    map[string]any{"type": "string"},
				"name":       map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				LocalPath string `json:"local_path"`
				DstDir    string `json:"dst_dir"`
				Name      string `json:"name"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			item, err := cr.UploadFromLocal(ctx, in.LocalPath, in.DstDir, in.Name)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"uploaded": true, "file": item})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "cr_upload_from_url",
		Description: "Fetch a public HTTP(S) URL (SSRF-guarded, max 50 MiB) and upload it into Cloudreve.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"url", "dst_dir"},
			"properties": map[string]any{
				"url":     map[string]any{"type": "string"},
				"dst_dir": map[string]any{"type": "string"},
				"name":    map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				URL    string `json:"url"`
				DstDir string `json:"dst_dir"`
				Name   string `json:"name"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			item, err := cr.UploadFromURL(ctx, in.URL, in.DstDir, in.Name, CloudreveMaxURLBytes)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"uploaded": true, "file": item})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "cr_create_share",
		Description: "Create a Cloudreve share link (blocked for /99-Rieng-Tu). Recommend setting password or expire_seconds.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"path"},
			"properties": map[string]any{
				"path":           map[string]any{"type": "string"},
				"password":       map[string]any{"type": "string"},
				"expire_seconds": map[string]any{"type": "integer"},
				"downloads":      map[string]any{"type": "integer"},
				"note":           map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Path          string `json:"path"`
				Password      string `json:"password"`
				ExpireSeconds int    `json:"expire_seconds"`
				Downloads     int    `json:"downloads"`
				Note          string `json:"note"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			link, err := cr.CreateShare(ctx, in.Path, in.Password, in.ExpireSeconds, in.Downloads, in.Note)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"created": true, "url": link, "path": in.Path})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "cr_list_shares",
		Description: "List active Cloudreve share links.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"page_size": map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				PageSize int `json:"page_size"`
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			shares, err := cr.ListShares(ctx, in.PageSize)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"count": len(shares), "shares": shares})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "cr_delete_share",
		Description: "Delete/revoke a Cloudreve share link by ID.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"share_id"},
			"properties": map[string]any{
				"share_id": map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				ShareID string `json:"share_id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if err := cr.DeleteShare(ctx, in.ShareID); err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"deleted": true, "share_id": in.ShareID})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "cr_delete_files",
		Description: "Soft-delete Cloudreve files/folders to Trash (skip_soft_delete=true requires fresh Root PIN).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"paths"},
			"properties": map[string]any{
				"paths":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"skip_soft_delete": map[string]any{"type": "boolean"},
				"pin":              map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Paths          []string `json:"paths"`
				SkipSoftDelete bool     `json:"skip_soft_delete"`
				PIN            string   `json:"pin"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if in.SkipSoftDelete {
				if ok, reason := requireCloudreveFreshPIN(v, in.PIN, "cr_delete_files hard delete"); !ok {
					return marshalJSON(map[string]any{
						"blocked_requires_pin": true,
						"reason":               reason,
						"instruction":          "Xác thực Root PIN 6 số qua /sec-verify-pin trước khi xóa vĩnh viễn trên Cloudreve.",
					})
				}
			}
			if err := cr.DeleteFiles(ctx, in.Paths, in.SkipSoftDelete); err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{
				"deleted":      true,
				"soft_deleted": !in.SkipSoftDelete,
				"count":        len(in.Paths),
				"restore_hint": "Có thể khôi phục bằng cr_restore_files nếu chưa xóa vĩnh viễn.",
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "cr_restore_files",
		Description: "Restore soft-deleted Cloudreve files/folders from Trash.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"paths"},
			"properties": map[string]any{
				"paths": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Paths []string `json:"paths"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if err := cr.RestoreFiles(ctx, in.Paths); err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"restored": true, "count": len(in.Paths)})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "cr_empty_trash",
		Description: "ROOT-PIN-GATED: Permanently empty the Cloudreve Trash bin.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"pin": map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				PIN string `json:"pin"`
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", fmt.Errorf("invalid arguments: %w", err)
				}
			}
			if ok, reason := requireCloudreveFreshPIN(v, in.PIN, "cr_empty_trash"); !ok {
				return marshalJSON(map[string]any{
					"blocked_requires_pin": true,
					"reason":               reason,
					"instruction":          "Xác thực Root PIN 6 số qua /sec-verify-pin trước khi dọn sạch Thùng rác Cloudreve.",
				})
			}
			if err := cr.EmptyTrash(ctx); err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"emptied": true})
		},
	})
}
