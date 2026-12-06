package webhook

import (
	"strings"
	"testing"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpeco"
	"github.com/tranducanh3103/harness-agent/internal/store"
)

func TestWatcherFormattersRespectNoTablesPreference(t *testing.T) {
	loc := time.FixedZone("ICT", 7*3600)
	noTable := store.OutputStylePrefs{NoTables: true}
	withTable := store.OutputStylePrefs{NoTables: false}

	// 1. Quota watcher
	alerts := []mcpeco.QuotaStatusItem{
		{Provider: "antigravity", ModelID: "gemini_weekly", RemainingPct: 0, ResetAt: "2026-12-06T05:15:00Z", StatusTier: "red"},
	}
	qList := formatQuotaAlertMessage(alerts, loc, noTable)
	if strings.Contains(qList, "```text") || strings.Contains(qList, "---+---") {
		t.Fatalf("expected list-only quota alert without ASCII table, got:\n%s", qList)
	}
	if !strings.Contains(qList, "`[CRIT]` `antigravity` / `gemini_weekly`") || !strings.Contains(qList, "12:15 06/12") {
		t.Fatalf("unexpected quota alert content:\n%s", qList)
	}
	qTable := formatQuotaAlertMessage(alerts, loc, withTable)
	if !strings.Contains(qTable, "```text") || !strings.Contains(qTable, "---+---") {
		t.Fatalf("expected ASCII table when NoTables=false, got:\n%s", qTable)
	}

	// 2. YouTube watcher
	ytItems := []mcpeco.SyncResult{
		{VideoID: "vid1", Title: "Video 1", CategoryName: "Podcast", Tags: []string{"go", "ai"}, Status: "imported", WebURL: "https://wavelink-audio-app.zhost.education/player/1"},
		{VideoID: "vid2", Title: "Video 2", CategoryName: "Podcast", Tags: []string{"go"}, Status: "imported", WebURL: "https://wavelink-audio-app.zhost.education/player/2"},
		{VideoID: "vid3", Title: "Video 3", Status: "failed", Error: "401 unauthorized"},
	}
	yList := formatYouTubeSyncMessage(ytItems, noTable)
	if strings.Contains(yList, "```text") || strings.Contains(yList, "---+---") {
		t.Fatalf("expected list-only YouTube sync message, got:\n%s", yList)
	}
	if !strings.Contains(yList, "`[OK]` **Video 1**") || !strings.Contains(yList, "`[ERR]` **Video 3**") || !strings.Contains(yList, "401 unauthorized") {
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
	yTable := formatYouTubeSyncMessage(ytItems, withTable)
	if !strings.Contains(yTable, "```text") {
		t.Fatalf("expected ASCII table when NoTables=false, got:\n%s", yTable)
	}

	// 3. Boot reporter
	tunnels := map[string]string{
		"wavelink":  "https://wl.example",
		"memostack": "https://ms.example",
		"nodepilot": "https://np.example",
	}
	bList := formatBootReportMessage(1, "2026-12-06 12:00:00 ICT", 42, "[OK] All good", tunnels, []string{"9router=active"}, noTable)
	if strings.Contains(bList, "```text") || strings.Contains(bList, "---+---") {
		t.Fatalf("expected list-only boot report, got:\n%s", bList)
	}
	if !strings.Contains(bList, "- WaveLink URL: https://wl.example") ||
		!strings.Contains(bList, "- MemoStack URL: <https://ms.example>") ||
		!strings.Contains(bList, "- NodePilot URL: <https://np.example>") {
		t.Fatalf("unexpected boot report list content:\n%s", bList)
	}
	bTable := formatBootReportMessage(1, "2026-12-06 12:00:00 ICT", 42, "[OK] All good", tunnels, []string{"9router=active"}, withTable)
	if !strings.Contains(bTable, "```text") {
		t.Fatalf("expected ASCII table when NoTables=false, got:\n%s", bTable)
	}
}
