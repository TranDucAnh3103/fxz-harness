package mcpstate

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestQuerySQLiteReadOnly_SelectAndGuardrails(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	_, err = db.Exec(`
		CREATE TABLE metric_samples (id INTEGER PRIMARY KEY, cpu REAL, note TEXT);
		INSERT INTO metric_samples (cpu, note) VALUES (12.5, 'ok'), (45.2, 'delete_string_in_literal_is_fine'), (88.1, 'spike');
		CREATE TABLE users (id INTEGER PRIMARY KEY, password_hash TEXT);
		INSERT INTO users (password_hash) VALUES ('secret-hash');
		CREATE TABLE refresh_sessions (id INTEGER PRIMARY KEY, token TEXT);
		INSERT INTO refresh_sessions (token) VALUES ('secret-tok');
	`)
	if err != nil {
		t.Fatal(err)
	}

	dbMap := map[string]string{"nodepilot": dbPath}
	ctx := context.Background()

	// 1. Valid SELECT with limit
	res, err := QuerySQLiteReadOnly(ctx, dbMap, "nodepilot", "SELECT id, cpu, note FROM metric_samples ORDER BY id ASC;", 2)
	if err != nil {
		t.Fatalf("valid SELECT failed: %v", err)
	}
	if res["row_count"] != 2 || res["truncated"] != true {
		t.Fatalf("expected row_count=2 truncated=true, got %+v", res)
	}

	// 2. Valid WITH CTE query
	cteRes, err := QuerySQLiteReadOnly(ctx, dbMap, "nodepilot", "WITH hi AS (SELECT * FROM metric_samples WHERE cpu > 20) SELECT count(*) AS cnt FROM hi", 10)
	if err != nil {
		t.Fatalf("valid CTE failed: %v", err)
	}
	if cteRes["row_count"] != 1 {
		t.Fatalf("unexpected CTE result: %+v", cteRes)
	}

	// 3. String literal containing forbidden word should still pass
	litRes, err := QuerySQLiteReadOnly(ctx, dbMap, "nodepilot", "SELECT id FROM metric_samples WHERE note = 'delete_string_in_literal_is_fine'", 10)
	if err != nil || litRes["row_count"] != 1 {
		t.Fatalf("expected string literal query to succeed, got res=%+v err=%v", litRes, err)
	}

	// 4. Reject mutations, PRAGMA, ATTACH, comments, multi-statement, sensitive tables, unknown alias
	rejected := []struct {
		alias string
		sql   string
		why   string
	}{
		{"nodepilot", "DELETE FROM metric_samples", "mutating DELETE"},
		{"nodepilot", "UPDATE metric_samples SET cpu = 0", "mutating UPDATE"},
		{"nodepilot", "INSERT INTO metric_samples (cpu) VALUES (1)", "mutating INSERT"},
		{"nodepilot", "DROP TABLE metric_samples", "DDL DROP"},
		{"nodepilot", "PRAGMA table_info(metric_samples)", "PRAGMA"},
		{"nodepilot", "ATTACH DATABASE '/tmp/x.db' AS x", "ATTACH"},
		{"nodepilot", "SELECT 1; DROP TABLE metric_samples", "multi-statement"},
		{"nodepilot", "SELECT * FROM metric_samples -- comment", "comment"},
		{"nodepilot", "SELECT * FROM users", "sensitive table users"},
		{"nodepilot", "SELECT * FROM refresh_sessions", "sensitive table refresh_sessions"},
		{"unknown", "SELECT 1", "unknown alias"},
	}
	for _, tc := range rejected {
		if _, err := QuerySQLiteReadOnly(ctx, dbMap, tc.alias, tc.sql, 10); err == nil {
			t.Fatalf("expected rejection for %s (%q)", tc.why, tc.sql)
		}
	}

	// Verify descriptive error message on unknown alias
	_, err = QuerySQLiteReadOnly(ctx, dbMap, "missing", "SELECT 1", 10)
	if err == nil || !strings.Contains(err.Error(), "nodepilot") {
		t.Fatalf("expected allowed alias hint in error, got: %v", err)
	}
}
