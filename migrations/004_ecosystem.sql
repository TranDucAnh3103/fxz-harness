CREATE TABLE IF NOT EXISTS yt_watched_playlists (
    playlist_id       TEXT PRIMARY KEY,
    title             TEXT NOT NULL DEFAULT '',
    notify_channel_id TEXT NOT NULL DEFAULT '',
    enabled           INTEGER NOT NULL DEFAULT 1,
    added_at          TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE TABLE IF NOT EXISTS yt_imported_videos (
    video_id          TEXT PRIMARY KEY,
    playlist_id       TEXT NOT NULL,
    title             TEXT NOT NULL DEFAULT '',
    channel_title     TEXT NOT NULL DEFAULT '',
    wavelink_audio_id INTEGER NOT NULL DEFAULT 0,
    status            TEXT NOT NULL,
    error_msg         TEXT NOT NULL DEFAULT '',
    imported_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE INDEX IF NOT EXISTS idx_yt_imported_playlist
    ON yt_imported_videos(playlist_id, imported_at DESC);

CREATE TABLE IF NOT EXISTS boot_events (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    boot_id          TEXT NOT NULL UNIQUE,
    booted_at        TEXT NOT NULL,
    uptime_sec       INTEGER NOT NULL DEFAULT 0,
    services_summary TEXT NOT NULL,
    tunnels_json     TEXT NOT NULL,
    errors_summary   TEXT NOT NULL DEFAULT '',
    notified         INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS quota_alert_state (
    alert_key     TEXT PRIMARY KEY,
    tier          TEXT NOT NULL,
    remaining_pct REAL NOT NULL,
    reset_at      TEXT NOT NULL,
    notified_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE TABLE IF NOT EXISTS release_announcements (
    version      TEXT PRIMARY KEY,
    announced_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
