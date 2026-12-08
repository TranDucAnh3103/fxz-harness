package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	// DefaultPRDailyLimit caps automatic AI reviews per PR per ICT calendar day.
	DefaultPRDailyLimit = 5
)

var validGitHubRepoRe = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)

// WatchedPR represents a single watched GitHub Pull Request.
type WatchedPR struct {
	Repo     string `json:"repo"`
	PRNumber int    `json:"pr_number"`
	AddedAt  string `json:"added_at"`
}

// WatchedRepo represents a watched GitHub repository.
type WatchedRepo struct {
	Repo    string `json:"repo"`
	AddedAt string `json:"added_at"`
}

// UserNote represents a persistent note/config entry saved via Discord.
type UserNote struct {
	ID        int64  `json:"id"`
	Category  string `json:"category"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	CreatedAt string `json:"created_at"`
}

// NormalizeGitHubRepo normalizes a GitHub repo URL or "owner/repo" slug and validates it.
func NormalizeGitHubRepo(input string) (string, error) {
	s := strings.TrimSpace(input)
	if s == "" {
		return "", fmt.Errorf("repo is required")
	}
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		u, err := url.Parse(s)
		if err != nil {
			return "", fmt.Errorf("invalid repo url: %w", err)
		}
		if !strings.EqualFold(u.Host, "github.com") {
			return "", fmt.Errorf("only github.com repositories are supported: %q", u.Host)
		}
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) < 2 {
			return "", fmt.Errorf("invalid github repo url: %q", input)
		}
		s = parts[0] + "/" + parts[1]
	}
	s = strings.TrimSuffix(s, ".git")
	s = strings.Trim(s, "/")
	if strings.Contains(s, "..") || !validGitHubRepoRe.MatchString(s) {
		return "", fmt.Errorf("invalid github repo (expected owner/repo): %q", input)
	}
	return s, nil
}

// WatchRepo adds a GitHub repository to watched_repos.
func (s *Store) WatchRepo(ctx context.Context, rawRepo string) (string, error) {
	repo, err := NormalizeGitHubRepo(rawRepo)
	if err != nil {
		return "", err
	}
	var existing string
	if err := s.db.QueryRowContext(ctx, `SELECT repo FROM watched_repos WHERE LOWER(repo) = LOWER(?) LIMIT 1`, repo).Scan(&existing); err == nil && existing != "" {
		return existing, nil
	}
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO watched_repos(repo) VALUES (?)`, repo); err != nil {
		return "", fmt.Errorf("watch repo: %w", err)
	}
	return repo, nil
}

// UnwatchRepo removes a GitHub repository from watched_repos.
func (s *Store) UnwatchRepo(ctx context.Context, rawRepo string) (string, bool, error) {
	repo, err := NormalizeGitHubRepo(rawRepo)
	if err != nil {
		return "", false, err
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM watched_repos WHERE LOWER(repo) = LOWER(?)`, repo)
	if err != nil {
		return "", false, fmt.Errorf("unwatch repo: %w", err)
	}
	n, _ := res.RowsAffected()
	return repo, n > 0, nil
}

// ListWatchedRepos returns all watched GitHub repositories ordered by added_at DESC.
func (s *Store) ListWatchedRepos(ctx context.Context) ([]WatchedRepo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT repo, added_at FROM watched_repos ORDER BY added_at DESC, repo ASC`)
	if err != nil {
		return nil, fmt.Errorf("list watched repos: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []WatchedRepo
	for rows.Next() {
		var r WatchedRepo
		if err := rows.Scan(&r.Repo, &r.AddedAt); err != nil {
			return nil, fmt.Errorf("scan watched repo: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// WatchPR adds an explicit PR to watched_prs.
func (s *Store) WatchPR(ctx context.Context, rawRepo string, prNumber int) (string, error) {
	if prNumber <= 0 {
		return "", fmt.Errorf("pr_number must be positive")
	}
	repo, err := NormalizeGitHubRepo(rawRepo)
	if err != nil {
		return "", err
	}
	var existing string
	if err := s.db.QueryRowContext(ctx, `SELECT repo FROM watched_prs WHERE LOWER(repo) = LOWER(?) AND pr_number = ? LIMIT 1`, repo, prNumber).Scan(&existing); err == nil && existing != "" {
		return existing, nil
	}
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO watched_prs(repo, pr_number) VALUES (?, ?)`, repo, prNumber); err != nil {
		return "", fmt.Errorf("watch pr: %w", err)
	}
	return repo, nil
}

// UnwatchPR removes a specific PR from watched_prs.
func (s *Store) UnwatchPR(ctx context.Context, rawRepo string, prNumber int) (string, bool, error) {
	if prNumber <= 0 {
		return "", false, fmt.Errorf("pr_number must be positive")
	}
	repo, err := NormalizeGitHubRepo(rawRepo)
	if err != nil {
		return "", false, err
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM watched_prs WHERE LOWER(repo) = LOWER(?) AND pr_number = ?`, repo, prNumber)
	if err != nil {
		return "", false, fmt.Errorf("unwatch pr: %w", err)
	}
	n, _ := res.RowsAffected()
	return repo, n > 0, nil
}

// ListWatchedPRs returns all explicitly watched PRs.
func (s *Store) ListWatchedPRs(ctx context.Context) ([]WatchedPR, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT repo, pr_number, added_at FROM watched_prs ORDER BY added_at DESC, pr_number ASC`)
	if err != nil {
		return nil, fmt.Errorf("list watched prs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []WatchedPR
	for rows.Next() {
		var p WatchedPR
		if err := rows.Scan(&p.Repo, &p.PRNumber, &p.AddedAt); err != nil {
			return nil, fmt.Errorf("scan watched pr: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetPRSeenSHA returns the last reviewed/seen head SHA for a PR, or "" if unseen.
func (s *Store) GetPRSeenSHA(ctx context.Context, repo string, prNumber int) (string, error) {
	var sha string
	err := s.db.QueryRowContext(ctx, `SELECT last_head_sha FROM pr_seen_state WHERE repo = ? AND pr_number = ?`, repo, prNumber).Scan(&sha)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get pr seen sha: %w", err)
	}
	return sha, nil
}

// SetPRSeenSHA stores the latest head SHA for a PR.
func (s *Store) SetPRSeenSHA(ctx context.Context, repo string, prNumber int, sha string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO pr_seen_state(repo, pr_number, last_head_sha, updated_at)
		VALUES (?, ?, ?, strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
		ON CONFLICT(repo, pr_number) DO UPDATE SET
			last_head_sha = excluded.last_head_sha,
			updated_at = excluded.updated_at`,
		repo, prNumber, sha)
	if err != nil {
		return fmt.Errorf("set pr seen sha: %w", err)
	}
	return nil
}

// GetPRDailyLimit returns the configured per-PR daily review cap (defaults to 5).
func (s *Store) GetPRDailyLimit(ctx context.Context) (int, error) {
	val, err := s.GetKV(ctx, "pr_daily_limit")
	if err != nil || val == "" {
		return DefaultPRDailyLimit, err
	}
	n, convErr := strconv.Atoi(val)
	if convErr != nil || n <= 0 {
		return DefaultPRDailyLimit, nil
	}
	return n, nil
}

// SetPRDailyLimit sets the per-PR daily review cap (1..20).
func (s *Store) SetPRDailyLimit(ctx context.Context, limit int) error {
	if limit < 1 || limit > 20 {
		return fmt.Errorf("limit must be between 1 and 20")
	}
	return s.SetKV(ctx, "pr_daily_limit", strconv.Itoa(limit))
}

// GetPRDailyReviewCount returns today's automatic review count for a PR.
func (s *Store) GetPRDailyReviewCount(ctx context.Context, repo string, prNumber int, dateICT string) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `
		SELECT review_count FROM pr_daily_reviews
		WHERE repo = ? AND pr_number = ? AND review_date = ?`,
		repo, prNumber, dateICT).Scan(&count)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("get pr daily review count: %w", err)
	}
	return count, nil
}

// CheckAndIncrementPRDailyReview checks the daily per-PR review limit (default 5/day).
// When under limit, increments review_count and returns (true, newCount, false, nil).
// When at/above limit, returns allowed=false; notifyCap=true ONLY the first time the cap is reached that day.
func (s *Store) CheckAndIncrementPRDailyReview(ctx context.Context, repo string, prNumber int, dateICT string, limit int) (allowed bool, count int, notifyCap bool, err error) {
	if limit <= 0 {
		limit = DefaultPRDailyLimit
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, 0, false, fmt.Errorf("begin daily limit tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO pr_daily_reviews(repo, pr_number, review_date, review_count, limit_notified)
		VALUES (?, ?, ?, 0, 0)`, repo, prNumber, dateICT); err != nil {
		return false, 0, false, fmt.Errorf("init pr daily review row: %w", err)
	}

	var curCount, notified int
	if err := tx.QueryRowContext(ctx, `
		SELECT review_count, limit_notified FROM pr_daily_reviews
		WHERE repo = ? AND pr_number = ? AND review_date = ?`,
		repo, prNumber, dateICT).Scan(&curCount, &notified); err != nil {
		return false, 0, false, fmt.Errorf("read pr daily review row: %w", err)
	}

	if curCount < limit {
		newCount := curCount + 1
		if _, err := tx.ExecContext(ctx, `
			UPDATE pr_daily_reviews SET review_count = ?
			WHERE repo = ? AND pr_number = ? AND review_date = ?`,
			newCount, repo, prNumber, dateICT); err != nil {
			return false, 0, false, fmt.Errorf("increment pr daily review: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return false, 0, false, fmt.Errorf("commit pr daily review: %w", err)
		}
		return true, newCount, false, nil
	}

	firstCap := notified == 0
	if firstCap {
		if _, err := tx.ExecContext(ctx, `
			UPDATE pr_daily_reviews SET limit_notified = 1
			WHERE repo = ? AND pr_number = ? AND review_date = ?`,
			repo, prNumber, dateICT); err != nil {
			return false, 0, false, fmt.Errorf("mark pr limit notified: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return false, 0, false, fmt.Errorf("commit pr daily cap: %w", err)
	}
	return false, curCount, firstCap, nil
}

// SetKV upserts a key-value preference in kv_state.
func (s *Store) SetKV(ctx context.Context, key, value string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return fmt.Errorf("key is required")
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO kv_state(key, value, updated_at)
		VALUES (?, ?, strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
		ON CONFLICT(key) DO UPDATE SET
			value = excluded.value,
			updated_at = excluded.updated_at`,
		key, strings.TrimSpace(value))
	if err != nil {
		return fmt.Errorf("set kv %s: %w", key, err)
	}
	return nil
}

// GetKV reads a single key from kv_state.
func (s *Store) GetKV(ctx context.Context, key string) (string, error) {
	var val string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM kv_state WHERE key = ?`, key).Scan(&val)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get kv %s: %w", key, err)
	}
	return val, nil
}

// GetAllKV returns all key-value preferences in kv_state.
func (s *Store) GetAllKV(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, value FROM kv_state ORDER BY key ASC`)
	if err != nil {
		return nil, fmt.Errorf("list kv_state: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]string)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, fmt.Errorf("scan kv_state: %w", err)
		}
		out[k] = v
	}
	return out, rows.Err()
}

// SaveNote inserts a user note or rule saved from Discord into user_notes.
func (s *Store) SaveNote(ctx context.Context, category, title, content string) (int64, error) {
	cat := strings.TrimSpace(category)
	if cat == "" {
		cat = "general"
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO user_notes(category, title, content)
		VALUES (?, ?, ?)`, cat, strings.TrimSpace(title), strings.TrimSpace(content))
	if err != nil {
		return 0, fmt.Errorf("save note: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("save note last id: %w", err)
	}
	return id, nil
}

// SearchNotes returns up to 15 notes matching optional query or category.
func (s *Store) SearchNotes(ctx context.Context, query string) ([]UserNote, error) {
	q := strings.TrimSpace(query)
	var (
		rows *sql.Rows
		err  error
	)
	if q == "" {
		rows, err = s.db.QueryContext(ctx, `
			SELECT id, category, title, content, created_at
			FROM user_notes
			ORDER BY id DESC LIMIT 15`)
	} else {
		like := "%" + q + "%"
		rows, err = s.db.QueryContext(ctx, `
			SELECT id, category, title, content, created_at
			FROM user_notes
			WHERE category LIKE ? OR title LIKE ? OR content LIKE ?
			ORDER BY id DESC LIMIT 15`, like, like, like)
	}
	if err != nil {
		return nil, fmt.Errorf("search notes: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []UserNote
	for rows.Next() {
		var n UserNote
		if err := rows.Scan(&n.ID, &n.Category, &n.Title, &n.Content, &n.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan note: %w", err)
		}
		out = append(out, n)
	}
	return out, rows.Err()
}
