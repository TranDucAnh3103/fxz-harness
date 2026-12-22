package webhook

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/tranducanh3103/harness-agent/internal/mcpeco"
	"github.com/tranducanh3103/harness-agent/internal/mcpservers/gitsys"
	"github.com/tranducanh3103/harness-agent/internal/store"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

func TestDiscordUIActionAPI_StoreAndFallbacks(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ui_api_test.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	v, err := vault.Open(t.TempDir())
	if err != nil {
		t.Fatalf("vault.Open: %v", err)
	}

	srv := NewServer(Config{
		InternalToken: "test-internal-token",
		Store:         st,
		Vault:         v,
	})
	t.Setenv("FXZ_IPC_REQUIRE_ENC", "false")
	t.Setenv("PICOCLAW_CONFIG", filepath.Join(t.TempDir(), "nonexistent-picoclaw.json"))
	picoclawMCPEnvOnce = sync.Once{}
	picoclawMCPEnv = nil
	t.Cleanup(func() {
		picoclawMCPEnvOnce = sync.Once{}
		picoclawMCPEnv = nil
	})
	t.Setenv("JIRA_BASE_URL", "")
	t.Setenv("JIRA_EMAIL", "")
	t.Setenv("JIRA_API_TOKEN", "")
	t.Setenv("LARK_APP_ID", "")
	t.Setenv("LARK_APP_SECRET", "")

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Tunnels endpoint returns structured map
	status, out := postInternalPlain(t, ts, "/internal/ui/action", map[string]any{"action": "tunnels"})
	if status != http.StatusOK || out["ok"] != true {
		t.Fatalf("tunnels failed: status=%d out=%+v", status, out)
	}

	// 2. GitHub watch repo / PR (via full PR URL) / list / limit / unwatch
	status, out = postInternalPlain(t, ts, "/internal/ui/action", map[string]any{
		"action": "watch_repo",
		"repo":   "TranDucAnh3103/fxz-harness",
	})
	if status != http.StatusOK || out["ok"] != true {
		t.Fatalf("watch_repo failed: status=%d out=%+v", status, out)
	}

	status, out = postInternalPlain(t, ts, "/internal/ui/action", map[string]any{
		"action": "watch_pr",
		"repo":   "https://github.com/TranDucAnh3103/fxz-harness/pull/42",
	})
	if status != http.StatusOK || out["ok"] != true || int(out["pr_number"].(float64)) != 42 {
		t.Fatalf("watch_pr URL parse failed: status=%d out=%+v", status, out)
	}

	status, out = postInternalPlain(t, ts, "/internal/ui/action", map[string]any{
		"action": "pr_limit_set",
		"limit":  12,
	})
	if status != http.StatusOK || int(out["pr_daily_limit"].(float64)) != 12 {
		t.Fatalf("pr_limit_set failed: status=%d out=%+v", status, out)
	}

	status, out = postInternalPlain(t, ts, "/internal/ui/action", map[string]any{"action": "watch_list"})
	if status != http.StatusOK || out["ok"] != true || int(out["pr_daily_limit"].(float64)) != 12 {
		t.Fatalf("watch_list failed: status=%d out=%+v", status, out)
	}
	if repos, _ := out["watched_repos"].([]any); len(repos) != 1 {
		t.Fatalf("expected 1 watched repo, got %+v", out["watched_repos"])
	}
	if prs, _ := out["watched_prs"].([]any); len(prs) != 1 {
		t.Fatalf("expected 1 watched pr, got %+v", out["watched_prs"])
	}

	status, out = postInternalPlain(t, ts, "/internal/ui/action", map[string]any{
		"action":    "unwatch_pr",
		"repo":      "tranducanh3103/fxz-harness",
		"pr_number": 42,
	})
	if status != http.StatusOK || out["removed"] != true {
		t.Fatalf("unwatch_pr failed: status=%d out=%+v", status, out)
	}

	status, out = postInternalPlain(t, ts, "/internal/ui/action", map[string]any{
		"action": "unwatch_repo",
		"repo":   "tranducanh3103/fxz-harness",
	})
	if status != http.StatusOK || out["removed"] != true {
		t.Fatalf("unwatch_repo failed: status=%d out=%+v", status, out)
	}

	// 3. Learned memory list + forget returns human-readable fact (no raw ID-only response)
	mem, err := st.UpsertLearnedMemory(ctx, "preference", "discord_ui_buttons", "Luôn trả lời bằng nút bấm trực quan", 5, "user")
	if err != nil {
		t.Fatalf("UpsertLearnedMemory: %v", err)
	}
	status, out = postInternalPlain(t, ts, "/internal/ui/action", map[string]any{"action": "memory_list"})
	if status != http.StatusOK || out["ok"] != true {
		t.Fatalf("memory_list failed: status=%d out=%+v", status, out)
	}
	status, out = postInternalPlain(t, ts, "/internal/ui/action", map[string]any{
		"action": "memory_forget",
		"id":     fmt.Sprintf("%d", mem.ID),
	})
	if status != http.StatusOK || out["removed"] != true || out["fact"] != "Luôn trả lời bằng nút bấm trực quan" {
		t.Fatalf("memory_forget should return removed human fact, got status=%d out=%+v", status, out)
	}

	// 4. Notes save + list
	status, out = postInternalPlain(t, ts, "/internal/ui/action", map[string]any{
		"action":   "notes_save",
		"category": "work",
		"title":    "Kế hoạch nâng cấp Discord UX",
		"content":  "Dùng nút bấm và dropdown thay cho mã lệnh.",
	})
	if status != http.StatusOK || out["ok"] != true {
		t.Fatalf("notes_save failed: status=%d out=%+v", status, out)
	}
	status, out = postInternalPlain(t, ts, "/internal/ui/action", map[string]any{
		"action": "notes_list",
		"query":  "Discord UX",
	})
	if status != http.StatusOK || out["ok"] != true {
		t.Fatalf("notes_list failed: status=%d out=%+v", status, out)
	}
	if notes, _ := out["notes"].([]any); len(notes) != 1 {
		t.Fatalf("expected 1 saved note, got %+v", out["notes"])
	}

	// 5. YouTube list + unwatch returns human-readable playlist title
	watchKey, err := st.WatchYouTubePlaylist(ctx, "PL1234567890ABCDEF", "Nhạc tập trung làm việc", "chan-1", "acct-1")
	if err != nil {
		t.Fatalf("WatchYouTubePlaylist: %v", err)
	}
	status, out = postInternalPlain(t, ts, "/internal/ui/action", map[string]any{"action": "yt_list"})
	if status != http.StatusOK || out["ok"] != true {
		t.Fatalf("yt_list failed: status=%d out=%+v", status, out)
	}
	status, out = postInternalPlain(t, ts, "/internal/ui/action", map[string]any{
		"action":   "yt_unwatch",
		"playlist": watchKey,
	})
	if status != http.StatusOK || out["removed"] != true || out["title"] != "Nhạc tập trung làm việc" {
		t.Fatalf("yt_unwatch must resolve human title, got status=%d out=%+v", status, out)
	}

	// 6. Jira & Lark fall back gracefully when credentials are not configured in webhook-bridge env
	status, out = postInternalPlain(t, ts, "/internal/ui/action", map[string]any{"action": "jira_issues"})
	if status != http.StatusOK || out["fallback_to_agent"] != true {
		t.Fatalf("jira_issues expected fallback_to_agent=true, got status=%d out=%+v", status, out)
	}
	status, out = postInternalPlain(t, ts, "/internal/ui/action", map[string]any{"action": "lark_schedule"})
	if status != http.StatusOK || out["fallback_to_agent"] != true {
		t.Fatalf("lark_schedule expected fallback_to_agent=true, got status=%d out=%+v", status, out)
	}

	// 7. Unknown action returns clean 400
	status, out = postInternalPlain(t, ts, "/internal/ui/action", map[string]any{"action": "non_existent_op"})
	if status != http.StatusBadRequest || out["ok"] != false {
		t.Fatalf("unknown action expected 400, got status=%d out=%+v", status, out)
	}
}

func TestUIConfigEnvFallsBackToPicoclawConfigJSON(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{
			name: "tools.mcp.servers",
			raw:  `{"tools":{"mcp":{"servers":{"fxz":{"env":{"JIRA_BASE_URL":"https://jira.local","LARK_APP_ID":"cli_test"}}}}}}`,
		},
		{
			name: "tools.mcpServers",
			raw:  `{"tools":{"mcpServers":{"fxz":{"env":{"JIRA_BASE_URL":"https://jira.local","LARK_APP_ID":"cli_test"}}}}}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfgPath := filepath.Join(t.TempDir(), "picoclaw-config.json")
			if err := os.WriteFile(cfgPath, []byte(tc.raw), 0o600); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}
			t.Setenv("PICOCLAW_CONFIG", cfgPath)
			t.Setenv("JIRA_BASE_URL", "")
			t.Setenv("LARK_APP_ID", "")
			picoclawMCPEnvOnce = sync.Once{}
			picoclawMCPEnv = nil
			t.Cleanup(func() {
				picoclawMCPEnvOnce = sync.Once{}
				picoclawMCPEnv = nil
			})
			if got := uiConfigEnv("JIRA_BASE_URL"); got != "https://jira.local" {
				t.Fatalf("uiConfigEnv(JIRA_BASE_URL) = %q, want https://jira.local", got)
			}
			if got := uiConfigEnv("LARK_APP_ID"); got != "cli_test" {
				t.Fatalf("uiConfigEnv(LARK_APP_ID) = %q, want cli_test", got)
			}
		})
	}
}

func TestDiscordComponentsFilteringAndAlertButtons(t *testing.T) {
	rows := []DiscordActionRow{
		makeActionRow(
			makeCustomButton("Kiểm tra máy chủ", "ui:go:check-server", discordButtonPrimary),
			makeLinkButton("Mở WaveLink", "https://wavelink-audio-app.zhost.education"),
		),
	}

	botRows := filterDiscordComponents(rows, true)
	if len(botRows) != 1 || len(botRows[0].Components) != 2 {
		t.Fatalf("bot mode should keep custom + link buttons, got %+v", botRows)
	}

	webhookRows := filterDiscordComponents(rows, false)
	if len(webhookRows) != 1 || len(webhookRows[0].Components) != 1 || webhookRows[0].Components[0].Style != discordButtonLink {
		t.Fatalf("webhook-only mode must strip custom_id buttons and keep only link buttons, got %+v", webhookRows)
	}

	// Verify webhook-only SendEmbedAlert strips custom_id buttons while keeping link buttons.
	var lastPayload string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		lastPayload = string(raw)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	n := NewDiscordNotifier(srv.URL, "", "", srv.Client())
	if err := n.SendEmbedAlert(context.Background(), DiscordEmbed{
		Title:      "Test",
		Components: rows,
	}); err != nil {
		t.Fatalf("SendEmbedAlert: %v", err)
	}
	if strings.Contains(lastPayload, "ui:go:check-server") {
		t.Fatalf("webhook-only payload must not contain custom_id buttons: %s", lastPayload)
	}
	if !strings.Contains(lastPayload, `"style":5`) || !strings.Contains(lastPayload, "Mở WaveLink") {
		t.Fatalf("webhook-only payload should preserve link button: %s", lastPayload)
	}

	// Validate all proactive alert embed builders attach valid buttons and contain zero raw slash-command instructions.
	loc := time.FixedZone("ICT", 7*3600)
	embeds := map[string]DiscordEmbed{
		"quota": buildQuotaAlertEmbed([]mcpeco.QuotaStatusItem{
			{Provider: "openai", Account: "plus@example.com", ModelID: "gpt-5-mini", RemainingPct: 12, ResetAt: "2026-12-09T18:00:00Z", StatusTier: "red"},
		}, loc),
		"boot": buildBootReportEmbed(3, "2026-12-09 22:15:00 ICT", 42, "", "OK",
			map[string]string{"nodepilot": "https://np.example", "wavelink": "https://wl.example"},
			[]string{"9router=active"}, []string{"wavelink-backend=up"}),
		"health_alert": buildHealthAlertEmbed(gitsys.SystemVitals{
			Hostname: "homeserver", CPUUsedPct: 92, RAMUsedMiB: 3100, RAMTotalMiB: 3500, RAMUsedPct: 88, DiskUsedPct: 75,
		}, []string{"CPU cao: **92.0%**"}),
		"pr": buildPRNotificationEmbed("PR mới", "owner/repo", 10, "Upgrade Discord UI", "stephen", "feat", "main", "abc1234", "https://github.com/owner/repo/pull/10", 1, 5, 2, 1, 5),
		"yt": buildYouTubeSyncEmbed([]mcpeco.SyncResult{
			{VideoID: "v1", Title: "Lo-fi Mix", Status: "imported", WebURL: "https://wavelink-audio-app.zhost.education/player/1"},
		}),
	}

	rawCmdLeaks := []string{"Gõ /quota", "chạy /", "/check-server", "/np-logs", "/yt-sync", "/yt-list", "/router-oauth"}
	for name, emb := range embeds {
		if len(emb.Components) == 0 {
			t.Fatalf("%s embed missing interactive button rows", name)
		}
		if len(emb.Components) > 5 {
			t.Fatalf("%s embed exceeds 5 component rows: %d", name, len(emb.Components))
		}
		seenIDs := make(map[string]bool)
		for _, row := range emb.Components {
			if len(row.Components) == 0 || len(row.Components) > 5 {
				t.Fatalf("%s embed has invalid button count in row: %d", name, len(row.Components))
			}
			for _, b := range row.Components {
				if n := utf8.RuneCountInString(b.Label); n < 1 || n > 80 {
					t.Fatalf("%s button label length %d invalid: %q", name, n, b.Label)
				}
				if b.Style != discordButtonLink {
					if len(b.CustomID) == 0 || len(b.CustomID) > 100 {
						t.Fatalf("%s button custom_id invalid: %q", name, b.CustomID)
					}
					if seenIDs[b.CustomID] {
						t.Fatalf("%s duplicate button custom_id: %q", name, b.CustomID)
					}
					seenIDs[b.CustomID] = true
				}
			}
		}
		joined := emb.Title + "\n" + emb.Description
		if emb.Footer != nil {
			joined += "\n" + emb.Footer.Text
		}
		for _, f := range emb.Fields {
			joined += "\n" + f.Name + " " + f.Value
		}
		for _, leak := range rawCmdLeaks {
			if strings.Contains(joined, leak) {
				t.Fatalf("%s embed leaked raw slash command hint %q in:\n%s", name, leak, joined)
			}
		}
	}
}
