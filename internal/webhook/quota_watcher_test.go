package webhook

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpeco"
	"github.com/tranducanh3103/harness-agent/internal/store"
)

func TestQuotaAlertAccountGroupingDeduplicatesHeadersAndPreview(t *testing.T) {
	loc := time.FixedZone("ICT", 7*3600)
	alerts := []mcpeco.QuotaStatusItem{
		{ConnectionID: "ag-1", Provider: "antigravity", Account: "lamphong6769@gmail.com", ModelID: "gemini-4-neon-high", RemainingPct: 20, ResetAt: "2026-12-28T18:00:01Z", StatusTier: "red"},
		{ConnectionID: "ag-1", Provider: "antigravity", Account: "lamphong6769@gmail.com", ModelID: "gemini_session", RemainingPct: 20, ResetAt: "2026-12-28T18:00:01Z", StatusTier: "red"},
		{ConnectionID: "ag-1", Provider: "antigravity", Account: "lamphong6769@gmail.com", ModelID: "gemini_weekly", RemainingPct: 50, ResetAt: "2026-12-29T08:11:53Z", StatusTier: "yellow"},
	}

	embed := buildQuotaAlertEmbed(alerts, loc)
	if count := strings.Count(embed.Description, "**lamphong6769** · Antigravity"); count != 1 {
		t.Fatalf("expected account header once, got %d in:\n%s", count, embed.Description)
	}
	if !strings.Contains(embed.Description, "🔴 **20%**") || !strings.Contains(embed.Description, "🟡 **50%**") {
		t.Fatalf("expected both sub-pools under the same account, got:\n%s", embed.Description)
	}
	if strings.Count(embed.NotificationPreview, "lamphong6769") != 1 {
		t.Fatalf("expected account once in preview, got %q", embed.NotificationPreview)
	}
	if !strings.Contains(embed.NotificationPreview, "lamphong6769 20%") {
		t.Fatalf("expected lowest pct in preview, got %q", embed.NotificationPreview)
	}
	if embed.Footer == nil || !strings.Contains(embed.Footer.Text, "4 giờ/lần") {
		t.Fatalf("expected 4h cadence footer, got %+v", embed.Footer)
	}
}

func TestNormalizeQuotaResetBucketIgnoresSecondJitter(t *testing.T) {
	a := normalizeQuotaResetBucket("2026-12-29T08:11:52Z")
	b := normalizeQuotaResetBucket("2026-12-29T08:19:59.999Z")
	c := normalizeQuotaResetBucket("2026-12-29T08:20:00Z")
	if a != b || a != "2026-12-29T08:10:00Z" {
		t.Fatalf("expected jittered timestamps in same 10m bucket, got a=%q b=%q", a, b)
	}
	if c == a {
		t.Fatalf("expected next 10m bucket to differ, got %q", c)
	}
}

func TestPollQuotaOnceEnforces4HourCooldownHysteresisAndRetry(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "quota.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	var (
		usageJSON atomic.Value
		failSend  atomic.Bool
		sentCount atomic.Int32
	)
	setQuota := func(pct float64, resetAt string) {
		raw, _ := json.Marshal(map[string]any{
			"quotas": map[string]any{
				"gemini_weekly": map[string]any{
					"remainingPercentage": pct,
					"resetAt":             resetAt,
				},
			},
		})
		usageJSON.Store(raw)
	}

	routerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth/login":
			w.WriteHeader(http.StatusOK)
		case "/api/providers":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"connections": []map[string]any{
					{"id": "ag-1", "provider": "antigravity", "name": "lamphong6769@gmail.com", "isActive": true},
				},
			})
		case "/api/usage/ag-1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(usageJSON.Load().([]byte))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer routerSrv.Close()

	envPath := filepath.Join(t.TempDir(), "9router.env")
	if err := os.WriteFile(envPath, []byte("INITIAL_PASSWORD=test-pw\n"), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}

	discordSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failSend.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		sentCount.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer discordSrv.Close()

	srv := NewServer(Config{
		Store:    st,
		Notifier: NewDiscordNotifier(discordSrv.URL, "", "", discordSrv.Client()),
	})
	nr := mcpeco.NewNineRouterClient(routerSrv.URL, envPath)
	base := time.Date(2026, 12, 28, 13, 15, 0, 0, time.UTC)

	// 1. Send failure does NOT persist digest state -> next poll retries cleanly.
	failSend.Store(true)
	setQuota(50, "2026-12-29T08:11:52Z")
	srv.pollQuotaOnce(ctx, nr, "ch-1", 4*time.Hour, base)
	if sentCount.Load() != 0 {
		t.Fatalf("expected 0 sent on failure, got %d", sentCount.Load())
	}
	if _, ok, _ := st.GetQuotaAlertState(ctx, quotaDigestStateKey); ok {
		t.Fatalf("digest state must not be saved when send fails")
	}

	// 2. First successful yellow alert (20:15 ICT).
	failSend.Store(false)
	srv.pollQuotaOnce(ctx, nr, "ch-1", 4*time.Hour, base.Add(5*time.Minute))
	if sentCount.Load() != 1 {
		t.Fatalf("expected 1 sent alert, got %d", sentCount.Load())
	}

	// 3. Even if quota drops to red (20%) 15m later or reset_at jitters, 4h cooldown blocks spam!
	setQuota(20, "2026-12-29T08:11:59Z")
	srv.pollQuotaOnce(ctx, nr, "ch-1", 4*time.Hour, base.Add(20*time.Minute))
	srv.pollQuotaOnce(ctx, nr, "ch-1", 4*time.Hour, base.Add(3*time.Hour+59*time.Minute))
	if sentCount.Load() != 1 {
		t.Fatalf("expected cooldown to block alerts within 4h, got %d", sentCount.Load())
	}

	// 4. After 4h, brief tick to 51% (below 55% hysteresis) must NOT clear previous yellow state -> no repeat alert at 50%!
	setQuota(51, "2026-12-29T08:11:59Z")
	srv.pollQuotaOnce(ctx, nr, "ch-1", 4*time.Hour, base.Add(4*time.Hour+10*time.Minute))
	setQuota(50, "2026-12-29T08:11:55Z")
	srv.pollQuotaOnce(ctx, nr, "ch-1", 4*time.Hour, base.Add(4*time.Hour+15*time.Minute))
	if sentCount.Load() != 1 {
		t.Fatalf("expected unchanged yellow (with 51%% flap & 4s jitter) to stay suppressed, got %d", sentCount.Load())
	}

	// 5. After 4h, escalation to red (20%) sends exactly 1 reminder.
	setQuota(20, "2026-12-29T08:11:55Z")
	srv.pollQuotaOnce(ctx, nr, "ch-1", 4*time.Hour, base.Add(4*time.Hour+20*time.Minute))
	if sentCount.Load() != 2 {
		t.Fatalf("expected escalation to red after 4h to send, got %d", sentCount.Load())
	}

	// 6. Another 4h later, still red (20%) reminds once more (every 4h while critical).
	srv.pollQuotaOnce(ctx, nr, "ch-1", 4*time.Hour, base.Add(8*time.Hour+25*time.Minute))
	if sentCount.Load() != 3 {
		t.Fatalf("expected ongoing red reminder after 4h, got %d", sentCount.Load())
	}

	// 7. Recovery >= 55% clears state cleanly, so a subsequent drop to 50% (after 4h) alerts again.
	setQuota(60, "2026-12-29T08:11:55Z")
	srv.pollQuotaOnce(ctx, nr, "ch-1", 4*time.Hour, base.Add(12*time.Hour+30*time.Minute))
	if _, ok, _ := st.GetQuotaAlertState(ctx, "acct:antigravity|lamphong6769"); ok {
		t.Fatalf("expected account state cleared after recovery to 60%%")
	}
	setQuota(50, "2026-12-29T08:11:55Z")
	srv.pollQuotaOnce(ctx, nr, "ch-1", 4*time.Hour, base.Add(12*time.Hour+35*time.Minute))
	if sentCount.Load() != 4 {
		t.Fatalf("expected fresh alert after full recovery and drop, got %d", sentCount.Load())
	}
}
