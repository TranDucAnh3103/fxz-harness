package mcpstate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/store"
)

func TestMemorySyncerPreservesMarkersAndCapsSize(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(tmp, "state.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	memDir := filepath.Join(tmp, "memory")
	if err := os.MkdirAll(memDir, 0o755); err != nil {
		t.Fatalf("mkdir memory: %v", err)
	}
	baseHeader := "# MEMORY.md\n\n- **Static:** keep-me-intact\n"
	initial := baseHeader + "\n" + autoLearnedStartMarker + "\nold-content\n" + autoLearnedEndMarker + "\n- **Footer:** keep-footer\n"
	memPath := filepath.Join(memDir, "MEMORY.md")
	if err := os.WriteFile(memPath, []byte(initial), 0o600); err != nil {
		t.Fatalf("seed MEMORY.md: %v", err)
	}

	for i := 0; i < 30; i++ {
		_, err := st.UpsertLearnedMemory(
			ctx,
			"tech",
			fmt.Sprintf("rule_%02d", i),
			strings.Repeat("Go backend optimization rule ", 4)+fmt.Sprintf("#%d", i),
			4,
			"discord",
		)
		if err != nil {
			t.Fatalf("upsert %d: %v", i, err)
		}
	}

	syncer := NewMemorySyncer(memDir)
	if err := syncer.SyncLongTerm(ctx, st); err != nil {
		t.Fatalf("SyncLongTerm: %v", err)
	}

	gotBytes, err := os.ReadFile(memPath)
	if err != nil {
		t.Fatalf("read MEMORY.md: %v", err)
	}
	got := string(gotBytes)
	if !strings.Contains(got, "- **Static:** keep-me-intact") {
		t.Fatalf("static header lost: %s", got)
	}
	if !strings.Contains(got, "- **Footer:** keep-footer") {
		t.Fatalf("footer lost: %s", got)
	}
	if strings.Contains(got, "old-content") {
		t.Fatalf("old auto-learned block not replaced: %s", got)
	}
	startIdx := strings.Index(got, autoLearnedStartMarker)
	endIdx := strings.Index(got, autoLearnedEndMarker)
	if startIdx < 0 || endIdx <= startIdx {
		t.Fatalf("markers missing: %s", got)
	}
	block := got[startIdx : endIdx+len(autoLearnedEndMarker)]
	if len(block) > maxLongTermBytes {
		t.Fatalf("auto-learned block exceeded cap %d: got %d", maxLongTermBytes, len(block))
	}

	// Daily observation sync creates YYYYMM/YYYYMMDD.md and updates MEMORY.md mtime
	now := time.Date(2026, 12, 5, 20, 0, 0, 0, time.FixedZone("ICT", 7*3600))
	if _, err := st.AddDailyObservation(ctx, "2026-12-05", "work", "Hoan thanh migration 003"); err != nil {
		t.Fatalf("AddDailyObservation: %v", err)
	}
	if err := syncer.SyncDaily(ctx, st, now); err != nil {
		t.Fatalf("SyncDaily: %v", err)
	}

	dailyPath := filepath.Join(memDir, "202612", "20261205.md")
	dailyRaw, err := os.ReadFile(dailyPath)
	if err != nil {
		t.Fatalf("read daily file %s: %v", dailyPath, err)
	}
	if !strings.Contains(string(dailyRaw), "[work] Hoan thanh migration 003") {
		t.Fatalf("unexpected daily file content: %s", string(dailyRaw))
	}
}

func TestMemorySyncerPlacesPreferenceRulesFirstWithOverrideHeader(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(tmp, "state.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	if _, err := st.UpsertLearnedMemory(ctx, "work", "jira_rule", "Check Jira ELMS", 5, "discord"); err != nil {
		t.Fatalf("upsert work: %v", err)
	}
	if _, err := st.UpsertLearnedMemory(ctx, "preference", "mobile_friendly_list_format", "Không vẽ bảng ở mọi kênh, chỉ liệt kê từng dòng.", 4, "discord"); err != nil {
		t.Fatalf("upsert preference: %v", err)
	}

	memDir := filepath.Join(tmp, "memory")
	syncer := NewMemorySyncer(memDir)
	if err := syncer.SyncLongTerm(ctx, st); err != nil {
		t.Fatalf("SyncLongTerm: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(memDir, "MEMORY.md"))
	if err != nil {
		t.Fatalf("read MEMORY.md: %v", err)
	}
	got := string(raw)
	prefIdx := strings.Index(got, "Quy tắc bắt buộc của Stephen")
	workIdx := strings.Index(got, "### Công việc")
	if prefIdx < 0 || workIdx < 0 || prefIdx >= workIdx {
		t.Fatalf("expected preference override header before work section, got:\n%s", got)
	}
	if !strings.Contains(got, "Không vẽ bảng ở mọi kênh") {
		t.Fatalf("expected preference rule content in MEMORY.md, got:\n%s", got)
	}
}
