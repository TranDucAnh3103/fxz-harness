package webhook

import (
	"strings"
	"testing"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpeco"
	"github.com/tranducanh3103/harness-agent/internal/mcpservers/gitsys"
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
	if len(issues) != 1 || !strings.Contains(issues[0], "Disk cao: `87.6%`") {
		t.Fatalf("expected clean Disk alert issue, got %+v", issues)
	}
	if strings.Contains(issues[0], "Ổ đĩa") || strings.Contains(issues[0], "'/'") || strings.Contains(issues[0], "`/`") {
		t.Fatalf("health issue must not mention '/': %s", issues[0])
	}

	alertMsg := formatHealthAlertMessage(v, issues)
	recMsg := formatHealthRecoveryMessage(v)
	for _, msg := range []string{alertMsg, recMsg} {
		if !strings.Contains(msg, "CPU: `24.5%`") {
			t.Fatalf("expected CPU percentage in message, got:\n%s", msg)
		}
		if !strings.Contains(msg, "Disk: `255.0 / 291.0 GiB (87.6%)`") {
			t.Fatalf("expected clean Disk readout in message, got:\n%s", msg)
		}
		if strings.Contains(msg, "Load:") || strings.Contains(msg, "Disk `/`") || strings.Contains(msg, "'/'") {
			t.Fatalf("message must not contain Load or Disk '/':\n%s", msg)
		}
	}
}
