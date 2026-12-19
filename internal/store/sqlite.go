package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/migrations"
	_ "modernc.org/sqlite"
)

// OutboxItem represents a queued Discord notification awaiting delivery or retry.
type OutboxItem struct {
	ID          int64
	ChannelID   string
	PayloadText string
	SourceRef   string
	Attempts    int
	MaxAttempts int
}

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

// CheckpointWAL truncates the SQLite WAL file back into the main database to prevent unbounded WAL growth.
func (s *Store) CheckpointWAL(ctx context.Context) error {
	if s == nil || s.db == nil {
		return nil
	}
	_, err := s.db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE);")
	return err
}

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		applied_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
	);`); err != nil {
		return fmt.Errorf("ensure schema_migrations: %w", err)
	}

	steps := []struct {
		version int
		file    string
	}{
		{version: 1, file: "001_init.sql"},
		{version: 2, file: "002_harness_state.sql"},
		{version: 3, file: "003_adaptive_memory.sql"},
		{version: 4, file: "004_ecosystem.sql"},
		{version: 5, file: "005_static_facts.sql"},
		{version: 6, file: "006_yt_sync_chunks.sql"},
		{version: 7, file: "007_yt_watch_accounts.sql"},
	}
	for _, st := range steps {
		if err := s.applyMigration(ctx, st.version, st.file); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) applyMigration(ctx context.Context, version int, file string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migration %s: %w", file, err)
	}
	defer func() { _ = tx.Rollback() }()
	// Claim and apply in the same transaction so a failed ALTER can be retried.
	result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO schema_migrations(version) VALUES (?)`, version)
	if err != nil {
		return fmt.Errorf("claim schema migration %d: %w", version, err)
	}
	applied, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check schema migration claim %d: %w", version, err)
	}
	if applied == 0 {
		return nil
	}
	raw, err := migrations.FS.ReadFile(file)
	if err != nil {
		return fmt.Errorf("read migration %s: %w", file, err)
	}
	if _, err := tx.ExecContext(ctx, string(raw)); err != nil {
		return fmt.Errorf("exec migration %s: %w", file, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migration %s: %w", file, err)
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
		  AND received_at >= strftime('%Y-%m-%dT%H:%M:%SZ', 'now', '-10 minutes')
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

// RecoverStuckWebhooks marks interrupted queued/processing webhook records as failed on startup
// so subsequent deliveries for the same dedup_key are not blocked.
func (s *Store) RecoverStuckWebhooks(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE webhook_events
		SET status = 'failed',
		    error_message = 'interrupted by restart',
		    processed_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
		WHERE status IN ('queued', 'processing')`)
	if err != nil {
		return 0, fmt.Errorf("recover stuck webhooks: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("recover stuck webhooks rows affected: %w", err)
	}
	return affected, nil
}

// EnqueueOutbox inserts a failed Discord notification into notification_outbox for background retries.
func (s *Store) EnqueueOutbox(ctx context.Context, channelID, payloadText, sourceRef string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO notification_outbox (channel_id, payload_text, source_ref, attempts, max_attempts, status)
		VALUES (?, ?, ?, 0, 5, 'pending')`,
		channelID, payloadText, sourceRef)
	if err != nil {
		return 0, fmt.Errorf("enqueue outbox: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("enqueue outbox last insert id: %w", err)
	}
	return id, nil
}

// ClaimDueOutbox returns pending outbox items whose next_retry_at has elapsed.
func (s *Store) ClaimDueOutbox(ctx context.Context, limit int) ([]OutboxItem, error) {
	if limit <= 0 {
		limit = 10
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, channel_id, payload_text, source_ref, attempts, max_attempts
		FROM notification_outbox
		WHERE status = 'pending'
		  AND next_retry_at <= strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
		ORDER BY id ASC
		LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("claim due outbox: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var items []OutboxItem
	for rows.Next() {
		var it OutboxItem
		if err := rows.Scan(&it.ID, &it.ChannelID, &it.PayloadText, &it.SourceRef, &it.Attempts, &it.MaxAttempts); err != nil {
			return nil, fmt.Errorf("scan outbox item: %w", err)
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate outbox rows: %w", err)
	}
	return items, nil
}

// MarkOutboxSent marks an outbox item as delivered.
func (s *Store) MarkOutboxSent(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE notification_outbox
		SET status = 'sent',
		    sent_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now'),
		    last_error = ''
		WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("mark outbox sent: %w", err)
	}
	return nil
}

// MarkOutboxRetryOrDead increments attempts and schedules a retry or transitions to dead when exhausted.
func (s *Store) MarkOutboxRetryOrDead(ctx context.Context, id int64, errMsg string, backoff time.Duration) error {
	delaySec := int64(backoff.Seconds())
	if delaySec < 1 {
		delaySec = 1
	}
	modifier := fmt.Sprintf("+%d seconds", delaySec)
	_, err := s.db.ExecContext(ctx, `
		UPDATE notification_outbox
		SET attempts = attempts + 1,
		    last_error = ?,
		    status = CASE WHEN attempts + 1 >= max_attempts THEN 'dead' ELSE 'pending' END,
		    next_retry_at = CASE WHEN attempts + 1 >= max_attempts
		                         THEN next_retry_at
		                         ELSE strftime('%Y-%m-%dT%H:%M:%SZ', 'now', ?) END
		WHERE id = ?`, errMsg, modifier, id)
	if err != nil {
		return fmt.Errorf("mark outbox retry or dead: %w", err)
	}
	return nil
}
