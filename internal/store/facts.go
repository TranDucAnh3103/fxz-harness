package store

import (
	"context"
	"fmt"
	"strings"
)

// StaticFact represents an invariant host/ecosystem fact (fixed port, path, service, URL)
// stored persistently in SQLite and synced to memory/FACTS.md.
type StaticFact struct {
	Key       string `json:"fact_key"`
	Category  string `json:"category"`
	Value     string `json:"value"`
	Note      string `json:"note"`
	UpdatedAt string `json:"updated_at"`
}

var blockedFactSecretSubstrings = []string{
	"aq.ab8",
	"gsk_",
	"gho_",
	"ghp_",
	"github_pat_",
	"gocspx-",
	"glpat-",
	"sk-",
	"whsec_",
	"atatt3",
	"private key",
	"begin rsa",
	"bearer ",
	"aiza",
}

func containsLikelySecret(parts ...string) bool {
	for _, p := range parts {
		lower := strings.ToLower(p)
		for _, pat := range blockedFactSecretSubstrings {
			if strings.Contains(lower, pat) {
				return true
			}
		}
	}
	return false
}

func normalizeFactKey(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, " ", "_")
	return strings.ReplaceAll(s, "-", "_")
}

// UpsertStaticFact inserts or updates an invariant fact while rejecting obvious secrets.
func (s *Store) UpsertStaticFact(ctx context.Context, category, key, value, note string) (StaticFact, error) {
	normKey := normalizeFactKey(key)
	if normKey == "" {
		return StaticFact{}, fmt.Errorf("fact key is required")
	}
	val := strings.TrimSpace(value)
	if val == "" {
		return StaticFact{}, fmt.Errorf("fact value is required")
	}
	cat := strings.ToLower(strings.TrimSpace(category))
	if cat == "" {
		cat = "infra"
	}
	cleanNote := strings.TrimSpace(note)

	if containsLikelySecret(normKey, val, cleanNote) {
		return StaticFact{}, fmt.Errorf("refusing to store secret/token material in static_facts")
	}

	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO static_facts (fact_key, category, value, note, updated_at)
		VALUES (?, ?, ?, ?, strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
		ON CONFLICT(fact_key) DO UPDATE SET
			category   = excluded.category,
			value      = excluded.value,
			note       = excluded.note,
			updated_at = excluded.updated_at`,
		normKey, cat, val, cleanNote,
	); err != nil {
		return StaticFact{}, fmt.Errorf("upsert static fact %q: %w", normKey, err)
	}

	var out StaticFact
	err := s.db.QueryRowContext(ctx, `
		SELECT fact_key, category, value, note, updated_at
		FROM static_facts WHERE fact_key = ?`, normKey,
	).Scan(&out.Key, &out.Category, &out.Value, &out.Note, &out.UpdatedAt)
	if err != nil {
		return StaticFact{}, fmt.Errorf("load static fact %q: %w", normKey, err)
	}
	return out, nil
}

// ListStaticFacts lists static facts filtered optionally by category and substring query.
func (s *Store) ListStaticFacts(ctx context.Context, category, query string) ([]StaticFact, error) {
	cat := strings.ToLower(strings.TrimSpace(category))
	q := strings.ToLower(strings.TrimSpace(query))

	var sb strings.Builder
	sb.WriteString(`SELECT fact_key, category, value, note, updated_at FROM static_facts WHERE 1=1`)
	args := make([]any, 0, 4)
	if cat != "" {
		sb.WriteString(` AND LOWER(category) = ?`)
		args = append(args, cat)
	}
	if q != "" {
		like := "%" + q + "%"
		sb.WriteString(` AND (LOWER(fact_key) LIKE ? OR LOWER(value) LIKE ? OR LOWER(note) LIKE ?)`)
		args = append(args, like, like, like)
	}
	sb.WriteString(` ORDER BY category ASC, fact_key ASC`)

	rows, err := s.db.QueryContext(ctx, sb.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("list static facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]StaticFact, 0)
	for rows.Next() {
		var f StaticFact
		if err := rows.Scan(&f.Key, &f.Category, &f.Value, &f.Note, &f.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan static fact: %w", err)
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate static facts: %w", err)
	}
	return out, nil
}

// DeleteStaticFact removes a static fact by key and reports whether a row was removed.
func (s *Store) DeleteStaticFact(ctx context.Context, key string) (bool, error) {
	normKey := normalizeFactKey(key)
	if normKey == "" {
		return false, fmt.Errorf("fact key is required")
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM static_facts WHERE fact_key = ?`, normKey)
	if err != nil {
		return false, fmt.Errorf("delete static fact %q: %w", normKey, err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}
