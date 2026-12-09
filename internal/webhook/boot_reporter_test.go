package webhook

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/store"
)

func TestParseLastShutdownReason(t *testing.T) {
	cleanRaw := `
reboot   system boot  6.8.0-151-generi Wed Dec  9 14:28   still running
shutdown system down  6.8.0-149-generi Tue Dec  8 23:04 - 14:28  (15:24)
reboot   system boot  6.8.0-149-generi Fri Nov 20 07:10 - 23:04 (18+15:53)
`
	if got := parseLastShutdownReason(cleanRaw); !strings.Contains(got, "clean shutdown") {
		t.Fatalf("expected clean shutdown, got %q", got)
	}

	crashRaw := `
reboot   system boot  6.8.0-151-generi Wed Dec  9 14:28   still running
reboot   system boot  6.8.0-149-generi Fri Nov 20 07:10 - 23:04 (18+15:53)
shutdown system down  6.8.0-142-generi Mon Oct  5 15:16 - 15:17  (00:00)
`
	if got := parseLastShutdownReason(crashRaw); !strings.Contains(got, "unclean power loss") {
		t.Fatalf("expected unclean power loss, got %q", got)
	}

	if got := parseLastShutdownReason("reboot system boot 6.8.0 still running\n"); !strings.Contains(got, "Chưa có lịch sử") {
		t.Fatalf("expected initial boot fallback, got %q", got)
	}
}

func TestEvaluateBootReadiness(t *testing.T) {
	allSvcs := map[string]string{}
	for _, u := range bootStageUnits {
		allSvcs[u] = "active"
	}
	allContainers := map[string]string{
		"wavelink-backend":      "Up 20 seconds (healthy)",
		"memostack-db":          "Up 22 seconds",
		"memostack-api":         "Up 21 seconds",
		"homeserver-watchtower": "Up 22 seconds (healthy)",
	}
	okSnap := evaluateBootReadiness(allSvcs, allContainers)
	if !okSnap.AllReady || len(okSnap.DownList) != 0 {
		t.Fatalf("expected AllReady=true, got %+v", okSnap)
	}

	// Degraded case: hscc-api activating + homeserver-watchtower missing
	allSvcs["hscc-api"] = "activating"
	delete(allContainers, "homeserver-watchtower")
	degSnap := evaluateBootReadiness(allSvcs, allContainers)
	if degSnap.AllReady || len(degSnap.DownList) != 2 {
		t.Fatalf("expected 2 down items, got %+v", degSnap)
	}
}

func TestWaitForBootReadinessPollsUntilReady(t *testing.T) {
	var calls atomic.Int32
	stopCh := make(chan struct{})
	snap, ok := waitForBootReadiness(
		context.Background(),
		stopCh,
		1*time.Millisecond,
		5*time.Millisecond,
		500*time.Millisecond,
		func(ctx context.Context) bootReadinessSnapshot {
			n := calls.Add(1)
			if n < 3 {
				return bootReadinessSnapshot{AllReady: false, DownList: []string{"systemd:mysql(activating)"}}
			}
			return bootReadinessSnapshot{AllReady: true}
		},
	)
	if !ok || !snap.AllReady || calls.Load() != 3 {
		t.Fatalf("expected 3 probe calls and AllReady=true, got ok=%v ready=%v calls=%d", ok, snap.AllReady, calls.Load())
	}
}

func TestFormatBootReportMessageWithMetaIncludesShutdownCauseAndDocker(t *testing.T) {
	tunnels := map[string]string{
		"wavelink":  "https://api-wavelink.stephen.id.vn",
		"memostack": "https://api-memostack.stephen.id.vn",
		"nodepilot": "https://nodepilot.stephen.id.vn",
		"9router":   "https://9router.stephen.id.vn",
	}
	msg := formatBootReportMessageWithMeta(
		5,
		"2026-12-09 22:15:00 ICT",
		48,
		"Mất điện đột ngột / Crash (unclean power loss)",
		"Toàn bộ dịch vụ và Docker đã sẵn sàng.",
		tunnels,
		[]string{"9router=active", "tailscaled=active"},
		[]string{"wavelink-backend=up", "homeserver-watchtower=up"},
		store.OutputStylePrefs{NoTables: true},
	)
	for _, want := range []string{
		"lần #5",
		"unclean power loss",
		"**2/2** dịch vụ",
		"**2/2** Docker",
		"https://api-wavelink.stephen.id.vn",
		"<https://api-memostack.stephen.id.vn>",
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("expected %q in formatted boot report, got:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "[FXZ harness]") {
		t.Fatalf("boot report must not contain [FXZ harness], got:\n%s", msg)
	}

	// Degraded case lists only degraded items
	degMsg := formatBootReportMessageWithMeta(
		6,
		"2026-12-09 22:20:00 ICT",
		60,
		"",
		"Cần kiểm tra",
		tunnels,
		[]string{"9router=active", "hscc-api=activating"},
		[]string{"wavelink-backend=up", "memostack-api=unhealthy"},
		store.OutputStylePrefs{NoTables: true},
	)
	for _, want := range []string{"Cần kiểm tra:", "hscc-api (activating)", "memostack-api (unhealthy)"} {
		if !strings.Contains(degMsg, want) {
			t.Fatalf("expected %q in degraded boot report, got:\n%s", want, degMsg)
		}
	}
}
