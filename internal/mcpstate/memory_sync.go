package mcpstate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/store"
)

const (
	autoLearnedStartMarker = "<!-- AUTO_LEARNED_START -->"
	autoLearnedEndMarker   = "<!-- AUTO_LEARNED_END -->"
	maxLongTermBytes       = 6400
	maxDailyBytes          = 1800
)

// MemorySyncer safely renders SQLite adaptive memories into PicoClaw's workspace memory/ files.
type MemorySyncer struct {
	mu        sync.Mutex
	memoryDir string
}

// NewMemorySyncer constructs a syncer targeting memoryDir. Empty memoryDir makes sync a no-op.
func NewMemorySyncer(memoryDir string) *MemorySyncer {
	return &MemorySyncer{memoryDir: strings.TrimSpace(memoryDir)}
}

// Enabled reports whether a workspace memory directory is configured.
func (s *MemorySyncer) Enabled() bool {
	return s != nil && s.memoryDir != ""
}

// SyncLongTerm updates ONLY the AUTO_LEARNED marker section in <memoryDir>/MEMORY.md.
func (s *MemorySyncer) SyncLongTerm(ctx context.Context, st *store.Store) error {
	if !s.Enabled() || st == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.syncLongTermLocked(ctx, st)
}

func (s *MemorySyncer) syncLongTermLocked(ctx context.Context, st *store.Store) error {
	memories, err := st.ListLearnedMemories(ctx, "", 50)
	if err != nil {
		return fmt.Errorf("load learned memories for sync: %w", err)
	}
	block := renderLearnedBlock(memories, maxLongTermBytes)

	if err := os.MkdirAll(s.memoryDir, 0o755); err != nil {
		return fmt.Errorf("mkdir memory dir: %w", err)
	}
	memPath := filepath.Join(s.memoryDir, "MEMORY.md")

	var existing string
	if raw, err := os.ReadFile(memPath); err == nil {
		existing = string(raw)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read MEMORY.md: %w", err)
	}

	updated := spliceAutoLearnedBlock(existing, block)
	return writeFileAtomic(memPath, []byte(updated), 0o600)
}

// SyncDaily renders today's daily observations to <memoryDir>/YYYYMM/YYYYMMDD.md
// and refreshes MEMORY.md so PicoClaw invalidates its prompt cache immediately.
func (s *MemorySyncer) SyncDaily(ctx context.Context, st *store.Store, now time.Time) error {
	if !s.Enabled() || st == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	dateISO := now.Format("2006-01-02")
	obs, err := st.ListDailyObservations(ctx, dateISO, 15)
	if err != nil {
		return fmt.Errorf("load daily observations for sync: %w", err)
	}

	// Keep only entries matching today's exact date in chronological order.
	var todayObs []store.DailyObservation
	for _, o := range obs {
		if o.ObsDate == dateISO {
			todayObs = append(todayObs, o)
		}
	}
	sort.Slice(todayObs, func(i, j int) bool { return todayObs[i].ID < todayObs[j].ID })

	content := renderDailyMarkdown(dateISO, todayObs, maxDailyBytes)
	monthDir := filepath.Join(s.memoryDir, now.Format("200601"))
	if err := os.MkdirAll(monthDir, 0o755); err != nil {
		return fmt.Errorf("mkdir daily memory dir: %w", err)
	}
	dailyPath := filepath.Join(monthDir, now.Format("20060102")+".md")
	if err := writeFileAtomic(dailyPath, []byte(content), 0o600); err != nil {
		return err
	}

	// Refresh MEMORY.md so PicoClaw ContextBuilder sees an updated tracked mtime.
	return s.syncLongTermLocked(ctx, st)
}

var categoryOrder = []struct {
	key   string
	label string
}{
	{key: "preference", label: "Quy tắc bắt buộc của Stephen (Ưu tiên cao nhất — Ghi đè mọi mẫu mặc định)"},
	{key: "work", label: "Công việc"},
	{key: "study", label: "Học tập"},
	{key: "tech", label: "Kỹ thuật"},
	{key: "habit", label: "Thói quen"},
	{key: "goal", label: "Mục tiêu"},
}

func renderLearnedBlock(memories []store.LearnedMemory, maxChars int) string {
	var sb strings.Builder
	sb.WriteString(autoLearnedStartMarker)
	sb.WriteString("\n## Hồ sơ & Thói quen đã tự học\n")
	if len(memories) == 0 {
		sb.WriteString("- _(Chưa có mục tự học nào.)_\n")
		sb.WriteString(autoLearnedEndMarker)
		return sb.String()
	}

	byCat := make(map[string][]store.LearnedMemory)
	for _, m := range memories {
		byCat[m.Category] = append(byCat[m.Category], m)
	}

	budget := maxChars - len(autoLearnedEndMarker) - 2
	for _, c := range categoryOrder {
		items := byCat[c.key]
		if len(items) == 0 {
			continue
		}
		header := fmt.Sprintf("### %s\n", c.label)
		if sb.Len()+len(header) > budget {
			break
		}
		sb.WriteString(header)
		for _, m := range items {
			line := fmt.Sprintf("- [#%d] %s", m.ID, m.Fact)
			if m.ReinforceCnt > 1 {
				line += fmt.Sprintf(" (x%d)", m.ReinforceCnt)
			}
			line += "\n"
			if sb.Len()+len(line) > budget {
				break
			}
			sb.WriteString(line)
		}
	}
	sb.WriteString(autoLearnedEndMarker)
	return sb.String()
}

func renderDailyMarkdown(dateISO string, obs []store.DailyObservation, maxChars int) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("# Nhật ký FXZ harness — %s\n\n", dateISO))
	for _, o := range obs {
		line := fmt.Sprintf("- [%s] %s\n", o.Category, o.Summary)
		if sb.Len()+len(line) > maxChars {
			break
		}
		sb.WriteString(line)
	}
	return sb.String()
}

func spliceAutoLearnedBlock(existing, block string) string {
	if strings.TrimSpace(existing) == "" {
		return "# MEMORY.md — Bộ nhớ Cố định của FXZ harness\n\n" + block + "\n"
	}
	startIdx := strings.Index(existing, autoLearnedStartMarker)
	endIdx := strings.Index(existing, autoLearnedEndMarker)
	if startIdx >= 0 && endIdx > startIdx {
		before := existing[:startIdx]
		after := existing[endIdx+len(autoLearnedEndMarker):]
		return before + block + after
	}
	trimmed := strings.TrimRight(existing, "\r\n")
	return trimmed + "\n\n" + block + "\n"
}

// SyncStaticFacts renders all invariant host/port/path facts into <memoryDir>/FACTS.md.
func (s *MemorySyncer) SyncStaticFacts(ctx context.Context, st *store.Store) error {
	if !s.Enabled() || st == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	facts, err := st.ListStaticFacts(ctx, "", "")
	if err != nil {
		return fmt.Errorf("load static facts for sync: %w", err)
	}
	if err := os.MkdirAll(s.memoryDir, 0o755); err != nil {
		return fmt.Errorf("mkdir memory dir: %w", err)
	}

	var sb strings.Builder
	sb.WriteString("# FACTS.md — Thông tin Tĩnh & Port Cố định (Auto-Synced)\n")
	sb.WriteString("<!-- Không chứa secret/key/token. Đọc file này trước khi chạy vps_exec/ss/find. -->\n")

	currentCat := ""
	for _, f := range facts {
		if f.Category != currentCat {
			currentCat = f.Category
			sb.WriteString("\n## " + currentCat + "\n")
		}
		if f.Note != "" {
			sb.WriteString(fmt.Sprintf("- `%s`: `%s` (%s)\n", f.Key, f.Value, f.Note))
		} else {
			sb.WriteString(fmt.Sprintf("- `%s`: `%s`\n", f.Key, f.Value))
		}
	}

	factsPath := filepath.Join(s.memoryDir, "FACTS.md")
	return writeFileAtomic(factsPath, []byte(sb.String()), 0o600)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-mem-*")
	if err != nil {
		return fmt.Errorf("create temp file for %s: %w", path, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file %s: %w", path, err)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file %s: %w", path, err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename %s -> %s: %w", tmpPath, path, err)
	}
	cleanup = false
	return nil
}
