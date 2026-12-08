package mcpeco

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tranducanh3103/harness-agent/internal/vault"
)

func TestWaveLinkAdminClientAndZeroTrustPIN(t *testing.T) {
	var (
		putSettingsBody map[string]any
		putAudioBody    map[string]any
		deletedAudioID  string
		bulkAction      string
		orderAction     string
		taxMergePath    string
		cleanupCalled   bool
		broadcastBody   map[string]any
	)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/login":
			_, _ = w.Write([]byte(`{"data":{"token":"wl-admin-jwt"}}`))

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/dashboard":
			_, _ = w.Write([]byte(`{"success":true,"data":{"totalUsers":42,"vipUsers":7,"revenue":1500000}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/stream/status":
			_, _ = w.Write([]byte(`{"success":true,"data":{"extractorReady":true,"cacheEntries":12,"streamOK":30,"streamFailed":1}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/imports/stats":
			_, _ = w.Write([]byte(`{"success":true,"data":{"today":3}}`))

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/audios":
			_, _ = w.Write([]byte(`{"success":true,"data":{"items":[{"id":10,"title":"Kiem Hiep 1","author":"Kim Dung","description":"HUGE DESCRIPTION TO COMPACT","thumbnailUrl":"https://img","status":"ACTIVE","streamStatus":"OK","isVipOnly":true,"category":{"id":2,"name":"Kiem Hiep"},"tags":[{"id":1,"name":"co-trang"}]}],"total":1,"page":1,"pageSize":20,"counts":{"all":1,"active":1,"hidden":0}}}`))

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/users":
			_, _ = w.Write([]byte(`{"success":true,"data":{"items":[{"id":7,"username":"alice","email":"alice@example.com","passwordHash":"leak_should_strip","role":"USER","vipActive":false}],"total":1}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/orders":
			_, _ = w.Write([]byte(`{"success":true,"data":{"items":[{"orderCode":"WL-1001","status":"PENDING","amount":99000}],"total":1,"revenue":{"total":99000}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/tickets":
			_, _ = w.Write([]byte(`{"success":true,"data":{"items":[{"id":5,"subject":"Hoan tien don WL-1001","status":"PENDING","kind":"REFUND"}],"total":1}}`))

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/categories":
			_, _ = w.Write([]byte(`{"success":true,"data":[{"id":2,"name":"Kiem Hiep","count":1}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tags":
			_, _ = w.Write([]byte(`{"success":true,"data":[{"id":1,"name":"co-trang","count":1}]}`))

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/settings":
			_, _ = w.Write([]byte(`{"success":true,"data":{"freeImportDailyLimit":5,"allowUserImport":true,"allowGuestChat":true,"maintenanceMode":false,"maintenanceMessage":"","apkArm64Url":"https://cdn.example.com/arm64.apk","apkAllCpuUrl":"https://cdn.example.com/all.apk"}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/admin/settings":
			_ = json.NewDecoder(r.Body).Decode(&putSettingsBody)
			_, _ = w.Write([]byte(`{"success":true,"data":{"maintenanceMode":true}}`))

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/apk-links":
			_, _ = w.Write([]byte(`{"success":true,"data":{"apkArm64Url":"https://cdn.example.com/arm64.apk","apkAllCpuUrl":"https://cdn.example.com/all.apk"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/audit-logs":
			_, _ = w.Write([]byte(`{"success":true,"data":{"items":[{"action":"settings_update"}],"total":1}}`))

		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/audios/10":
			_ = json.NewDecoder(r.Body).Decode(&putAudioBody)
			_, _ = w.Write([]byte(`{"success":true,"data":{"id":10,"title":"Kiem Hiep Updated","status":"HIDDEN"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/audios/10/refresh":
			_, _ = w.Write([]byte(`{"success":true,"data":{"refreshed":true}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/audios/10/check-stream":
			_, _ = w.Write([]byte(`{"success":true,"data":{"streamStatus":"OK"}}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/audios/10":
			deletedAudioID = "10"
			_, _ = w.Write([]byte(`{"success":true,"data":{"deletedId":10}}`))

		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/audios/bulk":
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			bulkAction, _ = b["action"].(string)
			_, _ = w.Write([]byte(`{"success":true,"data":{"updated":2}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/audios/reclassify-all":
			_, _ = w.Write([]byte(`{"success":true,"data":{"updated":5}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/audios/check-streams":
			_, _ = w.Write([]byte(`{"success":true,"data":{"checked":3}}`))

		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/users/7/vip":
			_, _ = w.Write([]byte(`{"success":true,"data":{"id":7,"vipActive":true}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/users/7/ban":
			_, _ = w.Write([]byte(`{"success":true,"data":{"id":7,"isBanned":true}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/users/7/notify":
			_, _ = w.Write([]byte(`{"success":true,"data":{"id":7}}`))

		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/orders/WL-1001/confirm":
			orderAction = "confirm"
			_, _ = w.Write([]byte(`{"success":true,"data":{"orderCode":"WL-1001","status":"PAID"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/orders/WL-1001/refund":
			orderAction = "refund"
			_, _ = w.Write([]byte(`{"success":true,"data":{"orderCode":"WL-1001","status":"REFUNDED"}}`))

		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/admin/tickets/5":
			_, _ = w.Write([]byte(`{"success":true,"data":{"id":5,"status":"RESOLVED"}}`))

		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/stream/clear-cache":
			_, _ = w.Write([]byte(`{"success":true,"data":{"cleared":12}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/broadcast":
			_ = json.NewDecoder(r.Body).Decode(&broadcastBody)
			_, _ = w.Write([]byte(`{"success":true,"data":{"targeted":42,"delivered":42}}`))

		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/categories/merge":
			taxMergePath = r.URL.Path
			_, _ = w.Write([]byte(`{"success":true,"data":{"movedAudios":4,"targetId":2}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tags/merge":
			taxMergePath = r.URL.Path
			_, _ = w.Write([]byte(`{"success":true,"data":{"merged":2,"targetId":1}}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/tags/unused":
			cleanupCalled = true
			_, _ = w.Write([]byte(`{"success":true,"data":{"deleted":3}}`))

		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	dir := t.TempDir()
	v, err := vault.Open(filepath.Join(dir, "secrets"))
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}
	if err := v.SetRootPIN("", "654321", "", ""); err != nil {
		t.Fatalf("SetRootPIN: %v", err)
	}
	if err := v.SetWaveLinkAccount("stephen", "pw", ts.URL); err != nil {
		t.Fatalf("SetWaveLinkAccount: %v", err)
	}

	wl := NewWaveLinkClient(v)
	wl.http = ts.Client()
	ctx := context.Background()

	// 1. Read-only admin endpoints
	dash, err := wl.AdminDashboard(ctx, true)
	if err != nil || dash["dashboard"] == nil || dash["stream_status"] == nil || dash["import_stats"] == nil {
		t.Fatalf("AdminDashboard failed: err=%v dash=%+v", err, dash)
	}
	audList, err := wl.AdminListAudios(ctx, WaveLinkAdminAudioQuery{Status: "ACTIVE", Page: 1, PageSize: 20})
	if err != nil || strings.Contains(audList, "HUGE DESCRIPTION TO COMPACT") || !strings.Contains(audList, `"counts"`) {
		t.Fatalf("AdminListAudios compaction/counts check failed: err=%v out=%s", err, audList)
	}
	userList, err := wl.AdminListUsers(ctx, "alice", "all", "", 1, 20)
	if err != nil || strings.Contains(userList, "passwordHash") || !strings.Contains(userList, "alice") {
		t.Fatalf("AdminListUsers failed: err=%v out=%s", err, userList)
	}
	if out, err := wl.AdminListOrders(ctx, "", "PENDING", 1, 20); err != nil || !strings.Contains(out, "WL-1001") {
		t.Fatalf("AdminListOrders failed: err=%v out=%s", err, out)
	}
	if out, err := wl.AdminListTickets(ctx, "", "PENDING", "REFUND", 1, 20); err != nil || !strings.Contains(out, "WL-1001") {
		t.Fatalf("AdminListTickets failed: err=%v out=%s", err, out)
	}
	if tax, err := wl.AdminListTaxonomy(ctx, true); err != nil || tax["categories"] == nil || tax["tags"] == nil {
		t.Fatalf("AdminListTaxonomy failed: err=%v tax=%+v", err, tax)
	}
	if sys, err := wl.AdminGetSystem(ctx, "all", "", 1, 10); err != nil || sys["settings"] == nil || sys["stream"] == nil || sys["apk_links"] == nil || sys["audit_logs"] == nil {
		t.Fatalf("AdminGetSystem failed: err=%v sys=%+v", err, sys)
	}

	// 2. Audio update, refresh, check_stream, delete, bulk
	isVIP := true
	if out, err := wl.UpdateAudio(ctx, 10, WaveLinkAudioUpdateOptions{Title: "Kiem Hiep Updated", Status: "HIDDEN", IsVIPOnly: &isVIP}); err != nil || putAudioBody["status"] != "HIDDEN" || !strings.Contains(out, "Kiem Hiep Updated") {
		t.Fatalf("UpdateAudio PUT failed: err=%v body=%+v out=%s", err, putAudioBody, out)
	}
	if _, err := wl.UpdateAudio(ctx, 10, WaveLinkAudioUpdateOptions{Action: "refresh"}); err != nil {
		t.Fatalf("UpdateAudio refresh failed: %v", err)
	}
	if _, err := wl.UpdateAudio(ctx, 10, WaveLinkAudioUpdateOptions{Action: "check_stream"}); err != nil {
		t.Fatalf("UpdateAudio check_stream failed: %v", err)
	}
	if _, err := wl.DeleteAudio(ctx, 10); err != nil || deletedAudioID != "10" {
		t.Fatalf("DeleteAudio failed: err=%v deleted=%s", err, deletedAudioID)
	}
	if _, err := wl.AdminBulkAudios(ctx, WaveLinkBulkAudiosRequest{IDs: []uint{1, 2}, Action: "hide"}); err != nil || bulkAction != "hide" {
		t.Fatalf("AdminBulkAudios hide failed: err=%v action=%s", err, bulkAction)
	}
	if _, err := wl.AdminBulkAudios(ctx, WaveLinkBulkAudiosRequest{Action: "reclassify_all", Stream: "UNKNOWN"}); err != nil {
		t.Fatalf("AdminBulkAudios reclassify_all failed: %v", err)
	}
	if _, err := wl.AdminBulkAudios(ctx, WaveLinkBulkAudiosRequest{IDs: []uint{10}, Action: "check_streams"}); err != nil {
		t.Fatalf("AdminBulkAudios check_streams failed: %v", err)
	}

	// 3. Users, orders, tickets
	if _, err := wl.AdminManageUser(ctx, 7, "grant_vip", WaveLinkManageUserOptions{Days: 30}); err != nil {
		t.Fatalf("AdminManageUser grant_vip failed: %v", err)
	}
	if _, err := wl.AdminManageUser(ctx, 7, "ban", WaveLinkManageUserOptions{Reason: "spam"}); err != nil {
		t.Fatalf("AdminManageUser ban failed: %v", err)
	}
	if _, err := wl.AdminManageUser(ctx, 7, "notify", WaveLinkManageUserOptions{Title: "Hi", Message: "Msg"}); err != nil {
		t.Fatalf("AdminManageUser notify failed: %v", err)
	}
	if _, err := wl.AdminManageOrder(ctx, "WL-1001", "confirm"); err != nil || orderAction != "confirm" {
		t.Fatalf("AdminManageOrder confirm failed: err=%v action=%s", err, orderAction)
	}
	if _, err := wl.AdminManageOrder(ctx, "WL-1001", "refund"); err != nil || orderAction != "refund" {
		t.Fatalf("AdminManageOrder refund failed: err=%v action=%s", err, orderAction)
	}
	if _, err := wl.AdminUpdateTicket(ctx, 5, "RESOLVED", "Da hoan tien"); err != nil {
		t.Fatalf("AdminUpdateTicket failed: %v", err)
	}

	// 4. Settings partial merge preserves unspecified fields!
	maint := true
	if _, err := wl.AdminUpdateSettings(ctx, WaveLinkSettingsPatch{MaintenanceMode: &maint}); err != nil {
		t.Fatalf("AdminUpdateSettings failed: %v", err)
	}
	if putSettingsBody["maintenanceMode"] != true || putSettingsBody["apkArm64Url"] != "https://cdn.example.com/arm64.apk" || putSettingsBody["freeImportDailyLimit"] != float64(5) {
		t.Fatalf("AdminUpdateSettings did not preserve existing settings: %+v", putSettingsBody)
	}
	if _, err := wl.AdminClearStreamCache(ctx, ""); err != nil {
		t.Fatalf("AdminClearStreamCache failed: %v", err)
	}
	if _, err := wl.AdminBroadcast(ctx, "Thong bao", "Bao tri", "SYSTEM", "all", "/home"); err != nil || broadcastBody["audience"] != "all" {
		t.Fatalf("AdminBroadcast failed: err=%v body=%+v", err, broadcastBody)
	}

	// 5. Taxonomy merges and cleanup
	if _, err := wl.AdminManageTaxonomy(ctx, "category", "merge", WaveLinkTaxonomyOptions{SourceID: 3, TargetID: 2}); err != nil || taxMergePath != "/api/v1/categories/merge" {
		t.Fatalf("category merge failed: err=%v path=%s", err, taxMergePath)
	}
	if _, err := wl.AdminManageTaxonomy(ctx, "tag", "merge", WaveLinkTaxonomyOptions{SourceIDs: []uint{4, 5}, TargetID: 1}); err != nil || taxMergePath != "/api/v1/tags/merge" {
		t.Fatalf("tag merge failed: err=%v path=%s", err, taxMergePath)
	}
	if _, err := wl.AdminManageTaxonomy(ctx, "tag", "cleanup_unused", WaveLinkTaxonomyOptions{}); err != nil || !cleanupCalled {
		t.Fatalf("tag cleanup_unused failed: err=%v called=%v", err, cleanupCalled)
	}

	// 6. Zero-Trust 5-min Fresh Root PIN check
	if blocked := wl.checkFreshSensitivePIN("", "wl_delete_audio 10"); blocked == nil || blocked["blocked_requires_pin"] != true {
		t.Fatalf("expected checkFreshSensitivePIN to block without approval, got %+v", blocked)
	}
	if blocked := wl.checkFreshSensitivePIN("000000", "wl_delete_audio 10"); blocked == nil || blocked["blocked_requires_pin"] != true {
		t.Fatalf("expected wrong PIN to block, got %+v", blocked)
	}
	if _, err := v.VerifyFreshSensitivePIN("owner", "654321", "test"); err != nil {
		t.Fatalf("VerifyFreshSensitivePIN: %v", err)
	}
	if blocked := wl.checkFreshSensitivePIN("", "wl_delete_audio 10"); blocked != nil {
		t.Fatalf("expected approved 5-min session to pass checkFreshSensitivePIN, got %+v", blocked)
	}
}
