package store

import (
	"context"
	"fmt"
	"strings"
	"unicode"
)

// LearnedMemory represents a durable preference, habit, goal, or work/study/tech fact learned about the user.
type LearnedMemory struct {
	ID           int64  `json:"id"`
	Category     string `json:"category"`
	MemKey       string `json:"mem_key"`
	Fact         string `json:"fact"`
	Confidence   int    `json:"confidence"`
	ReinforceCnt int    `json:"reinforce_cnt"`
	Source       string `json:"source"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
	LastUsedAt   string `json:"last_used_at"`
}

// DailyObservation represents an observation captured from daily work/study/tech/habit interactions.
type DailyObservation struct {
	ID        int64  `json:"id"`
	ObsDate   string `json:"obs_date"`
	Category  string `json:"category"`
	Summary   string `json:"summary"`
	CreatedAt string `json:"created_at"`
}

// NormalizeMemoryCategory restricts categories to known domains, defaulting to "preference".
func NormalizeMemoryCategory(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "work", "study", "tech", "habit", "goal", "preference", "security", "vps-jarvis":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "preference"
	}
}

func normalizeMemKey(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == ':', r == '_', r == '-':
			b.WriteRune(r)
		case unicode.IsSpace(r), r == '.', r == '/':
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_:-")
	if len(out) > 80 {
		out = out[:80]
	}
	return out
}

func sanitizeSingleLine(raw string, maxRunes int) string {
	s := strings.NewReplacer(
		"\r\n", " ",
		"\n", " ",
		"\r", " ",
		"<!--", "",
		"-->", "",
		"```", "",
	).Replace(raw)
	s = strings.TrimSpace(s)
	for strings.HasPrefix(s, "#") {
		s = strings.TrimSpace(strings.TrimPrefix(s, "#"))
	}
	fields := strings.Fields(s)
	s = strings.Join(fields, " ")
	if maxRunes > 0 {
		runes := []rune(s)
		if len(runes) > maxRunes {
			s = strings.TrimSpace(string(runes[:maxRunes]))
		}
	}
	return s
}

// UpsertLearnedMemory inserts or reinforces a learned memory keyed by normalized memKey.
func (s *Store) UpsertLearnedMemory(ctx context.Context, category, memKey, fact string, confidence int, source string) (LearnedMemory, error) {
	cat := NormalizeMemoryCategory(category)
	key := normalizeMemKey(memKey)
	if key == "" {
		return LearnedMemory{}, fmt.Errorf("mem_key must contain alphanumeric characters")
	}
	cleanFact := sanitizeSingleLine(fact, 240)
	if cleanFact == "" {
		return LearnedMemory{}, fmt.Errorf("fact is required")
	}
	if confidence < 1 {
		confidence = 3
	} else if confidence > 5 {
		confidence = 5
	}
	src := strings.TrimSpace(source)
	if src == "" {
		src = "discord"
	}

	var out LearnedMemory
	err := s.db.QueryRowContext(ctx, `
		INSERT INTO learned_memories(category, mem_key, fact, confidence, reinforce_cnt, source)
		VALUES (?, ?, ?, ?, 1, ?)
		ON CONFLICT(mem_key) DO UPDATE SET
			category      = excluded.category,
			fact          = excluded.fact,
			confidence    = MAX(learned_memories.confidence, excluded.confidence),
			reinforce_cnt = learned_memories.reinforce_cnt + 1,
			source        = excluded.source,
			updated_at    = strftime('%Y-%m-%dT%H:%M:%SZ', 'now'),
			last_used_at  = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
		RETURNING id, category, mem_key, fact, confidence, reinforce_cnt, source, created_at, updated_at, last_used_at`,
		cat, key, cleanFact, confidence, src,
	).Scan(
		&out.ID, &out.Category, &out.MemKey, &out.Fact,
		&out.Confidence, &out.ReinforceCnt, &out.Source,
		&out.CreatedAt, &out.UpdatedAt, &out.LastUsedAt,
	)
	if err != nil {
		return LearnedMemory{}, fmt.Errorf("upsert learned memory %s: %w", key, err)
	}
	return out, nil
}

// ListLearnedMemories returns learned memories ranked by confidence, reinforcement count, and recency.
func (s *Store) ListLearnedMemories(ctx context.Context, category string, limit int) ([]LearnedMemory, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	catFilter := strings.ToLower(strings.TrimSpace(category))

	var (
		query string
		args  []any
	)
	if catFilter != "" {
		query = `
			SELECT id, category, mem_key, fact, confidence, reinforce_cnt, source, created_at, updated_at, last_used_at
			FROM learned_memories
			WHERE category = ?
			ORDER BY confidence DESC, updated_at DESC, reinforce_cnt DESC, id DESC
			LIMIT ?`
		args = []any{NormalizeMemoryCategory(catFilter), limit}
	} else {
		query = `
			SELECT id, category, mem_key, fact, confidence, reinforce_cnt, source, created_at, updated_at, last_used_at
			FROM learned_memories
			ORDER BY confidence DESC, updated_at DESC, reinforce_cnt DESC, id DESC
			LIMIT ?`
		args = []any{limit}
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list learned memories: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []LearnedMemory
	for rows.Next() {
		var m LearnedMemory
		if err := rows.Scan(
			&m.ID, &m.Category, &m.MemKey, &m.Fact,
			&m.Confidence, &m.ReinforceCnt, &m.Source,
			&m.CreatedAt, &m.UpdatedAt, &m.LastUsedAt,
		); err != nil {
			return nil, fmt.Errorf("scan learned memory: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// DeleteLearnedMemory deletes a learned memory by numeric ID.
func (s *Store) DeleteLearnedMemory(ctx context.Context, id int64) (bool, error) {
	if id <= 0 {
		return false, fmt.Errorf("positive memory id is required")
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM learned_memories WHERE id = ?`, id)
	if err != nil {
		return false, fmt.Errorf("delete learned memory %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// AddDailyObservation records a sanitized single-line observation for obsDate (YYYY-MM-DD).
func (s *Store) AddDailyObservation(ctx context.Context, obsDate, category, summary string) (DailyObservation, error) {
	obsDate = strings.TrimSpace(obsDate)
	if len(obsDate) != 10 {
		return DailyObservation{}, fmt.Errorf("obs_date must be YYYY-MM-DD")
	}
	cat := NormalizeMemoryCategory(category)
	cleanSummary := sanitizeSingleLine(summary, 300)
	if cleanSummary == "" {
		return DailyObservation{}, fmt.Errorf("summary is required")
	}

	var out DailyObservation
	err := s.db.QueryRowContext(ctx, `
		INSERT INTO daily_observations(obs_date, category, summary)
		VALUES (?, ?, ?)
		RETURNING id, obs_date, category, summary, created_at`,
		obsDate, cat, cleanSummary,
	).Scan(&out.ID, &out.ObsDate, &out.Category, &out.Summary, &out.CreatedAt)
	if err != nil {
		return DailyObservation{}, fmt.Errorf("add daily observation: %w", err)
	}
	return out, nil
}

// ListDailyObservations returns observations on or after sinceDate (YYYY-MM-DD), newest first.
func (s *Store) ListDailyObservations(ctx context.Context, sinceDate string, limit int) ([]DailyObservation, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	sinceDate = strings.TrimSpace(sinceDate)
	var (
		query string
		args  []any
	)
	if sinceDate != "" {
		query = `
			SELECT id, obs_date, category, summary, created_at
			FROM daily_observations
			WHERE obs_date >= ?
			ORDER BY obs_date DESC, id DESC
			LIMIT ?`
		args = []any{sinceDate, limit}
	} else {
		query = `
			SELECT id, obs_date, category, summary, created_at
			FROM daily_observations
			ORDER BY obs_date DESC, id DESC
			LIMIT ?`
		args = []any{limit}
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list daily observations: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []DailyObservation
	for rows.Next() {
		var o DailyObservation
		if err := rows.Scan(&o.ID, &o.ObsDate, &o.Category, &o.Summary, &o.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan daily observation: %w", err)
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// PruneOldObservations deletes observations strictly older than cutoffDate (YYYY-MM-DD).
func (s *Store) PruneOldObservations(ctx context.Context, cutoffDate string) (int64, error) {
	cutoffDate = strings.TrimSpace(cutoffDate)
	if len(cutoffDate) != 10 {
		return 0, fmt.Errorf("cutoff_date must be YYYY-MM-DD")
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM daily_observations WHERE obs_date < ?`, cutoffDate)
	if err != nil {
		return 0, fmt.Errorf("prune old observations: %w", err)
	}
	return res.RowsAffected()
}

// OutputStylePrefs captures user formatting preferences learned in SQLite.
type OutputStylePrefs struct {
	NoTables bool // true when user prefers line-by-line lists over ASCII/Markdown tables
}

// GetOutputStylePrefs inspects learned "preference" memories ordered newest-first
// so the most recent explicit rule wins over older conflicting defaults.
// Defaults to NoTables=true (mobile-friendly line-by-line list format).
func (s *Store) GetOutputStylePrefs(ctx context.Context) OutputStylePrefs {
	prefs := OutputStylePrefs{NoTables: true}
	if s == nil || s.db == nil {
		return prefs
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT mem_key, fact
		FROM learned_memories
		WHERE category = 'preference'
		ORDER BY updated_at DESC, id DESC
		LIMIT 50`)
	if err != nil {
		return prefs
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var key, fact string
		if scanErr := rows.Scan(&key, &fact); scanErr != nil {
			continue
		}
		combined := strings.ToLower(key + " " + fact)
		if isNoTablePreference(combined) {
			prefs.NoTables = true
			return prefs
		}
		if isTablePreference(combined) {
			prefs.NoTables = false
			return prefs
		}
	}
	return prefs
}

func isNoTablePreference(s string) bool {
	for _, kw := range []string{
		"no_table", "no_tables", "mobile_friendly_list",
		"không vẽ bảng", "không kẻ bảng", "không dùng bảng",
		"chỉ liệt kê từng dòng", "liệt kê từng dòng",
		"no tables", "list only",
	} {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

func isTablePreference(s string) bool {
	if strings.Contains(s, "không") || strings.Contains(s, "no ") || strings.Contains(s, "never ") {
		return false
	}
	for _, kw := range []string{"use_table", "vẽ bảng", "kẻ bảng", "dạng bảng", "ascii table"} {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}
