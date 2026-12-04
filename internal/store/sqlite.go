package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/tranducanh3103/harness-agent/migrations"
	_ "modernc.org/sqlite"
)

// Store wraps a low-memory WAL SQLite database for webhook deduplication and state.
type Store struct {
	db *sql.DB
}

// Open opens (or creates) the SQLite database at dbPath, applies low-RAM PRAGMAs, and runs migrations.
func Open(ctx context.Context, dbPath string) (*Store, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", dbPath, err)
	}
	// Single writer connection eliminates internal SQLITE_BUSY contention under WAL.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	pragmas := []string{
		"PRAGMA journal_mode = WAL;",
		"PRAGMA synchronous = NORMAL;",
		"PRAGMA busy_timeout = 5000;",
		"PRAGMA foreign_keys = ON;",
		"PRAGMA cache_size = -4000;",
		"PRAGMA mmap_size = 0;",
		"PRAGMA temp_store = FILE;",
		"PRAGMA wal_autocheckpoint = 1000;",
	}
	for _, p := range pragmas {
		if _, err := db.ExecContext(ctx, p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("apply %s: %w", strings.TrimSpace(p), err)
		}
	}

	s := &Store{db: db}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the SQLite connection cleanly.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Ping verifies database connectivity.
func (s *Store) Ping(ctx context.Context) error {
	return s.db.PingContext(ctx)
}

func (s *Store) migrate(ctx context.Context) error {
	raw, err := migrations.FS.ReadFile("001_init.sql")
	if err != nil {
		return fmt.Errorf("read migration 001_init.sql: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, string(raw)); err != nil {
		return fmt.Errorf("exec migration 001_init.sql: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO schema_migrations(version) VALUES (1)`); err != nil {
		return fmt.Errorf("record schema migration 1: %w", err)
	}
	return nil
}

// TryClaimWebhook records a webhook delivery if neither delivery_id nor recent dedup_key was already handled.
func (s *Store) TryClaimWebhook(ctx context.Context, provider, deliveryID, dedupKey, eventType, repo string, prNumber int) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin webhook claim tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var recentExists int
	err = tx.QueryRowContext(ctx, `
		SELECT 1 FROM webhook_events
		WHERE dedup_key = ?
		  AND status IN ('queued', 'processing', 'completed')
		  AND received_at >= datetime('now', '-10 minutes')
		LIMIT 1`, dedupKey).Scan(&recentExists)
	if err == nil {
		return false, nil
	}
	if err != sql.ErrNoRows {
		return false, fmt.Errorf("check dedup_key: %w", err)
	}

	res, err := tx.ExecContext(ctx, `
		INSERT INTO webhook_events (provider, delivery_id, dedup_key, event_type, repo, pr_number, status)
		VALUES (?, ?, ?, ?, ?, ?, 'queued')
		ON CONFLICT(provider, delivery_id) DO NOTHING`,
		provider, deliveryID, dedupKey, eventType, repo, prNumber)
	if err != nil {
		return false, fmt.Errorf("insert webhook_event: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("rows affected: %w", err)
	}
	if affected == 0 {
		return false, nil
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit webhook claim tx: %w", err)
	}
	return true, nil
}

// UpdateWebhookStatus updates processing state for a claimed webhook delivery.
func (s *Store) UpdateWebhookStatus(ctx context.Context, provider, deliveryID, status, errMsg string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE webhook_events
		SET status = ?,
		    error_message = ?,
		    processed_at = CASE WHEN ? IN ('completed', 'failed', 'skipped')
		                        THEN strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
		                        ELSE processed_at END
		WHERE provider = ? AND delivery_id = ?`,
		status, errMsg, status, provider, deliveryID)
	if err != nil {
		return fmt.Errorf("update webhook status: %w", err)
	}
	return nil
}
