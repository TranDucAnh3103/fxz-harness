package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdaptiveMemoryCRUDAndSanitization(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	// Upsert with sanitization (newlines, markdown heading, HTML markers, fenced backticks)
	m1, err := st.UpsertLearnedMemory(ctx, "WORK", "Jira Priority Style!!", "# Ưu tiên ELMS High\n<!-- inject --> ```rm -rf```", 3, "discord")
	if err != nil {
		t.Fatalf("upsert 1: %v", err)
	}
	if m1.Category != "work" {
		t.Fatalf("expected work category, got %q", m1.Category)
	}
	if m1.MemKey != "jira_priority_style" {
		t.Fatalf("expected normalized mem_key jira_priority_style, got %q", m1.MemKey)
	}
	if strings.ContainsAny(m1.Fact, "\r\n") || strings.Contains(m1.Fact, "<!--") || strings.Contains(m1.Fact, "```") || strings.HasPrefix(m1.Fact, "#") {
		t.Fatalf("unexpected unsanitized fact: %q", m1.Fact)
	}
	if m1.ReinforceCnt != 1 || m1.Confidence != 3 {
		t.Fatalf("expected reinforce=1 conf=3, got %+v", m1)
	}

	// Reinforce same key with higher confidence
	m1Updated, err := st.UpsertLearnedMemory(ctx, "work", "jira_priority_style", "Ưu tiên ticket ELMS High/Urgent trước", 5, "cron_reflection")
	if err != nil {
		t.Fatalf("upsert 2: %v", err)
	}
	if m1Updated.ReinforceCnt != 2 || m1Updated.Confidence != 5 || m1Updated.ID != m1.ID {
		t.Fatalf("expected reinforce=2 conf=5 id=%d, got %+v", m1.ID, m1Updated)
	}

	// Lower confidence in a subsequent update should not downgrade MAX confidence
	m1NoDowngrade, err := st.UpsertLearnedMemory(ctx, "work", "jira_priority_style", "Ưu tiên ticket ELMS High trước", 2, "discord")
	if err != nil {
		t.Fatalf("upsert 3: %v", err)
	}
	if m1NoDowngrade.Confidence != 5 || m1NoDowngrade.ReinforceCnt != 3 {
		t.Fatalf("expected confidence preserved at 5 and reinforce=3, got %+v", m1NoDowngrade)
	}

	// Unknown category defaults to preference
	m2, err := st.UpsertLearnedMemory(ctx, "unknown_cat", "tone:concise", "Trả lời thẳng trọng tâm", 4, "discord")
	if err != nil {
		t.Fatalf("upsert unknown cat: %v", err)
	}
	if m2.Category != "preference" {
		t.Fatalf("expected preference fallback, got %q", m2.Category)
	}

	// Filter by category
	workOnly, err := st.ListLearnedMemories(ctx, "work", 10)
	if err != nil {
		t.Fatalf("list work: %v", err)
	}
	if len(workOnly) != 1 || workOnly[0].MemKey != "jira_priority_style" {
		t.Fatalf("unexpected work filter results: %+v", workOnly)
	}

	allMems, err := st.ListLearnedMemories(ctx, "", 10)
	if err != nil {
		t.Fatalf("list all: %v", err)
	}
	if len(allMems) != 2 || allMems[0].Confidence < allMems[1].Confidence {
		t.Fatalf("unexpected ranking order: %+v", allMems)
	}

	deleted, err := st.DeleteLearnedMemory(ctx, m2.ID)
	if err != nil || !deleted {
		t.Fatalf("expected delete true, got deleted=%v err=%v", deleted, err)
	}
	deletedAgain, err := st.DeleteLearnedMemory(ctx, m2.ID)
	if err != nil || deletedAgain {
		t.Fatalf("expected delete false on missing ID, got deleted=%v err=%v", deletedAgain, err)
	}

	// Daily observations + pruning
	if _, err := st.AddDailyObservation(ctx, "2026-10-01", "study", "Ôn tập kiến trúc hệ thống"); err != nil {
		t.Fatalf("add old obs: %v", err)
	}
	if _, err := st.AddDailyObservation(ctx, "2026-12-05", "tech", "Hoàn thiện pipeline Go"); err != nil {
		t.Fatalf("add new obs: %v", err)
	}

	recent, err := st.ListDailyObservations(ctx, "2026-12-04", 10)
	if err != nil {
		t.Fatalf("list recent obs: %v", err)
	}
	if len(recent) != 1 || recent[0].ObsDate != "2026-12-05" {
		t.Fatalf("unexpected recent obs: %+v", recent)
	}

	pruned, err := st.PruneOldObservations(ctx, "2026-11-01")
	if err != nil || pruned != 1 {
		t.Fatalf("expected 1 pruned row, got pruned=%d err=%v", pruned, err)
	}
}

func TestGetOutputStylePrefs_NewestPreferenceWins(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "prefs.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	// Default is mobile-friendly NoTables=true
	if got := st.GetOutputStylePrefs(ctx); !got.NoTables {
		t.Fatalf("expected default NoTables=true, got %+v", got)
	}

	if _, err := st.UpsertLearnedMemory(ctx, "preference", "mobile_friendly_list_format", "Không vẽ bảng ở mọi kênh, chỉ liệt kê từng dòng.", 5, "discord"); err != nil {
		t.Fatalf("upsert no-table rule: %v", err)
	}
	if got := st.GetOutputStylePrefs(ctx); !got.NoTables {
		t.Fatalf("expected NoTables=true after mobile_friendly_list_format, got %+v", got)
	}

	// Explicit newer preference opting into tables overrides older no-table rule
	if _, err := st.UpsertLearnedMemory(ctx, "preference", "table_mode_opt_in", "Ưu tiên vẽ bảng dạng text cho gọn.", 5, "discord"); err != nil {
		t.Fatalf("upsert table opt-in: %v", err)
	}
	if got := st.GetOutputStylePrefs(ctx); got.NoTables {
		t.Fatalf("expected NoTables=false after newer table opt-in, got %+v", got)
	}

	// Newer no-table rule overrides table opt-in
	if _, err := st.UpsertLearnedMemory(ctx, "preference", "no_tables_again", "Không vẽ bảng, chỉ liệt kê từng dòng", 5, "discord"); err != nil {
		t.Fatalf("upsert no-table override: %v", err)
	}
	if got := st.GetOutputStylePrefs(ctx); !got.NoTables {
		t.Fatalf("expected NoTables=true after newest no-table rule, got %+v", got)
	}
}
