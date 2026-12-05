CREATE TABLE IF NOT EXISTS watched_repos (
    repo        TEXT PRIMARY KEY,
    added_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE TABLE IF NOT EXISTS watched_prs (
    repo        TEXT NOT NULL,
    pr_number   INTEGER NOT NULL,
    added_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    PRIMARY KEY (repo, pr_number)
);

CREATE TABLE IF NOT EXISTS pr_seen_state (
    repo          TEXT NOT NULL,
    pr_number     INTEGER NOT NULL,
    last_head_sha TEXT NOT NULL,
    updated_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    PRIMARY KEY (repo, pr_number)
);

CREATE TABLE IF NOT EXISTS pr_daily_reviews (
    repo           TEXT NOT NULL,
    pr_number      INTEGER NOT NULL,
    review_date    TEXT NOT NULL,
    review_count   INTEGER NOT NULL DEFAULT 0,
    limit_notified INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (repo, pr_number, review_date)
);

CREATE TABLE IF NOT EXISTS user_notes (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    category    TEXT NOT NULL,
    title       TEXT NOT NULL,
    content     TEXT NOT NULL,
    created_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE INDEX IF NOT EXISTS idx_user_notes_cat
    ON user_notes(category, created_at DESC);
