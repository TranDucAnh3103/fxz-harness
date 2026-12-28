package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpeco"
	"github.com/tranducanh3103/harness-agent/internal/mcpservers/gitsys"
	"github.com/tranducanh3103/harness-agent/internal/mcpservers/jira"
	"github.com/tranducanh3103/harness-agent/internal/mcpservers/lark"
	"github.com/tranducanh3103/harness-agent/internal/mcpstate"
	"github.com/tranducanh3103/harness-agent/internal/store"
)

var (
	memoHexIDRe = regexp.MustCompile(`^[0-9a-fA-F]{24}$`)
	ghPRURLRe   = regexp.MustCompile(`(?i)github\.com/([A-Za-z0-9._-]+/[A-Za-z0-9._-]+)/pull/(\d+)`)

	picoclawMCPEnvOnce sync.Once
	picoclawMCPEnv     map[string]string
)

// uiConfigEnv reads key from process env first, falling back to MCP server env entries in picoclaw-config.json
// so webhook-bridge can serve Jira, Lark, MemorySync, and NodePilot UI queries directly without LLM roundtrips.
func uiConfigEnv(key string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	picoclawMCPEnvOnce.Do(func() {
		picoclawMCPEnv = make(map[string]string)
		cfgPath := strings.TrimSpace(os.Getenv("PICOCLAW_CONFIG"))
		if cfgPath == "" {
			cfgPath = "/opt/harness-agent/config/picoclaw-config.json"
		}
		raw, err := os.ReadFile(cfgPath)
		if err != nil {
			return
		}
		var doc map[string]any
		if json.Unmarshal(raw, &doc) != nil {
			return
		}
		collectServers := func(container map[string]any) {
			servers, _ := container["mcpServers"].(map[string]any)
			if servers == nil {
				servers, _ = container["mcp_servers"].(map[string]any)
			}
			for _, sRaw := range servers {
				sm, _ := sRaw.(map[string]any)
				envMap, _ := sm["env"].(map[string]any)
				for ek, ev := range envMap {
					if str, ok := ev.(string); ok && strings.TrimSpace(str) != "" {
						picoclawMCPEnv[ek] = strings.TrimSpace(str)
					}
				}
			}
		}
		collectServers(doc)
		if toolsMap, ok := doc["tools"].(map[string]any); ok {
			collectServers(toolsMap)
			if mcpMap, ok := toolsMap["mcp"].(map[string]any); ok {
				if servers, ok := mcpMap["servers"].(map[string]any); ok {
					collectServers(map[string]any{"mcpServers": servers})
				}
			}
		}
	})
	return picoclawMCPEnv[key]
}

type uiActionRequest struct {
	Action         string   `json:"action"`
	UserID         string   `json:"user_id,omitempty"`
	Scope          string   `json:"scope,omitempty"`
	Target         string   `json:"target,omitempty"`
	Lines          int      `json:"lines,omitempty"`
	Limit          int      `json:"limit,omitempty"`
	Query          string   `json:"query,omitempty"`
	Search         string   `json:"search,omitempty"`
	Category       string   `json:"category,omitempty"`
	Tag            string   `json:"tag,omitempty"`
	Account        string   `json:"account,omitempty"`
	ID             string   `json:"id,omitempty"`
	Title          string   `json:"title,omitempty"`
	Content        string   `json:"content,omitempty"`
	Tags           []string `json:"tags,omitempty"`
	ForceCreate    bool     `json:"force_create,omitempty"`
	ForceRescan    bool     `json:"force_rescan,omitempty"`
	Playlist       string   `json:"playlist,omitempty"`
	URL            string   `json:"url,omitempty"`
	Repo           string   `json:"repo,omitempty"`
	PRNumber       int      `json:"pr_number,omitempty"`
	Locations      string   `json:"locations,omitempty"`
	Filter         string   `json:"filter,omitempty"`
	IssueKey       string   `json:"issue_key,omitempty"`
	Date           string   `json:"date,omitempty"`
	Days           int      `json:"days,omitempty"`
	ControlOp      string   `json:"control_op,omitempty"`
	Path           string   `json:"path,omitempty"`
	Dst            string   `json:"dst,omitempty"`
	Name           string   `json:"name,omitempty"`
	LocalPath      string   `json:"local_path,omitempty"`
	Password       string   `json:"password,omitempty"`
	ExpireSeconds  int      `json:"expire_seconds,omitempty"`
	Downloads      int      `json:"downloads,omitempty"`
	SkipSoftDelete bool     `json:"skip_soft_delete,omitempty"`
}

func uiICTLoc() *time.Location {
	loc, err := time.LoadLocation("Asia/Ho_Chi_Minh")
	if err != nil || loc == nil {
		return time.FixedZone("ICT", 7*3600)
	}
	return loc
}

func (s *Server) handleDiscordUIAction(w http.ResponseWriter, r *http.Request) {
	var in uiActionRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128*1024)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Yêu cầu giao diện không hợp lệ.")
		return
	}
	ctx := r.Context()
	action := strings.ToLower(strings.TrimSpace(in.Action))

	switch action {
	case "server_vitals":
		s.uiServerVitals(w, ctx, in)
	case "tunnels":
		writeJSONOK(w, map[string]any{
			"ok":      true,
			"tunnels": mcpeco.ReadAllTunnelURLs(),
		})
	case "np_overview":
		s.uiNPOverview(w, ctx)
	case "np_metrics":
		s.uiNPMetrics(w, ctx, in)
	case "np_audit":
		s.uiNPAudit(w, ctx, in)
	case "np_logs":
		s.uiNPLogs(w, ctx, in)
	case "vps_control":
		s.uiVPSControl(w, ctx, in)
	case "vps_boot_history":
		s.uiBootHistory(w, ctx, in)
	case "yt_list":
		s.uiYouTubeList(w, ctx)
	case "yt_unwatch":
		s.uiYouTubeUnwatch(w, ctx, in)
	case "yt_sync":
		s.uiYouTubeSync(w, ctx, in)
	case "wl_stats":
		s.uiWaveLinkStats(w, ctx)
	case "wl_list":
		s.uiWaveLinkList(w, ctx, in)
	case "wl_import":
		s.uiWaveLinkImport(w, ctx, in)
	case "memo_accounts":
		s.uiMemoAccounts(w)
	case "memo_list":
		s.uiMemoList(w, ctx, in)
	case "memo_search":
		s.uiMemoSearch(w, ctx, in)
	case "memo_read":
		s.uiMemoRead(w, ctx, in)
	case "memo_create":
		s.uiMemoCreate(w, ctx, in)
	case "memo_update":
		s.uiMemoUpdate(w, ctx, in)
	case "memo_delete":
		s.uiMemoDelete(w, ctx, in)
	case "memo_restore":
		s.uiMemoRestore(w, ctx, in)
	case "router_quota":
		s.uiRouterQuota(w, ctx)
	case "watch_list":
		s.uiWatchList(w, ctx)
	case "watch_repo":
		s.uiWatchRepo(w, ctx, in)
	case "unwatch_repo":
		s.uiUnwatchRepo(w, ctx, in)
	case "watch_pr":
		s.uiWatchPR(w, ctx, in)
	case "unwatch_pr":
		s.uiUnwatchPR(w, ctx, in)
	case "pr_review":
		s.uiPRReview(w, ctx, in)
	case "pr_limit_set":
		s.uiPRLimitSet(w, ctx, in)
	case "memory_list":
		s.uiMemoryList(w, ctx, in)
	case "memory_forget":
		s.uiMemoryForget(w, ctx, in)
	case "notes_list":
		s.uiNotesList(w, ctx, in)
	case "notes_save":
		s.uiNotesSave(w, ctx, in)
	case "weather_get":
		s.uiWeatherGet(w, ctx, in)
	case "weather_set":
		s.uiWeatherSet(w, ctx, in)
	case "jira_issues":
		s.uiJiraIssues(w, ctx, in)
	case "jira_detail":
		s.uiJiraDetail(w, ctx, in)
	case "lark_schedule":
		s.uiLarkSchedule(w, ctx, in)
	case "cr_status":
		s.uiCloudreveStatus(w, ctx)
	case "cr_list":
		s.uiCloudreveList(w, ctx, in)
	case "cr_search":
		s.uiCloudreveSearch(w, ctx, in)
	case "cr_mkdir":
		s.uiCloudreveMkdir(w, ctx, in)
	case "cr_upload_local":
		s.uiCloudreveUploadLocal(w, ctx, in)
	case "cr_upload_url":
		s.uiCloudreveUploadURL(w, ctx, in)
	case "cr_shares":
		s.uiCloudreveShares(w, ctx, in)
	case "cr_share_create":
		s.uiCloudreveShareCreate(w, ctx, in)
	case "cr_delete":
		s.uiCloudreveDelete(w, ctx, in)
	case "cr_restore":
		s.uiCloudreveRestore(w, ctx, in)
	default:
		writeJSONError(w, http.StatusBadRequest, "Thao tác không được hỗ trợ.")
	}
}

func (s *Server) newNodePilotClient() *mcpeco.NodePilotClient {
	owner := uiConfigEnv("FXZ_OWNER_DISCORD_ID")
	if owner == "" {
		owner = uiConfigEnv("DISCORD_OWNER_USER_ID")
	}
	return mcpeco.NewNodePilotClient(s.vault, s.store, uiConfigEnv("HSCC_DB_PATH"), owner)
}

func (s *Server) uiServerVitals(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	incSvc := true
	incDocker := true
	switch strings.ToLower(strings.TrimSpace(in.Scope)) {
	case "ram":
		incSvc = false
		incDocker = false
	case "services":
		incDocker = false
	case "docker":
		incSvc = false
	}
	vitals, err := gitsys.ReadSystemVitals(ctx, incSvc, incDocker)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Không thể đọc thông số máy chủ: "+err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":         true,
		"checked_at": time.Now().In(uiICTLoc()).Format("15:04 · 02/01/2006"),
		"vitals":     vitals,
		"tunnels":    mcpeco.ReadAllTunnelURLs(),
	})
}

func (s *Server) uiNPOverview(w http.ResponseWriter, ctx context.Context) {
	np := s.newNodePilotClient()
	ov, err := np.Overview(ctx)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Không thể đọc tổng quan NodePilot: "+err.Error())
		return
	}
	ov["ok"] = true
	ov["checked_at"] = time.Now().In(uiICTLoc()).Format("15:04 · 02/01/2006")
	writeJSONOK(w, ov)
}

func (s *Server) uiNPMetrics(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	np := s.newNodePilotClient()
	limit := in.Limit
	if limit <= 0 {
		limit = 20
	}
	res, err := np.MetricsHistory(ctx, limit)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Không thể đọc lịch sử tài nguyên NodePilot: "+err.Error())
		return
	}
	res["ok"] = true
	writeJSONOK(w, res)
}

func (s *Server) uiNPAudit(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	np := s.newNodePilotClient()
	limit := in.Limit
	if limit <= 0 {
		limit = 10
	}
	res, err := np.AuditAndBootHistory(ctx, limit)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Không thể đọc nhật ký vận hành: "+err.Error())
		return
	}
	res["ok"] = true
	writeJSONOK(w, res)
}

func (s *Server) uiNPLogs(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	target := strings.TrimSpace(in.Target)
	if target == "" {
		writeJSONError(w, http.StatusBadRequest, "Vui lòng chọn dịch vụ hoặc ứng dụng cần xem nhật ký.")
		return
	}
	lines := in.Lines
	if lines <= 0 || lines > 100 {
		lines = 35
	}
	np := s.newNodePilotClient()
	logs, err := np.ServiceLogs(ctx, target, lines)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":     true,
		"target": target,
		"lines":  lines,
		"logs":   truncateRunes(logs, 3200),
	})
}

func (s *Server) uiVPSControl(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	uid := strings.TrimSpace(in.UserID)
	if uid == "" {
		uid = strings.TrimSpace(os.Getenv("FXZ_OWNER_DISCORD_ID"))
	}
	if uid == "" {
		uid = strings.TrimSpace(os.Getenv("DISCORD_OWNER_USER_ID"))
	}
	if s.vault == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Két bảo mật chưa sẵn sàng.")
		return
	}
	if _, unlocked, err := s.vault.RootSessionExpiry(uid); err != nil || !unlocked {
		writeJSONOK(w, map[string]any{
			"ok":        false,
			"needs_pin": true,
			"message":   "Phiên quyền quản trị đang khóa. Hãy bấm nút Mở khóa quyền Root bên dưới rồi thực hiện lại.",
		})
		return
	}

	op := strings.ToLower(strings.TrimSpace(in.ControlOp))
	if op != "start" && op != "restart" {
		op = "restart"
	}
	target := strings.TrimSpace(in.Target)
	if target == "" {
		writeJSONError(w, http.StatusBadRequest, "Vui lòng chọn hệ thống hoặc dịch vụ cần điều khiển.")
		return
	}

	np := s.newNodePilotClient()
	lower := strings.ToLower(target)
	switch lower {
	case "all", "memostack", "wavelink", "nodepilot", "tunnels":
		res, err := np.ControlStack(ctx, uid, "", lower, op)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		res["ok"] = true
		writeJSONOK(w, res)
		return
	}

	kind := "systemd"
	switch lower {
	case "wavelink-backend", "memostack-api", "memostack-db", "homeserver-watchtower":
		kind = "docker"
	}
	res, err := np.ControlService(ctx, uid, "", kind, target, op)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	res["ok"] = true
	writeJSONOK(w, res)
}

func (s *Server) uiBootHistory(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	if s.store == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Cơ sở dữ liệu trạng thái chưa sẵn sàng.")
		return
	}
	limit := in.Limit
	if limit <= 0 || limit > 20 {
		limit = 8
	}
	events, err := s.store.ListBootEvents(ctx, limit)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":          true,
		"boot_events": events,
	})
}

func (s *Server) uiYouTubeList(w http.ResponseWriter, ctx context.Context) {
	if s.store == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Cơ sở dữ liệu chưa sẵn sàng.")
		return
	}
	pls, err := s.store.ListWatchedPlaylists(ctx)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	vids, err := s.store.ListRecentImportedVideos(ctx, 10)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	ytConnected := false
	ytLabel := ""
	if s.vault != nil {
		if cfg, err := s.vault.GetYouTubeOAuth(); err == nil && cfg != nil && cfg.RefreshToken != "" {
			ytConnected = true
			ytLabel = cfg.AccountLabel
		}
	}
	type playlistEntry struct {
		ID            string `json:"id"`
		Title         string `json:"title"`
		Enabled       bool   `json:"enabled"`
		NotifyChannel string `json:"notify_channel"`
		SealedChunks  int    `json:"sealed_chunks"`
		TotalChunks   int    `json:"total_chunks"`
	}
	entries := make([]playlistEntry, 0, len(pls))
	for _, pl := range pls {
		title := strings.TrimSpace(pl.Title)
		if title == "" {
			title = "Danh sách phát YouTube"
		}
		sealed, total := 0, 0
		if chunks, cErr := s.store.ListPlaylistChunks(ctx, pl.PlaylistID, false); cErr == nil {
			total = len(chunks)
			for _, ch := range chunks {
				if ch.Skip {
					sealed++
				}
			}
		}
		entries = append(entries, playlistEntry{
			ID:            pl.PlaylistID,
			Title:         title,
			Enabled:       pl.Enabled,
			NotifyChannel: pl.NotifyChannelID,
			SealedChunks:  sealed,
			TotalChunks:   total,
		})
	}
	writeJSONOK(w, map[string]any{
		"ok":                true,
		"youtube_connected": ytConnected,
		"youtube_account":   ytLabel,
		"watched_playlists": entries,
		"recent_imports":    vids,
		"wavelink_url":      mcpeco.WaveLinkFrontendURL,
	})
}

func (s *Server) uiYouTubeUnwatch(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	if s.store == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Cơ sở dữ liệu chưa sẵn sàng.")
		return
	}
	target := strings.TrimSpace(in.Playlist)
	if target == "" {
		writeJSONError(w, http.StatusBadRequest, "Vui lòng chọn nguồn YouTube muốn ngừng theo dõi.")
		return
	}
	title := ""
	if pls, err := s.store.ListWatchedPlaylists(ctx); err == nil {
		normTarget, _ := store.NormalizePlaylistID(target)
		for _, pl := range pls {
			if pl.PlaylistID == target || (normTarget != "" && pl.PlaylistID == normTarget) || strings.EqualFold(strings.TrimSpace(pl.Title), target) {
				target = pl.PlaylistID
				title = strings.TrimSpace(pl.Title)
				break
			}
		}
	}
	pid, removed, err := s.store.UnwatchPlaylist(ctx, target)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if title == "" {
		title = "Danh sách phát YouTube"
	}
	writeJSONOK(w, map[string]any{
		"ok":      true,
		"id":      pid,
		"title":   title,
		"removed": removed,
	})
}

func (s *Server) uiYouTubeSync(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	if s.store == nil || s.vault == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Hệ thống đồng bộ YouTube chưa sẵn sàng.")
		return
	}
	// Other UI endpoints retain the normal server write deadline.
	deadline := time.Now().Add(mcpeco.YouTubeSyncRunTimeout + 10*time.Second)
	if err := http.NewResponseController(w).SetWriteDeadline(deadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
		writeJSONError(w, http.StatusServiceUnavailable, "Chưa thể bắt đầu đồng bộ YouTube.")
		return
	}
	yt := mcpeco.NewYouTubeClient(s.vault)
	wl := mcpeco.NewWaveLinkClient(s.vault)
	report, err := mcpeco.SyncYouTubePlaylistsWithOptions(ctx, s.store, yt, wl, strings.TrimSpace(in.Playlist), 15, in.ForceRescan)
	s.writeUISyncReport(w, report, err)
}

func (s *Server) writeUISyncReport(w http.ResponseWriter, report mcpeco.SyncReport, err error) {
	status := report.Status(err)
	if status == "failed" && len(report.Results) == 0 {
		s.logger.Warn("manual youtube sync failed", "error", err)
		writeJSONError(w, http.StatusBadGateway, "Lượt đồng bộ gặp lỗi trước khi xác nhận kết quả.")
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":                  status == "completed" || status == "pending" || status == "no_sources",
		"status":              status,
		"coverage_warnings":   report.CoverageWarnings,
		"playlists_scanned":   report.PlaylistsScanned,
		"total_items":         report.TotalPlaylistItems,
		"already_in_wavelink": report.AlreadyInWaveLink,
		"imported_count":      report.ImportedCount,
		"duplicate_count":     report.DuplicateCount,
		"failed_count":        report.FailedCount,
		"pending_remaining":   report.PendingRemaining,
		"playlist_errors":     report.PlaylistErrors,
		"results":             report.Results,
		"wavelink_url":        mcpeco.WaveLinkFrontendURL,
	})
}

func (s *Server) uiWaveLinkStats(w http.ResponseWriter, ctx context.Context) {
	wl := mcpeco.NewWaveLinkClient(s.vault)
	raw, err := wl.GetStats(ctx)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "Không thể lấy thống kê WaveLink: "+err.Error())
		return
	}
	var parsed any
	_ = json.Unmarshal(raw, &parsed)
	writeJSONOK(w, map[string]any{
		"ok":      true,
		"web_url": mcpeco.WaveLinkFrontendURL,
		"stats":   parsed,
	})
}

func (s *Server) uiWaveLinkList(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	wl := mcpeco.NewWaveLinkClient(s.vault)
	limit := in.Limit
	if limit <= 0 || limit > 25 {
		limit = 12
	}
	raw, err := wl.ListAudios(ctx, in.Search, limit)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "Không thể đọc danh sách WaveLink: "+err.Error())
		return
	}
	compact := mcpeco.CompactWaveLinkAudioListJSON(raw)
	var parsed any
	_ = json.Unmarshal([]byte(compact), &parsed)
	writeJSONOK(w, map[string]any{
		"ok":      true,
		"search":  strings.TrimSpace(in.Search),
		"web_url": mcpeco.WaveLinkFrontendURL,
		"data":    parsed,
	})
}

func (s *Server) uiWaveLinkImport(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	u := strings.TrimSpace(in.URL)
	if u == "" {
		writeJSONError(w, http.StatusBadRequest, "Vui lòng cung cấp đường dẫn video YouTube.")
		return
	}
	wl := mcpeco.NewWaveLinkClient(s.vault)
	res, err := wl.ImportYouTube(ctx, u, 0, nil)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "Không thể nhập video vào WaveLink: "+err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":      true,
		"result":  res,
		"web_url": mcpeco.WaveLinkFrontendURL,
	})
}

func (s *Server) uiMemoAccounts(w http.ResponseWriter) {
	accs, err := s.vault.ListMemoAccountsSafe()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":       true,
		"web_url":  mcpeco.MemoStackFrontendURL,
		"accounts": accs,
	})
}

func (s *Server) uiMemoList(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	memo := mcpeco.NewMemoClient(s.vault)
	limit := in.Limit
	if limit <= 0 || limit > 25 {
		limit = 15
	}
	notes, alias, err := memo.ListNotesWithOptions(ctx, in.Account, mcpeco.MemoListOptions{
		Query: in.Query,
		Tag:   in.Tag,
		Limit: limit,
	})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	accs, _ := s.vault.ListMemoAccountsSafe()
	writeJSONOK(w, map[string]any{
		"ok":       true,
		"account":  alias,
		"accounts": accs,
		"web_url":  mcpeco.MemoStackFrontendURL,
		"notes":    notes,
	})
}

func (s *Server) uiMemoSearch(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	q := strings.TrimSpace(in.Query)
	if q == "" {
		writeJSONError(w, http.StatusBadRequest, "Vui lòng nhập từ khóa cần tìm.")
		return
	}
	memo := mcpeco.NewMemoClient(s.vault)
	limit := in.Limit
	if limit <= 0 || limit > 15 {
		limit = 10
	}
	notes, alias, err := memo.SearchNotes(ctx, in.Account, q, "semantic", limit)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":      true,
		"account": alias,
		"query":   q,
		"web_url": mcpeco.MemoStackFrontendURL,
		"notes":   notes,
	})
}

func (s *Server) uiMemoRead(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	memo := mcpeco.NewMemoClient(s.vault)
	target := strings.TrimSpace(in.ID)
	if target == "" {
		target = strings.TrimSpace(in.Query)
	}
	if target == "" {
		writeJSONError(w, http.StatusBadRequest, "Vui lòng chọn ghi chú cần đọc.")
		return
	}
	// Resolve by exact ObjectID or by searching note title when the user supplied a human name.
	if !memoHexIDRe.MatchString(target) {
		matches, alias, err := memo.SearchNotes(ctx, in.Account, target, "keyword", 5)
		if err != nil || len(matches) == 0 {
			matches, alias, err = memo.SearchNotes(ctx, in.Account, target, "semantic", 5)
		}
		if err != nil {
			writeJSONError(w, http.StatusBadGateway, err.Error())
			return
		}
		if len(matches) == 0 {
			writeJSONError(w, http.StatusNotFound, fmt.Sprintf("Không tìm thấy ghi chú nào khớp với \"%s\".", target))
			return
		}
		target = matches[0].ID
		if in.Account == "" {
			in.Account = alias
		}
	}
	note, alias, err := memo.GetNote(ctx, in.Account, target)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":      true,
		"account": alias,
		"web_url": mcpeco.MemoStackFrontendURL,
		"note":    note,
	})
}

func (s *Server) uiMemoCreate(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	title := strings.TrimSpace(in.Title)
	content := strings.TrimSpace(in.Content)
	if title == "" || content == "" {
		writeJSONError(w, http.StatusBadRequest, "Vui lòng nhập đầy đủ tiêu đề và nội dung ghi chú.")
		return
	}
	memo := mcpeco.NewMemoClient(s.vault)
	if !in.ForceCreate {
		if related, alias, relErr := memo.FindRelatedNotes(ctx, in.Account, title, content, 3); relErr == nil && len(related) > 0 {
			relatedItems := make([]map[string]any, 0, len(related))
			for _, r := range related {
				relatedItems = append(relatedItems, map[string]any{
					"id":         r.ID,
					"title":      r.Title,
					"updated_at": r.UpdatedAt,
					"preview":    truncateRunes(r.Content, 120),
				})
			}
			writeJSONOK(w, map[string]any{
				"ok":            true,
				"status":        "needs_confirmation",
				"account":       alias,
				"related_notes": relatedItems,
				"web_url":       mcpeco.MemoStackFrontendURL,
			})
			return
		}
	}
	note, alias, err := memo.CreateNoteWithOptions(ctx, in.Account, mcpeco.MemoNoteWriteOptions{
		Title:   title,
		Content: content,
		Tags:    in.Tags,
	})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":      true,
		"status":  "created",
		"account": alias,
		"note":    note,
		"web_url": mcpeco.MemoStackFrontendURL,
	})
}

func (s *Server) uiMemoUpdate(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	if strings.TrimSpace(in.ID) == "" {
		writeJSONError(w, http.StatusBadRequest, "Thiếu ghi chú cần cập nhật.")
		return
	}
	memo := mcpeco.NewMemoClient(s.vault)
	note, alias, err := memo.UpdateNoteWithOptions(ctx, in.Account, strings.TrimSpace(in.ID), mcpeco.MemoNoteWriteOptions{
		Title:       strings.TrimSpace(in.Title),
		Content:     in.Content,
		Tags:        in.Tags,
		AllowShrink: true,
	})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":      true,
		"account": alias,
		"note":    note,
		"web_url": mcpeco.MemoStackFrontendURL,
	})
}

func (s *Server) uiMemoDelete(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	if strings.TrimSpace(in.ID) == "" {
		writeJSONError(w, http.StatusBadRequest, "Thiếu ghi chú cần chuyển vào thùng rác.")
		return
	}
	memo := mcpeco.NewMemoClient(s.vault)
	note, alias, err := memo.DeleteNote(ctx, in.Account, strings.TrimSpace(in.ID), false)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":      true,
		"account": alias,
		"note":    note,
		"web_url": mcpeco.MemoStackFrontendURL,
	})
}

func (s *Server) uiMemoRestore(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	if strings.TrimSpace(in.ID) == "" {
		writeJSONError(w, http.StatusBadRequest, "Thiếu ghi chú cần khôi phục.")
		return
	}
	memo := mcpeco.NewMemoClient(s.vault)
	note, alias, err := memo.RestoreNote(ctx, in.Account, strings.TrimSpace(in.ID))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":      true,
		"account": alias,
		"note":    note,
		"web_url": mcpeco.MemoStackFrontendURL,
	})
}

func (s *Server) uiRouterQuota(w http.ResponseWriter, ctx context.Context) {
	nr := mcpeco.NewNineRouterClient(os.Getenv("NINEROUTER_BASE_URL"), os.Getenv("NINEROUTER_ENV_FILE"))
	items, err := nr.FetchAllQuotas(ctx)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "Không thể kiểm tra hạn mức 9Router: "+err.Error())
		return
	}
	summary := mcpeco.CompactQuotaSummary(items, mcpeco.NineRouterPublicURL)
	summary["ok"] = true
	summary["checked_at"] = time.Now().In(uiICTLoc()).Format("15:04 · 02/01")
	writeJSONOK(w, summary)
}

func (s *Server) uiWatchList(w http.ResponseWriter, ctx context.Context) {
	if s.store == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Cơ sở dữ liệu chưa sẵn sàng.")
		return
	}
	repos, err := s.store.ListWatchedRepos(ctx)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	prs, err := s.store.ListWatchedPRs(ctx)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	limit, err := s.store.GetPRDailyLimit(ctx)
	if err != nil {
		limit = store.DefaultPRDailyLimit
	}
	today := time.Now().In(uiICTLoc()).Format("2006-01-02")
	type prEntry struct {
		Repo       string `json:"repo"`
		PRNumber   int    `json:"pr_number"`
		TodayCount int    `json:"today_count"`
	}
	prEntries := make([]prEntry, 0, len(prs))
	for _, p := range prs {
		cnt, _ := s.store.GetPRDailyReviewCount(ctx, p.Repo, p.PRNumber, today)
		prEntries = append(prEntries, prEntry{Repo: p.Repo, PRNumber: p.PRNumber, TodayCount: cnt})
	}
	writeJSONOK(w, map[string]any{
		"ok":             true,
		"date_ict":       today,
		"pr_daily_limit": limit,
		"watched_repos":  repos,
		"watched_prs":    prEntries,
	})
}

func (s *Server) uiWatchRepo(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	if s.store == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Cơ sở dữ liệu chưa sẵn sàng.")
		return
	}
	repo, err := s.store.WatchRepo(ctx, in.Repo)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{"ok": true, "repo": repo})
}

func (s *Server) uiUnwatchRepo(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	if s.store == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Cơ sở dữ liệu chưa sẵn sàng.")
		return
	}
	repo, removed, err := s.store.UnwatchRepo(ctx, in.Repo)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{"ok": true, "repo": repo, "removed": removed})
}

func parseRepoAndPRNumber(rawRepo string, prNum int) (string, int) {
	repo := strings.TrimSpace(rawRepo)
	if m := ghPRURLRe.FindStringSubmatch(repo); len(m) == 3 {
		repo = m[1]
		if prNum <= 0 {
			prNum, _ = strconv.Atoi(m[2])
		}
	}
	return repo, prNum
}

func (s *Server) uiWatchPR(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	if s.store == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Cơ sở dữ liệu chưa sẵn sàng.")
		return
	}
	repo, num := parseRepoAndPRNumber(in.Repo, in.PRNumber)
	norm, err := s.store.WatchPR(ctx, repo, num)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{"ok": true, "repo": norm, "pr_number": num})
}

func (s *Server) uiUnwatchPR(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	if s.store == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Cơ sở dữ liệu chưa sẵn sàng.")
		return
	}
	repo, num := parseRepoAndPRNumber(in.Repo, in.PRNumber)
	norm, removed, err := s.store.UnwatchPR(ctx, repo, num)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{"ok": true, "repo": norm, "pr_number": num, "removed": removed})
}

func (s *Server) uiPRReview(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	if s.gitClient == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Kết nối GitHub chưa sẵn sàng.")
		return
	}
	repo, num := parseRepoAndPRNumber(in.Repo, in.PRNumber)
	norm, err := store.NormalizeGitHubRepo(repo)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if num <= 0 {
		writeJSONError(w, http.StatusBadRequest, "Số thứ tự Pull Request phải lớn hơn 0.")
		return
	}
	meta, err := s.gitClient.GetPRMetadata(ctx, "github", norm, num)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "Không thể lấy thông tin Pull Request: "+err.Error())
		return
	}
	writeJSONOK(w, map[string]any{"ok": true, "pr": meta})
}

func (s *Server) uiPRLimitSet(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	if s.store == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Cơ sở dữ liệu chưa sẵn sàng.")
		return
	}
	if err := s.store.SetPRDailyLimit(ctx, in.Limit); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{"ok": true, "pr_daily_limit": in.Limit})
}

func (s *Server) uiMemoryList(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	if s.store == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Cơ sở dữ liệu chưa sẵn sàng.")
		return
	}
	limit := in.Limit
	if limit <= 0 || limit > 25 {
		limit = 25
	}
	mems, err := s.store.ListLearnedMemories(ctx, in.Category, limit)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	since := time.Now().In(uiICTLoc()).AddDate(0, 0, -2).Format("2006-01-02")
	obs, _ := s.store.ListDailyObservations(ctx, since, 8)
	writeJSONOK(w, map[string]any{
		"ok":           true,
		"category":     strings.ToLower(strings.TrimSpace(in.Category)),
		"memories":     mems,
		"observations": obs,
	})
}

func (s *Server) uiMemoryForget(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	if s.store == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Cơ sở dữ liệu chưa sẵn sàng.")
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(in.ID), 10, 64)
	if err != nil || id <= 0 {
		writeJSONError(w, http.StatusBadRequest, "Vui lòng chọn mục trí nhớ cần xóa.")
		return
	}
	var deletedFact, deletedCategory string
	if mems, listErr := s.store.ListLearnedMemories(ctx, "", 100); listErr == nil {
		for _, m := range mems {
			if m.ID == id {
				deletedFact = m.Fact
				deletedCategory = m.Category
				break
			}
		}
	}
	removed, err := s.store.DeleteLearnedMemory(ctx, id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if removed {
		if memDir := uiConfigEnv("FXZ_MEMORY_DIR"); memDir != "" {
			_ = mcpstate.NewMemorySyncer(memDir).SyncLongTerm(ctx, s.store)
		}
	}
	writeJSONOK(w, map[string]any{
		"ok":       true,
		"removed":  removed,
		"fact":     deletedFact,
		"category": deletedCategory,
	})
}

func (s *Server) uiNotesList(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	if s.store == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Cơ sở dữ liệu chưa sẵn sàng.")
		return
	}
	q := strings.TrimSpace(in.Query)
	if q == "" {
		q = strings.TrimSpace(in.Category)
	}
	notes, err := s.store.SearchNotes(ctx, q)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":       true,
		"query":    q,
		"category": strings.TrimSpace(in.Category),
		"notes":    notes,
	})
}

func (s *Server) uiNotesSave(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	if s.store == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Cơ sở dữ liệu chưa sẵn sàng.")
		return
	}
	title := strings.TrimSpace(in.Title)
	content := strings.TrimSpace(in.Content)
	if title == "" || content == "" {
		writeJSONError(w, http.StatusBadRequest, "Vui lòng nhập đầy đủ tiêu đề và nội dung ghi chú.")
		return
	}
	cat := strings.TrimSpace(in.Category)
	if cat == "" {
		cat = "general"
	}
	if _, err := s.store.SaveNote(ctx, cat, title, content); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":       true,
		"category": cat,
		"title":    title,
		"content":  content,
	})
}

func splitWeatherLocations(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (s *Server) uiWeatherGet(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	rawLocs := strings.TrimSpace(in.Locations)
	savedLocs := ""
	if s.store != nil {
		savedLocs, _ = s.store.GetKV(ctx, "weather_locations")
	}
	if rawLocs == "" {
		rawLocs = savedLocs
	}
	wc := gitsys.NewWeatherClient(nil)
	rep, err := wc.FetchWeather(ctx, splitWeatherLocations(rawLocs))
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "Không thể lấy dự báo thời tiết: "+err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":              true,
		"saved_locations": savedLocs,
		"report":          rep,
	})
}

func (s *Server) uiWeatherSet(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	if s.store == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Cơ sở dữ liệu chưa sẵn sàng.")
		return
	}
	locs := strings.TrimSpace(in.Locations)
	if locs == "" {
		writeJSONError(w, http.StatusBadRequest, "Vui lòng nhập ít nhất một khu vực.")
		return
	}
	if err := s.store.SetKV(ctx, "weather_locations", locs); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	wc := gitsys.NewWeatherClient(nil)
	rep, _ := wc.FetchWeather(ctx, splitWeatherLocations(locs))
	writeJSONOK(w, map[string]any{
		"ok":              true,
		"saved_locations": locs,
		"report":          rep,
	})
}

func (s *Server) uiJiraIssues(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	baseURL := uiConfigEnv("JIRA_BASE_URL")
	email := uiConfigEnv("JIRA_EMAIL")
	token := uiConfigEnv("JIRA_API_TOKEN")
	if baseURL == "" || email == "" || token == "" {
		writeJSONOK(w, map[string]any{"ok": false, "fallback_to_agent": true})
		return
	}
	filter := strings.ToLower(strings.TrimSpace(in.Filter))
	if filter == "" {
		filter = "active"
	}
	var jql string
	switch filter {
	case "todo":
		jql = `assignee = currentUser() AND statusCategory = "To Do" ORDER BY priority DESC, updated DESC`
	case "in_progress":
		jql = `assignee = currentUser() AND statusCategory = "In Progress" ORDER BY priority DESC, updated DESC`
	case "all":
		jql = `assignee = currentUser() ORDER BY updated DESC`
	default:
		filter = "active"
		jql = `assignee = currentUser() AND statusCategory != Done ORDER BY priority DESC, updated DESC`
	}
	client := jira.NewClient(baseURL, email, token, nil)
	res, err := client.SearchJQL(ctx, jql, 15)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "Không thể lấy danh sách công việc Jira: "+err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":       true,
		"filter":   filter,
		"base_url": strings.TrimRight(baseURL, "/"),
		"total":    res.Total,
		"issues":   res.Issues,
	})
}

func (s *Server) uiJiraDetail(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	baseURL := uiConfigEnv("JIRA_BASE_URL")
	email := uiConfigEnv("JIRA_EMAIL")
	token := uiConfigEnv("JIRA_API_TOKEN")
	if baseURL == "" || email == "" || token == "" {
		writeJSONOK(w, map[string]any{"ok": false, "fallback_to_agent": true})
		return
	}
	key := strings.TrimSpace(in.IssueKey)
	if key == "" {
		writeJSONError(w, http.StatusBadRequest, "Thiếu công việc Jira cần xem chi tiết.")
		return
	}
	client := jira.NewClient(baseURL, email, token, nil)
	detail, err := client.GetIssueDetail(ctx, key)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "Không thể đọc chi tiết công việc Jira: "+err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":     true,
		"detail": detail,
	})
}

func (s *Server) uiLarkSchedule(w http.ResponseWriter, ctx context.Context, in uiActionRequest) {
	appID := uiConfigEnv("LARK_APP_ID")
	appSecret := uiConfigEnv("LARK_APP_SECRET")
	if appID == "" || appSecret == "" {
		writeJSONOK(w, map[string]any{"ok": false, "fallback_to_agent": true})
		return
	}
	baseURL := uiConfigEnv("LARK_BASE_URL")
	if baseURL == "" {
		baseURL = "https://open.larksuite.com"
	}
	tokens := lark.NewTokenManager(baseURL, appID, appSecret, nil)
	client := lark.NewClient(baseURL, tokens, nil)
	client.ConfigureBitable(uiConfigEnv("LARK_WIKI_TOKEN"), uiConfigEnv("LARK_BITABLE_TABLE_ID"))

	loc := uiICTLoc()
	startStr := strings.TrimSpace(in.Date)
	startTime := time.Now().In(loc)
	if startStr != "" {
		if parsed, err := time.ParseInLocation("2006-01-02", startStr, loc); err == nil {
			startTime = parsed
		}
	}
	days := in.Days
	if days < 1 {
		days = 1
	}
	if days > 7 {
		days = 7
	}
	endTime := startTime.AddDate(0, 0, days-1)
	sessions, _, err := client.GetStudySchedule(ctx, startTime.Format("2006-01-02"), endTime.Format("2006-01-02"), "", "")
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "Không thể lấy lịch học từ Lark Base: "+err.Error())
		return
	}
	writeJSONOK(w, map[string]any{
		"ok":         true,
		"start_date": startTime.Format("2006-01-02"),
		"end_date":   endTime.Format("2006-01-02"),
		"days":       days,
		"sessions":   sessions,
	})
}
