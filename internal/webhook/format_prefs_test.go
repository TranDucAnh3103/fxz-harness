package webhook

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpeco"
	"github.com/tranducanh3103/harness-agent/internal/mcpservers/gitsys"
	"github.com/tranducanh3103/harness-agent/internal/store"
)

func TestWatcherFormattersCleanAndGrouped(t *testing.T) {
	loc := time.FixedZone("ICT", 7*3600)
	noTable := store.OutputStylePrefs{NoTables: true}
	withTable := store.OutputStylePrefs{NoTables: false}

	// 1. Quota watcher — 13 antigravity models sharing the same pool -> 1 grouped block (plus a red pool rendered first)
	alerts := []mcpeco.QuotaStatusItem{
		{Provider: "antigravity", Account: "lamphong6769@gmail.com", ModelID: "gemini-3.1-flash-image", RemainingPct: 44, ResetAt: "2026-12-09T19:23:00Z", StatusTier: "yellow"},
		{Provider: "antigravity", Account: "lamphong6769@gmail.com", ModelID: "gemini-4-carbon-high", RemainingPct: 44, ResetAt: "2026-12-09T19:23:00Z", StatusTier: "yellow"},
		{Provider: "antigravity", Account: "lamphong6769@gmail.com", ModelID: "gemini-4-carbon-low", RemainingPct: 44, ResetAt: "2026-12-09T19:23:00Z", StatusTier: "yellow"},
		{Provider: "antigravity", Account: "lamphong6769@gmail.com", ModelID: "gemini-4-carbon-medium", RemainingPct: 44, ResetAt: "2026-12-09T19:23:00Z", StatusTier: "yellow"},
		{Provider: "antigravity", Account: "lamphong6769@gmail.com", ModelID: "gemini-4-hydrogen-high", RemainingPct: 44, ResetAt: "2026-12-09T19:23:00Z", StatusTier: "yellow"},
		{Provider: "antigravity", Account: "lamphong6769@gmail.com", ModelID: "gemini-4-hydrogen-low", RemainingPct: 44, ResetAt: "2026-12-09T19:23:00Z", StatusTier: "yellow"},
		{Provider: "antigravity", Account: "lamphong6769@gmail.com", ModelID: "gemini-4-hydrogen-medium", RemainingPct: 44, ResetAt: "2026-12-09T19:23:00Z", StatusTier: "yellow"},
		{Provider: "antigravity", Account: "lamphong6769@gmail.com", ModelID: "gemini-4-hydrogen-xhigh", RemainingPct: 44, ResetAt: "2026-12-09T19:23:00Z", StatusTier: "yellow"},
		{Provider: "antigravity", Account: "lamphong6769@gmail.com", ModelID: "gemini-4-neon-high", RemainingPct: 44, ResetAt: "2026-12-09T19:23:00Z", StatusTier: "yellow"},
		{Provider: "antigravity", Account: "lamphong6769@gmail.com", ModelID: "gemini-4-neon-low", RemainingPct: 44, ResetAt: "2026-12-09T19:23:00Z", StatusTier: "yellow"},
		{Provider: "antigravity", Account: "lamphong6769@gmail.com", ModelID: "gemini-4-neon-medium", RemainingPct: 44, ResetAt: "2026-12-09T19:23:00Z", StatusTier: "yellow"},
		{Provider: "antigravity", Account: "lamphong6769@gmail.com", ModelID: "gemini-4-neon-xhigh", RemainingPct: 44, ResetAt: "2026-12-09T19:23:00Z", StatusTier: "yellow"},
		{Provider: "antigravity", Account: "lamphong6769@gmail.com", ModelID: "gemini_session", RemainingPct: 44, ResetAt: "2026-12-09T19:23:00Z", StatusTier: "yellow"},
	}
	qEmbed := buildQuotaAlertEmbed(alerts, loc)
	if qEmbed.Color != embedColorAmber || !strings.Contains(qEmbed.Description, "**lamphong6769** · Antigravity") || !strings.Contains(qEmbed.Description, "**44%** · 13 model chính") {
		t.Fatalf("unexpected grouped quota embed: %+v", qEmbed)
	}
	for _, prefs := range []store.OutputStylePrefs{noTable, withTable} {
		qMsg := formatQuotaAlertMessage(alerts, loc, prefs)
		for _, forbidden := range []string{"[FXZ harness]", "[WARN]", "[CRIT]", "```text", "---+---"} {
			if strings.Contains(qMsg, forbidden) {
				t.Fatalf("quota alert must not contain %q, got:\n%s", forbidden, qMsg)
			}
		}
		for _, want := range []string{
			"**lamphong6769** · Antigravity — **44%** (Mức thấp) · 13 model chính",
			"Reset `02:23 10/12`",
			"Gemini 4 Hydrogen (4)",
			"Gemini 4 Neon (4)",
			"Gemini 4 Carbon (3)",
		} {
			if !strings.Contains(qMsg, want) {
				t.Fatalf("expected %q in grouped quota alert, got:\n%s", want, qMsg)
			}
		}
	}

	// Mixed tiers: red pool renders before yellow pool.
	mixedAlerts := append(append([]mcpeco.QuotaStatusItem{}, alerts...),
		mcpeco.QuotaStatusItem{Provider: "openai", Account: "plus@example.com", ModelID: "gpt-5-mini", RemainingPct: 10, ResetAt: "2026-12-09T18:00:00Z", StatusTier: "red"},
	)
	mixedEmbed := buildQuotaAlertEmbed(mixedAlerts, loc)
	if mixedEmbed.Color != embedColorRed {
		t.Fatalf("expected red embed color when red tier present, got %x", mixedEmbed.Color)
	}
	redIdx := strings.Index(mixedEmbed.Description, "**plus** · OpenAI")
	yellowIdx := strings.Index(mixedEmbed.Description, "**lamphong6769** · Antigravity")
	if redIdx == -1 || yellowIdx == -1 || redIdx > yellowIdx {
		t.Fatalf("expected red OpenAI pool before yellow Antigravity pool, got:\n%s", mixedEmbed.Description)
	}

	// 2. YouTube watcher
	ytItems := []mcpeco.SyncResult{
		{VideoID: "vid1", Title: "Video 1", CategoryName: "Podcast", Tags: []string{"go", "ai"}, Status: "imported", WebURL: "https://wavelink-audio-app.zhost.education/player/1"},
		{VideoID: "vid2", Title: "Video 2", CategoryName: "Podcast", Tags: []string{"go"}, Status: "imported", WebURL: "https://wavelink-audio-app.zhost.education/player/2"},
		{VideoID: "vid3", Title: "Video 3", Status: "failed", Error: "401 unauthorized"},
	}
	yList := formatYouTubeSyncMessage(ytItems, noTable)
	for _, forbidden := range []string{"[FXZ harness]", "[OK]", "[SKIP]", "[ERR]", "```text", "---+---"} {
		if strings.Contains(yList, forbidden) {
			t.Fatalf("YouTube message must not contain %q, got:\n%s", forbidden, yList)
		}
	}
	if !strings.Contains(yList, "**Video 1** — Đã nhập") || !strings.Contains(yList, "**Video 3** — Lỗi: `401 unauthorized`") {
		t.Fatalf("unexpected YouTube list content:\n%s", yList)
	}
	if strings.Contains(yList, "<https://wavelink-audio-app.zhost.education/player/1>") || !strings.Contains(yList, "https://wavelink-audio-app.zhost.education/player/1") {
		t.Fatalf("expected first YouTube link to remain bare for 1 embed card, got:\n%s", yList)
	}
	if !strings.Contains(yList, "<https://wavelink-audio-app.zhost.education/player/2>") {
		t.Fatalf("expected second YouTube link to be wrapped without embed card, got:\n%s", yList)
	}
	if !strings.Contains(yList, "<"+mcpeco.WaveLinkFrontendURL+">") {
		t.Fatalf("expected footer link to be wrapped without embed card, got:\n%s", yList)
	}

	// 3. Boot reporter
	tunnels := map[string]string{
		"wavelink":  "https://wl.example",
		"memostack": "https://ms.example",
		"nodepilot": "https://np.example",
	}
	bList := formatBootReportMessage(1, "2026-12-06 12:00:00 ICT", 42, "All good", tunnels, []string{"9router=active"}, noTable)
	for _, forbidden := range []string{"[FXZ harness]", "[OK]", "[WARN]", "```text", "---+---"} {
		if strings.Contains(bList, forbidden) {
			t.Fatalf("boot report must not contain %q, got:\n%s", forbidden, bList)
		}
	}
	if !strings.Contains(bList, "- WaveLink: https://wl.example") ||
		!strings.Contains(bList, "- MemoStack: <https://ms.example>") ||
		!strings.Contains(bList, "- NodePilot: <https://np.example>") {
		t.Fatalf("unexpected boot report list content:\n%s", bList)
	}
}

func TestHealthWatcherFormatsCPUAndDiskWithoutLoadOrSlash(t *testing.T) {
	v := gitsys.SystemVitals{
		Hostname:     "homeserver310306",
		CPUUsedPct:   24.5,
		RAMTotalMiB:  3594,
		RAMUsedMiB:   1284,
		RAMAvailMiB:  2310,
		RAMUsedPct:   35.7,
		DiskUsedGiB:  255.0,
		DiskTotalGiB: 291.0,
		DiskUsedPct:  87.6,
	}

	issues := evaluateHealthIssues(v)
	if len(issues) != 1 || !strings.Contains(issues[0], "Disk gần đầy: **87.6%**") {
		t.Fatalf("expected clean Disk alert issue, got %+v", issues)
	}
	if strings.Contains(issues[0], "Ổ đĩa") || strings.Contains(issues[0], "'/'") || strings.Contains(issues[0], "`/`") {
		t.Fatalf("health issue must not mention '/': %s", issues[0])
	}

	alertMsg := formatHealthAlertMessage(v, issues)
	recMsg := formatHealthRecoveryMessage(v)
	for _, msg := range []string{alertMsg, recMsg} {
		if strings.Contains(msg, "[FXZ harness]") {
			t.Fatalf("health message must not contain [FXZ harness]:\n%s", msg)
		}
		if !strings.Contains(msg, "CPU **24.5%**") {
			t.Fatalf("expected CPU percentage in message, got:\n%s", msg)
		}
		if !strings.Contains(msg, "Disk **255.0 / 291.0 GiB (87.6%)**") {
			t.Fatalf("expected clean Disk readout in message, got:\n%s", msg)
		}
		if strings.Contains(msg, "Load:") || strings.Contains(msg, "Disk `/`") || strings.Contains(msg, "'/'") {
			t.Fatalf("message must not contain Load or Disk '/':\n%s", msg)
		}
	}
}

func TestDiscordNotifierEmbedAndOwnerPing(t *testing.T) {
	var capturedBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		capturedBody = string(raw)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	n := NewDiscordNotifier(srv.URL, "", "", srv.Client())
	n.SetOwnerUserID("833694103602331688")

	if err := n.SendEmbedAlert(context.Background(), DiscordEmbed{
		Title:       "🚀 Test Embed",
		Description: "Mobile card body",
		Color:       embedColorIndigo,
		Fields:      []DiscordEmbedField{{Name: "CPU", Value: "12%", Inline: true}},
	}); err != nil {
		t.Fatalf("SendEmbedAlert failed: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal([]byte(capturedBody), &parsed); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if parsed["content"] != "-# <@833694103602331688>" {
		t.Fatalf("expected subtle owner ping content, got %v", parsed["content"])
	}
	if !strings.Contains(capturedBody, `"users":["833694103602331688"]`) {
		t.Fatalf("expected allowed_mentions for owner, got %s", capturedBody)
	}
	if !strings.Contains(capturedBody, `"title":"🚀 Test Embed"`) {
		t.Fatalf("expected embed title, got %s", capturedBody)
	}
}
