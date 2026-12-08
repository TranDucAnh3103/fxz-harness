package mcpeco

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// WaveLinkAdminAudioQuery holds filters for GET /api/v1/admin/audios.
type WaveLinkAdminAudioQuery struct {
	Query      string
	Status     string
	Stream     string
	Access     string
	Tag        string
	CategoryID uint
	Source     string
	Sort       string
	Page       int
	PageSize   int
}

// WaveLinkAudioUpdateOptions holds metadata fields for updating or refreshing an audio.
type WaveLinkAudioUpdateOptions struct {
	Action               string // optional: "update" (default), "refresh", "check_stream"
	Title                string
	Author               *string
	Description          *string
	CategoryID           uint
	Tags                 []string
	Status               string // ACTIVE | HIDDEN
	IsVIPOnly            *bool
	FreeEpisodesCount    *int
	YoutubeURL           string
	YoutubeVideoID       string
	ThumbnailURL         *string
	TotalDurationSeconds *int
}

// WaveLinkBulkAudiosRequest captures bulk moderation/classification parameters.
type WaveLinkBulkAudiosRequest struct {
	IDs        []uint
	Action     string // hide | show | vip | free | set_category | add_tag | reclassify | delete | reclassify_all | check_streams
	CategoryID uint
	Tag        string
	Status     string
	Stream     string
	Access     string
	Source     string
	Query      string
}

// WaveLinkManageUserOptions captures parameters for admin user moderation actions.
type WaveLinkManageUserOptions struct {
	Days     int
	Reason   string
	Password string
	Title    string
	Message  string
	Link     string
}

// WaveLinkSettingsPatch merges partial site settings into GET /api/v1/admin/settings.
type WaveLinkSettingsPatch struct {
	FreeImportDailyLimit *int
	AllowUserImport      *bool
	AllowGuestChat       *bool
	MaintenanceMode      *bool
	MaintenanceMessage   *string
	ApkArm64URL          *string
	ApkAllCPUURL         *string
}

// WaveLinkTaxonomyOptions holds category/tag create, update, or merge parameters.
type WaveLinkTaxonomyOptions struct {
	ID          uint
	SourceID    uint
	SourceIDs   []uint
	TargetID    uint
	Name        string
	Slug        string
	Description string
	Color       string
}

func (c *WaveLinkClient) checkFreshSensitivePIN(pin, purpose string) map[string]any {
	if c == nil || c.vault == nil {
		return map[string]any{
			"blocked_requires_pin": true,
			"reason":               "Vault bảo mật chưa khởi tạo nên từ chối thao tác quản trị nhạy cảm.",
		}
	}
	if strings.TrimSpace(pin) != "" {
		if _, err := c.vault.VerifyFreshSensitivePIN("owner", pin, purpose); err != nil {
			return map[string]any{
				"blocked_requires_pin": true,
				"reason":               err.Error(),
				"instruction":          "Mã PIN chưa đúng hoặc chưa đặt. Dùng /sec-verify-pin trên Discord hoặc truyền mã PIN 6 số hợp lệ.",
			}
		}
		return nil
	}
	if _, ok, err := c.vault.HasFreshSensitiveApproval("owner"); err == nil && ok {
		return nil
	}
	return map[string]any{
		"blocked_requires_pin": true,
		"reason":               "Thao tác quản trị nhạy cảm trên WaveLink yêu cầu Root PIN 6 số còn hạn 5 phút.",
		"instruction":          "Xác thực bằng /sec-verify-pin trên Discord hoặc truyền tham số pin 6 số rồi thực hiện lại.",
	}
}

func decodeWaveLinkEnvelope(raw []byte) any {
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		return strings.TrimSpace(string(raw))
	}
	if d, ok := env["data"]; ok && d != nil {
		return d
	}
	return env
}

func normalizePageParams(page, pageSize int) (int, int) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	} else if pageSize > 50 {
		pageSize = 50
	}
	return page, pageSize
}

// AdminDashboard retrieves the admin overview dashboard and optionally stream/import stats.
func (c *WaveLinkClient) AdminDashboard(ctx context.Context, includeStream bool) (map[string]any, error) {
	dashRaw, err := c.doRequest(ctx, http.MethodGet, "/api/v1/admin/dashboard", nil, true)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"dashboard": decodeWaveLinkEnvelope(dashRaw),
	}
	if includeStream {
		if streamRaw, sErr := c.doRequest(ctx, http.MethodGet, "/api/v1/admin/stream/status", nil, true); sErr == nil {
			out["stream_status"] = decodeWaveLinkEnvelope(streamRaw)
		}
		if impRaw, iErr := c.doRequest(ctx, http.MethodGet, "/api/v1/admin/imports/stats", nil, true); iErr == nil {
			out["import_stats"] = decodeWaveLinkEnvelope(impRaw)
		}
	}
	return out, nil
}

// AdminListAudios queries /api/v1/admin/audios and compacts item payloads while preserving counts & pagination.
func (c *WaveLinkClient) AdminListAudios(ctx context.Context, opts WaveLinkAdminAudioQuery) (string, error) {
	page, pageSize := normalizePageParams(opts.Page, opts.PageSize)
	q := url.Values{}
	q.Set("page", fmt.Sprintf("%d", page))
	q.Set("pageSize", fmt.Sprintf("%d", pageSize))
	if s := strings.TrimSpace(opts.Query); s != "" {
		q.Set("q", s)
	}
	if s := strings.TrimSpace(opts.Status); s != "" {
		q.Set("status", strings.ToUpper(s))
	}
	if s := strings.TrimSpace(opts.Stream); s != "" {
		q.Set("stream", strings.ToUpper(s))
	}
	if s := strings.TrimSpace(opts.Access); s != "" {
		q.Set("access", strings.ToLower(s))
	}
	if s := strings.TrimSpace(opts.Tag); s != "" {
		q.Set("tag", s)
	}
	if opts.CategoryID > 0 {
		q.Set("categoryId", fmt.Sprintf("%d", opts.CategoryID))
	}
	if s := strings.TrimSpace(opts.Source); s != "" {
		q.Set("source", strings.ToLower(s))
	}
	if s := strings.TrimSpace(opts.Sort); s != "" {
		q.Set("sort", strings.ToLower(s))
	}

	raw, err := c.doRequest(ctx, http.MethodGet, "/api/v1/admin/audios?"+q.Encode(), nil, true)
	if err != nil {
		return "", err
	}

	var env map[string]any
	if err := json.Unmarshal(raw, &env); err == nil {
		if dataMap, ok := env["data"].(map[string]any); ok {
			dataBytes, err := json.Marshal(dataMap)
			if err == nil {
				return CompactWaveLinkAudioListJSON(dataBytes), nil
			}
		}
	}
	return CompactWaveLinkAudioListJSON(raw), nil
}

func stripPasswordFields(v any) {
	switch x := v.(type) {
	case map[string]any:
		delete(x, "passwordHash")
		delete(x, "password_hash")
		delete(x, "PasswordHash")
		for _, child := range x {
			stripPasswordFields(child)
		}
	case []any:
		for _, child := range x {
			stripPasswordFields(child)
		}
	}
}

// AdminListUsers queries /api/v1/admin/users with defensive credential stripping.
func (c *WaveLinkClient) AdminListUsers(ctx context.Context, query, filter, sortBy string, page, pageSize int) (string, error) {
	page, pageSize = normalizePageParams(page, pageSize)
	q := url.Values{}
	q.Set("page", fmt.Sprintf("%d", page))
	q.Set("pageSize", fmt.Sprintf("%d", pageSize))
	if s := strings.TrimSpace(query); s != "" {
		q.Set("q", s)
	}
	if s := strings.TrimSpace(filter); s != "" {
		q.Set("filter", strings.ToLower(s))
	}
	if s := strings.TrimSpace(sortBy); s != "" {
		q.Set("sort", strings.ToLower(s))
	}
	raw, err := c.doRequest(ctx, http.MethodGet, "/api/v1/admin/users?"+q.Encode(), nil, true)
	if err != nil {
		return "", err
	}
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return string(raw), nil
	}
	stripPasswordFields(parsed)
	out, err := json.Marshal(parsed)
	if err != nil {
		return string(raw), nil
	}
	return string(out), nil
}

// AdminListOrders queries /api/v1/admin/orders.
func (c *WaveLinkClient) AdminListOrders(ctx context.Context, query, status string, page, pageSize int) (string, error) {
	page, pageSize = normalizePageParams(page, pageSize)
	q := url.Values{}
	q.Set("page", fmt.Sprintf("%d", page))
	q.Set("pageSize", fmt.Sprintf("%d", pageSize))
	if s := strings.TrimSpace(query); s != "" {
		q.Set("q", s)
	}
	if s := strings.TrimSpace(status); s != "" {
		q.Set("status", strings.ToUpper(s))
	}
	raw, err := c.doRequest(ctx, http.MethodGet, "/api/v1/admin/orders?"+q.Encode(), nil, true)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// AdminListTickets queries /api/v1/admin/tickets.
func (c *WaveLinkClient) AdminListTickets(ctx context.Context, query, status, kind string, page, pageSize int) (string, error) {
	page, pageSize = normalizePageParams(page, pageSize)
	q := url.Values{}
	q.Set("page", fmt.Sprintf("%d", page))
	q.Set("pageSize", fmt.Sprintf("%d", pageSize))
	if s := strings.TrimSpace(query); s != "" {
		q.Set("q", s)
	}
	if s := strings.TrimSpace(status); s != "" {
		q.Set("status", strings.ToUpper(s))
	}
	if s := strings.TrimSpace(kind); s != "" {
		q.Set("kind", strings.ToUpper(s))
	}
	raw, err := c.doRequest(ctx, http.MethodGet, "/api/v1/admin/tickets?"+q.Encode(), nil, true)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// AdminListTaxonomy lists categories and tags with authenticated admin visibility.
func (c *WaveLinkClient) AdminListTaxonomy(ctx context.Context, includeHidden bool) (map[string]any, error) {
	catPath := "/api/v1/categories"
	if includeHidden {
		catPath += "?includeHidden=true"
	}
	catRaw, err := c.doRequest(ctx, http.MethodGet, catPath, nil, true)
	if err != nil {
		return nil, err
	}
	tagRaw, err := c.doRequest(ctx, http.MethodGet, "/api/v1/tags", nil, true)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"categories": decodeWaveLinkEnvelope(catRaw),
		"tags":       decodeWaveLinkEnvelope(tagRaw),
	}, nil
}

// AdminGetSystem reads WaveLink settings, stream extractor/cache status, APK links, and/or audit logs.
func (c *WaveLinkClient) AdminGetSystem(ctx context.Context, section, auditQuery string, page, pageSize int) (map[string]any, error) {
	sec := strings.ToLower(strings.TrimSpace(section))
	if sec == "" {
		sec = "all"
	}
	out := make(map[string]any)
	fetch := func(key, path string) error {
		raw, err := c.doRequest(ctx, http.MethodGet, path, nil, true)
		if err != nil {
			return err
		}
		out[key] = decodeWaveLinkEnvelope(raw)
		return nil
	}

	switch sec {
	case "settings":
		if err := fetch("settings", "/api/v1/admin/settings"); err != nil {
			return nil, err
		}
	case "stream":
		if err := fetch("stream", "/api/v1/admin/stream/status"); err != nil {
			return nil, err
		}
	case "apk":
		if err := fetch("apk_links", "/api/v1/admin/apk-links"); err != nil {
			return nil, err
		}
	case "audit":
		page, pageSize = normalizePageParams(page, pageSize)
		q := url.Values{}
		q.Set("page", fmt.Sprintf("%d", page))
		q.Set("pageSize", fmt.Sprintf("%d", pageSize))
		if s := strings.TrimSpace(auditQuery); s != "" {
			q.Set("q", s)
		}
		if err := fetch("audit_logs", "/api/v1/admin/audit-logs?"+q.Encode()); err != nil {
			return nil, err
		}
	case "all":
		if err := fetch("settings", "/api/v1/admin/settings"); err != nil {
			return nil, err
		}
		if err := fetch("stream", "/api/v1/admin/stream/status"); err != nil {
			return nil, err
		}
		if err := fetch("apk_links", "/api/v1/admin/apk-links"); err != nil {
			return nil, err
		}
		page, pageSize = normalizePageParams(page, pageSize)
		q := url.Values{}
		q.Set("page", fmt.Sprintf("%d", page))
		q.Set("pageSize", fmt.Sprintf("%d", pageSize))
		if s := strings.TrimSpace(auditQuery); s != "" {
			q.Set("q", s)
		}
		if err := fetch("audit_logs", "/api/v1/admin/audit-logs?"+q.Encode()); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("section %q không hợp lệ (chọn: settings, stream, audit, apk, all)", section)
	}
	return out, nil
}

// UpdateAudio updates audio metadata, triggers YouTube refresh, or probes stream health.
func (c *WaveLinkClient) UpdateAudio(ctx context.Context, audioID int64, opts WaveLinkAudioUpdateOptions) (string, error) {
	if audioID <= 0 {
		return "", errors.New("audio_id must be positive")
	}
	action := strings.ToLower(strings.TrimSpace(opts.Action))
	if action == "" {
		action = "update"
	}
	switch action {
	case "refresh":
		raw, err := c.doRequest(ctx, http.MethodPost, fmt.Sprintf("/api/v1/audios/%d/refresh", audioID), map[string]any{}, true)
		if err != nil {
			return "", err
		}
		return string(raw), nil
	case "check_stream":
		raw, err := c.doRequest(ctx, http.MethodPost, fmt.Sprintf("/api/v1/audios/%d/check-stream", audioID), map[string]any{}, true)
		if err != nil {
			return "", err
		}
		return string(raw), nil
	case "update":
	default:
		return "", fmt.Errorf("action %q không hợp lệ (chọn: update, refresh, check_stream)", opts.Action)
	}

	payload := map[string]any{}
	if t := strings.TrimSpace(opts.Title); t != "" {
		payload["title"] = t
	}
	if opts.Author != nil {
		payload["author"] = strings.TrimSpace(*opts.Author)
	}
	if opts.Description != nil {
		payload["description"] = *opts.Description
	}
	if opts.CategoryID > 0 {
		payload["categoryId"] = opts.CategoryID
	}
	if opts.Tags != nil {
		payload["tags"] = opts.Tags
	}
	if st := strings.ToUpper(strings.TrimSpace(opts.Status)); st != "" {
		if st != "ACTIVE" && st != "HIDDEN" {
			return "", fmt.Errorf("status %q không hợp lệ (ACTIVE hoặc HIDDEN)", opts.Status)
		}
		payload["status"] = st
	}
	if opts.IsVIPOnly != nil {
		payload["isVipOnly"] = *opts.IsVIPOnly
	}
	if opts.FreeEpisodesCount != nil {
		payload["freeEpisodesCount"] = *opts.FreeEpisodesCount
	}
	if s := strings.TrimSpace(opts.YoutubeURL); s != "" {
		payload["youtubeUrl"] = s
	}
	if s := strings.TrimSpace(opts.YoutubeVideoID); s != "" {
		payload["youtubeVideoId"] = s
	}
	if opts.ThumbnailURL != nil {
		payload["thumbnailUrl"] = strings.TrimSpace(*opts.ThumbnailURL)
	}
	if opts.TotalDurationSeconds != nil && *opts.TotalDurationSeconds > 0 {
		payload["totalDurationSeconds"] = *opts.TotalDurationSeconds
	}
	if len(payload) == 0 {
		return "", errors.New("cần truyền ít nhất 1 trường cập nhật cho audio")
	}
	raw, err := c.doRequest(ctx, http.MethodPut, fmt.Sprintf("/api/v1/audios/%d", audioID), payload, true)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// DeleteAudio permanently deletes an audio and its related episodes via DELETE /api/v1/audios/:id.
func (c *WaveLinkClient) DeleteAudio(ctx context.Context, audioID int64) (string, error) {
	if audioID <= 0 {
		return "", errors.New("audio_id must be positive")
	}
	raw, err := c.doRequest(ctx, http.MethodDelete, fmt.Sprintf("/api/v1/audios/%d", audioID), nil, true)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// AdminBulkAudios runs bulk moderation, reclassify-all, or batch stream checks.
func (c *WaveLinkClient) AdminBulkAudios(ctx context.Context, req WaveLinkBulkAudiosRequest) (string, error) {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case "hide", "show", "vip", "free", "set_category", "add_tag", "reclassify", "delete":
		if len(req.IDs) == 0 {
			return "", errors.New("ids là bắt buộc cho thao tác bulk")
		}
		if len(req.IDs) > 200 {
			return "", errors.New("tối đa 200 audio mỗi lần")
		}
		payload := map[string]any{
			"ids":    req.IDs,
			"action": action,
		}
		if action == "set_category" {
			if req.CategoryID == 0 {
				return "", errors.New("category_id là bắt buộc cho action set_category")
			}
			payload["categoryId"] = req.CategoryID
		}
		if action == "add_tag" {
			tag := strings.TrimSpace(req.Tag)
			if tag == "" {
				return "", errors.New("tag là bắt buộc cho action add_tag")
			}
			payload["tag"] = tag
		}
		raw, err := c.doRequest(ctx, http.MethodPost, "/api/v1/admin/audios/bulk", payload, true)
		if err != nil {
			return "", err
		}
		return string(raw), nil

	case "reclassify_all":
		payload := map[string]any{}
		if len(req.IDs) > 0 {
			payload["ids"] = req.IDs
		}
		if s := strings.TrimSpace(req.Status); s != "" {
			payload["status"] = strings.ToUpper(s)
		}
		if s := strings.TrimSpace(req.Stream); s != "" {
			payload["stream"] = strings.ToUpper(s)
		}
		if s := strings.TrimSpace(req.Access); s != "" {
			payload["access"] = strings.ToLower(s)
		}
		if s := strings.TrimSpace(req.Tag); s != "" {
			payload["tag"] = s
		}
		if req.CategoryID > 0 {
			payload["categoryId"] = req.CategoryID
		}
		if s := strings.TrimSpace(req.Source); s != "" {
			payload["source"] = strings.ToLower(s)
		}
		if s := strings.TrimSpace(req.Query); s != "" {
			payload["q"] = s
		}
		raw, err := c.doRequest(ctx, http.MethodPost, "/api/v1/admin/audios/reclassify-all", payload, true)
		if err != nil {
			return "", err
		}
		return string(raw), nil

	case "check_streams":
		payload := map[string]any{}
		if len(req.IDs) > 0 {
			payload["ids"] = req.IDs
		}
		raw, err := c.doRequest(ctx, http.MethodPost, "/api/v1/admin/audios/check-streams", payload, true)
		if err != nil {
			return "", err
		}
		return string(raw), nil

	default:
		return "", fmt.Errorf("action %q không hợp lệ", req.Action)
	}
}

// AdminManageUser runs VIP, ban, notify, password reset, or delete operations for a user.
func (c *WaveLinkClient) AdminManageUser(ctx context.Context, userID uint, action string, opts WaveLinkManageUserOptions) (string, error) {
	if userID == 0 {
		return "", errors.New("user_id must be positive")
	}
	act := strings.ToLower(strings.TrimSpace(action))
	var (
		raw []byte
		err error
	)
	switch act {
	case "grant_vip":
		if opts.Days < 1 {
			return "", errors.New("days phải >= 1")
		}
		raw, err = c.doRequest(ctx, http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/vip", userID), map[string]any{"days": opts.Days}, true)
	case "revoke_vip":
		raw, err = c.doRequest(ctx, http.MethodDelete, fmt.Sprintf("/api/v1/admin/users/%d/vip", userID), nil, true)
	case "ban":
		raw, err = c.doRequest(ctx, http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/ban", userID), map[string]any{"reason": strings.TrimSpace(opts.Reason)}, true)
	case "unban":
		raw, err = c.doRequest(ctx, http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/unban", userID), map[string]any{}, true)
	case "notify":
		title := strings.TrimSpace(opts.Title)
		msg := strings.TrimSpace(opts.Message)
		if title == "" || msg == "" {
			return "", errors.New("title và message là bắt buộc khi gửi thông báo cho user")
		}
		raw, err = c.doRequest(ctx, http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/notify", userID), map[string]any{
			"title":   title,
			"message": msg,
			"link":    strings.TrimSpace(opts.Link),
		}, true)
	case "reset_password":
		if len(opts.Password) < 6 {
			return "", errors.New("mật khẩu mới phải có ít nhất 6 ký tự")
		}
		raw, err = c.doRequest(ctx, http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/password", userID), map[string]any{"password": opts.Password}, true)
	case "delete":
		raw, err = c.doRequest(ctx, http.MethodDelete, fmt.Sprintf("/api/v1/admin/users/%d", userID), nil, true)
	default:
		return "", fmt.Errorf("action %q không hợp lệ (chọn: grant_vip, revoke_vip, ban, unban, notify, reset_password, delete)", action)
	}
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// AdminManageOrder confirms, cancels, or refunds a membership order by code.
func (c *WaveLinkClient) AdminManageOrder(ctx context.Context, orderCode, action string) (string, error) {
	code := strings.TrimSpace(orderCode)
	if code == "" {
		return "", errors.New("order_code is required")
	}
	act := strings.ToLower(strings.TrimSpace(action))
	switch act {
	case "confirm", "cancel", "refund":
	default:
		return "", fmt.Errorf("action %q không hợp lệ (chọn: confirm, cancel, refund)", action)
	}
	raw, err := c.doRequest(ctx, http.MethodPost, fmt.Sprintf("/api/v1/admin/orders/%s/%s", url.PathEscape(code), act), map[string]any{}, true)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// AdminUpdateTicket updates status and/or adminNote of a support ticket.
func (c *WaveLinkClient) AdminUpdateTicket(ctx context.Context, ticketID uint, status, adminNote string) (string, error) {
	if ticketID == 0 {
		return "", errors.New("ticket_id must be positive")
	}
	st := strings.ToUpper(strings.TrimSpace(status))
	switch st {
	case "", "PENDING", "IN_PROGRESS", "RESOLVED", "REJECTED":
	default:
		return "", fmt.Errorf("status %q không hợp lệ (PENDING, IN_PROGRESS, RESOLVED, REJECTED)", status)
	}
	payload := map[string]any{
		"adminNote": strings.TrimSpace(adminNote),
	}
	if st != "" {
		payload["status"] = st
	}
	raw, err := c.doRequest(ctx, http.MethodPatch, fmt.Sprintf("/api/v1/admin/tickets/%d", ticketID), payload, true)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// AdminUpdateSettings fetches current site_config, merges non-nil patch fields, and PUTs the complete config.
func (c *WaveLinkClient) AdminUpdateSettings(ctx context.Context, patch WaveLinkSettingsPatch) (string, error) {
	curRaw, err := c.doRequest(ctx, http.MethodGet, "/api/v1/admin/settings", nil, true)
	if err != nil {
		return "", err
	}
	var env struct {
		Data map[string]any `json:"data"`
	}
	cfg := map[string]any{}
	if err := json.Unmarshal(curRaw, &env); err == nil && env.Data != nil {
		cfg = env.Data
	} else {
		_ = json.Unmarshal(curRaw, &cfg)
	}

	if v, ok := extractJSONInt(cfg["freeImportDailyLimit"]); !ok || v <= 0 {
		cfg["freeImportDailyLimit"] = 5
	}
	if patch.FreeImportDailyLimit != nil {
		cfg["freeImportDailyLimit"] = *patch.FreeImportDailyLimit
	}
	if patch.AllowUserImport != nil {
		cfg["allowUserImport"] = *patch.AllowUserImport
	}
	if patch.AllowGuestChat != nil {
		cfg["allowGuestChat"] = *patch.AllowGuestChat
	}
	if patch.MaintenanceMode != nil {
		cfg["maintenanceMode"] = *patch.MaintenanceMode
	}
	if patch.MaintenanceMessage != nil {
		cfg["maintenanceMessage"] = strings.TrimSpace(*patch.MaintenanceMessage)
	}
	if patch.ApkArm64URL != nil {
		cfg["apkArm64Url"] = strings.TrimSpace(*patch.ApkArm64URL)
	}
	if patch.ApkAllCPUURL != nil {
		cfg["apkAllCpuUrl"] = strings.TrimSpace(*patch.ApkAllCPUURL)
	}

	raw, err := c.doRequest(ctx, http.MethodPut, "/api/v1/admin/settings", cfg, true)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// AdminUpdateApkLinks preserves omitted APK URL from GET /api/v1/admin/apk-links before updating.
func (c *WaveLinkClient) AdminUpdateApkLinks(ctx context.Context, arm64URL, allCPUURL string) (string, error) {
	arm64 := strings.TrimSpace(arm64URL)
	allCPU := strings.TrimSpace(allCPUURL)
	if arm64 == "" && allCPU == "" {
		return "", errors.New("cần truyền ít nhất 1 URL APK (apk_arm64_url hoặc apk_all_cpu_url)")
	}
	if arm64 == "" || allCPU == "" {
		curRaw, err := c.doRequest(ctx, http.MethodGet, "/api/v1/admin/apk-links", nil, true)
		if err != nil {
			return "", err
		}
		if m, ok := decodeWaveLinkEnvelope(curRaw).(map[string]any); ok {
			if arm64 == "" {
				arm64, _ = m["apkArm64Url"].(string)
			}
			if allCPU == "" {
				allCPU, _ = m["apkAllCpuUrl"].(string)
			}
		}
	}
	raw, err := c.doRequest(ctx, http.MethodPut, "/api/v1/admin/apk-links", map[string]any{
		"apkArm64Url":  arm64,
		"apkAllCpuUrl": allCPU,
	}, true)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// AdminClearStreamCache invalidates 1 video stream cache entry or clears all cached stream URLs.
func (c *WaveLinkClient) AdminClearStreamCache(ctx context.Context, videoID string) (string, error) {
	raw, err := c.doRequest(ctx, http.MethodPost, "/api/v1/admin/stream/clear-cache", map[string]any{
		"videoId": strings.TrimSpace(videoID),
	}, true)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// AdminBroadcast sends a notification broadcast to all/vip/free/admin WaveLink users.
func (c *WaveLinkClient) AdminBroadcast(ctx context.Context, title, message, msgType, audience, link string) (string, error) {
	t := strings.TrimSpace(title)
	m := strings.TrimSpace(message)
	if t == "" || m == "" {
		return "", errors.New("title và message là bắt buộc cho broadcast")
	}
	aud := strings.ToLower(strings.TrimSpace(audience))
	if aud == "" {
		aud = "all"
	}
	tp := strings.ToUpper(strings.TrimSpace(msgType))
	if tp == "" {
		tp = "SYSTEM"
	}
	raw, err := c.doRequest(ctx, http.MethodPost, "/api/v1/admin/broadcast", map[string]any{
		"title":    t,
		"message":  m,
		"type":     tp,
		"audience": aud,
		"link":     strings.TrimSpace(link),
	}, true)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// AdminManageTaxonomy creates, updates, deletes, merges, or cleans up WaveLink categories and tags.
func (c *WaveLinkClient) AdminManageTaxonomy(ctx context.Context, target, action string, opts WaveLinkTaxonomyOptions) (string, error) {
	tgt := strings.ToLower(strings.TrimSpace(target))
	act := strings.ToLower(strings.TrimSpace(action))
	var (
		raw []byte
		err error
	)
	switch tgt {
	case "category":
		switch act {
		case "create":
			if strings.TrimSpace(opts.Name) == "" {
				return "", errors.New("name là bắt buộc khi tạo category")
			}
			payload := map[string]any{"name": strings.TrimSpace(opts.Name)}
			if s := strings.TrimSpace(opts.Slug); s != "" {
				payload["slug"] = s
			}
			if s := strings.TrimSpace(opts.Description); s != "" {
				payload["description"] = s
			}
			if s := strings.TrimSpace(opts.Color); s != "" {
				payload["color"] = s
			}
			raw, err = c.doRequest(ctx, http.MethodPost, "/api/v1/categories", payload, true)
		case "update":
			if opts.ID == 0 {
				return "", errors.New("id là bắt buộc khi cập nhật category")
			}
			payload := map[string]any{}
			if s := strings.TrimSpace(opts.Name); s != "" {
				payload["name"] = s
			}
			if s := strings.TrimSpace(opts.Slug); s != "" {
				payload["slug"] = s
			}
			if s := strings.TrimSpace(opts.Description); s != "" {
				payload["description"] = s
			}
			if s := strings.TrimSpace(opts.Color); s != "" {
				payload["color"] = s
			}
			if len(payload) == 0 {
				return "", errors.New("cần truyền ít nhất 1 trường cập nhật category")
			}
			raw, err = c.doRequest(ctx, http.MethodPut, fmt.Sprintf("/api/v1/categories/%d", opts.ID), payload, true)
		case "delete":
			if opts.ID == 0 {
				return "", errors.New("id là bắt buộc khi xóa category")
			}
			raw, err = c.doRequest(ctx, http.MethodDelete, fmt.Sprintf("/api/v1/categories/%d", opts.ID), nil, true)
		case "merge":
			if opts.SourceID == 0 || opts.TargetID == 0 || opts.SourceID == opts.TargetID {
				return "", errors.New("source_id và target_id phải hợp lệ và khác nhau")
			}
			raw, err = c.doRequest(ctx, http.MethodPost, "/api/v1/categories/merge", map[string]any{
				"sourceId": opts.SourceID,
				"targetId": opts.TargetID,
			}, true)
		default:
			return "", fmt.Errorf("action %q không hợp lệ cho category (create, update, delete, merge)", action)
		}

	case "tag":
		switch act {
		case "create":
			if strings.TrimSpace(opts.Name) == "" {
				return "", errors.New("name là bắt buộc khi tạo tag")
			}
			payload := map[string]any{"name": strings.TrimSpace(opts.Name)}
			if s := strings.TrimSpace(opts.Slug); s != "" {
				payload["slug"] = s
			}
			raw, err = c.doRequest(ctx, http.MethodPost, "/api/v1/tags", payload, true)
		case "update":
			if opts.ID == 0 {
				return "", errors.New("id là bắt buộc khi cập nhật tag")
			}
			payload := map[string]any{}
			if s := strings.TrimSpace(opts.Name); s != "" {
				payload["name"] = s
			}
			if s := strings.TrimSpace(opts.Slug); s != "" {
				payload["slug"] = s
			}
			if len(payload) == 0 {
				return "", errors.New("cần truyền ít nhất 1 trường cập nhật tag")
			}
			raw, err = c.doRequest(ctx, http.MethodPut, fmt.Sprintf("/api/v1/tags/%d", opts.ID), payload, true)
		case "delete":
			if opts.ID == 0 {
				return "", errors.New("id là bắt buộc khi xóa tag")
			}
			raw, err = c.doRequest(ctx, http.MethodDelete, fmt.Sprintf("/api/v1/tags/%d", opts.ID), nil, true)
		case "merge":
			if opts.TargetID == 0 || len(opts.SourceIDs) == 0 {
				return "", errors.New("source_ids và target_id là bắt buộc khi gộp tag")
			}
			raw, err = c.doRequest(ctx, http.MethodPost, "/api/v1/tags/merge", map[string]any{
				"sourceIds": opts.SourceIDs,
				"targetId":  opts.TargetID,
			}, true)
		case "cleanup_unused":
			raw, err = c.doRequest(ctx, http.MethodDelete, "/api/v1/tags/unused", nil, true)
		default:
			return "", fmt.Errorf("action %q không hợp lệ cho tag (create, update, delete, merge, cleanup_unused)", action)
		}

	default:
		return "", fmt.Errorf("target %q không hợp lệ (chọn: category hoặc tag)", target)
	}

	if err != nil {
		return "", err
	}
	return string(raw), nil
}
