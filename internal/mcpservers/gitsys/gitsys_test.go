package gitsys

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFilterUnifiedDiff(t *testing.T) {
	raw := strings.Join([]string{
		"diff --git a/go.sum b/go.sum",
		"+github.com/foo/bar v1.0.0 h1:abc",
		"diff --git a/internal/app/app.go b/internal/app/app.go",
		"+func Run() error { return nil }",
		"diff --git a/web/app.min.js b/web/app.min.js",
		"+console.log(1)",
	}, "\n")

	res := FilterUnifiedDiff(raw, 4096)
	if len(res.FilesIncluded) != 1 || res.FilesIncluded[0] != "internal/app/app.go" {
		t.Fatalf("expected only internal/app/app.go included, got %+v", res.FilesIncluded)
	}
	if len(res.OmittedFiles) != 2 {
		t.Fatalf("expected 2 omitted files (go.sum + app.min.js), got %+v", res.OmittedFiles)
	}
	if strings.Contains(res.DiffText, "go.sum") || strings.Contains(res.DiffText, "app.min.js") {
		t.Fatalf("omitted files leaked into DiffText:\n%s", res.DiffText)
	}
}

func TestReadTunnelURLs(t *testing.T) {
	dir := t.TempDir()
	waveLog := filepath.Join(dir, "quick-tunnel.log")
	err := os.WriteFile(waveLog, []byte(`
2026-11-20 INF |  https://old-url-one.trycloudflare.com
2026-12-04 INF |  https://fresh-wave-tunnel.trycloudflare.com
`), 0o600)
	if err != nil {
		t.Fatalf("write temp log: %v", err)
	}

	rep := ReadTunnelURLs(map[string]string{
		"wavelink": waveLog,
		"missing":  filepath.Join(dir, "missing.log"),
	})

	if rep.Tunnels["wavelink"] != "https://fresh-wave-tunnel.trycloudflare.com" {
		t.Fatalf("unexpected tunnel url: %+v", rep.Tunnels)
	}
	if rep.Errors["missing"] == "" {
		t.Fatalf("expected error entry for missing log file")
	}
}

func TestReadTunnelURLsLargeFileTail(t *testing.T) {
	dir := t.TempDir()
	bigLog := filepath.Join(dir, "big-tunnel.log")
	padding := strings.Repeat("2026-11-01 INF |  https://stale-old-url.trycloudflare.com\n", 2000) // > 100 KiB
	content := padding + "2026-12-05 INF |  https://latest-tail-url.trycloudflare.com\n"
	if err := os.WriteFile(bigLog, []byte(content), 0o600); err != nil {
		t.Fatalf("write large log: %v", err)
	}

	rep := ReadTunnelURLs(map[string]string{"big": bigLog})
	if rep.Tunnels["big"] != "https://latest-tail-url.trycloudflare.com" {
		t.Fatalf("expected latest tail URL, got %+v (errors=%+v)", rep.Tunnels, rep.Errors)
	}
}

func TestReadTunnelURLsStaticNamedDomains(t *testing.T) {
	rep := ReadTunnelURLs(DefaultTunnelPaths())
	if len(rep.Errors) != 0 {
		t.Fatalf("expected no errors for static Named Tunnel URLs, got %+v", rep.Errors)
	}
	want := map[string]string{
		"wavelink":  "https://api-wavelink.stephen.id.vn",
		"memostack": "https://api-memostack.stephen.id.vn",
		"nodepilot": "https://nodepilot.stephen.id.vn",
		"9router":   "https://9router.stephen.id.vn",
	}
	for k, w := range want {
		if rep.Tunnels[k] != w {
			t.Fatalf("tunnel %s = %q, want %q", k, rep.Tunnels[k], w)
		}
	}
}

func TestGitClientRejectsTraversalRepo(t *testing.T) {
	c := NewGitClient("", "", nil)
	badRepos := []string{"", "../other/repo", "owner/repo/extra", "owner/repo?foo=bar", "owner/repo#frag"}
	for _, repo := range badRepos {
		if _, err := c.GetPRMetadata(context.Background(), "github", repo, 1); err == nil {
			t.Fatalf("expected error for invalid github repo %q", repo)
		}
		if _, err := c.GetPRDiff(context.Background(), "github", repo, 1, 1000); err == nil {
			t.Fatalf("expected error for invalid github diff repo %q", repo)
		}
	}
}

func TestWeatherClientDefaultPresets(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
			"current": {"temperature_2m": 31.5, "weather_code": 2, "wind_speed_10m": 12.0},
			"daily": {
				"time": ["2026-12-05", "2026-12-06"],
				"weather_code": [80, 1],
				"temperature_2m_max": [33.0, 34.0],
				"temperature_2m_min": [25.0, 24.5],
				"precipitation_probability_max": [60, 20],
				"precipitation_sum": [3.2, 0.0],
				"uv_index_max": [7.5, 8.0]
			}
		}`))
	}))
	defer ts.Close()

	wc := NewWeatherClient(ts.Client())
	wc.forecastBaseURL = ts.URL
	rep, err := wc.FetchWeather(context.Background(), nil)
	if err != nil {
		t.Fatalf("FetchWeather error: %v", err)
	}
	if len(rep.Locations) != 2 {
		t.Fatalf("expected 2 default HCMC locations, got %d", len(rep.Locations))
	}
	if rep.Locations[0].Location != "Thủ Đức, TP.HCM" || rep.Locations[1].Location != "Quận 1, TP.HCM" {
		t.Fatalf("unexpected location labels: %+v", rep.Locations)
	}
	if rep.Locations[0].RainChancePct != 60 || rep.Locations[0].TodayCondition != "Mưa rào rải rác" {
		t.Fatalf("unexpected forecast data: %+v", rep.Locations[0])
	}
}

func TestGitClientListOpenPRsAndHead(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/TranDucAnh3103/fxz-harness/pulls":
			_, _ = w.Write([]byte(`[{"number":5,"title":"Add watcher","draft":false,"html_url":"https://github.com/TranDucAnh3103/fxz-harness/pull/5","updated_at":"2026-12-05T10:00:00Z","user":{"login":"TranDucAnh3103"},"head":{"sha":"abc999"}}]`))
		case "/repos/TranDucAnh3103/fxz-harness/pulls/5":
			_, _ = w.Write([]byte(`{"number":5,"state":"open","title":"Add watcher","draft":false,"html_url":"https://github.com/TranDucAnh3103/fxz-harness/pull/5","updated_at":"2026-12-05T10:00:00Z","user":{"login":"TranDucAnh3103"},"head":{"sha":"abc999"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	gc := NewGitClient("tok_test", "", ts.Client())
	gc.githubBaseURL = ts.URL

	prs, err := gc.ListOpenPRs(context.Background(), "TranDucAnh3103/fxz-harness")
	if err != nil || len(prs) != 1 || prs[0].HeadSHA != "abc999" {
		t.Fatalf("unexpected ListOpenPRs: prs=%+v err=%v", prs, err)
	}
	pr, state, err := gc.GetGitHubPRHead(context.Background(), "TranDucAnh3103/fxz-harness", 5)
	if err != nil || state != "open" || pr.Number != 5 {
		t.Fatalf("unexpected GetGitHubPRHead: pr=%+v state=%s err=%v", pr, state, err)
	}
}

func TestProcStatCPUUsageParsing(t *testing.T) {
	s1 := "cpu  100 0 50 850 0 0 0 0 0 0\ncpu0 50 0 25 425 0 0 0 0 0 0\n"
	s2 := "cpu  120 0 60 920 0 0 0 0 0 0\ncpu0 60 0 30 460 0 0 0 0 0 0\n"

	t1, i1, ok1 := parseProcStatCPUTicks(s1)
	if !ok1 || t1 != 1000 || i1 != 850 {
		t.Fatalf("unexpected s1 parse: total=%d idle=%d ok=%v", t1, i1, ok1)
	}
	t2, i2, ok2 := parseProcStatCPUTicks(s2)
	if !ok2 || t2 != 1100 || i2 != 920 {
		t.Fatalf("unexpected s2 parse: total=%d idle=%d ok=%v", t2, i2, ok2)
	}
	if got := computeCPUUsagePct(t1, i1, t2, i2); got != 30.0 {
		t.Fatalf("expected 30.0%% CPU usage, got %.1f%%", got)
	}
	if got := computeCPUUsagePct(t1, i1, t1, i1); got != 0.0 {
		t.Fatalf("expected 0.0%% CPU usage for zero delta, got %.1f%%", got)
	}
	if _, _, ok := parseProcStatCPUTicks("intr 1 2 3\n"); ok {
		t.Fatalf("expected parseProcStatCPUTicks to return ok=false on invalid input")
	}

	vitals, err := ReadSystemVitals(context.Background(), false, false)
	if err != nil {
		t.Fatalf("ReadSystemVitals error: %v", err)
	}
	if vitals.CPUUsedPct <= 0 || vitals.DiskUsedPct <= 0 || vitals.RAMUsedMiB == 0 {
		t.Fatalf("expected positive CPU, Disk, and RAMUsedMiB vitals, got %+v", vitals)
	}
}
