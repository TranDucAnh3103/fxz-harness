package gitsys

import (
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
