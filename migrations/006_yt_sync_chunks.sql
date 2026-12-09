CREATE TABLE IF NOT EXISTS yt_playlist_chunks (
    playlist_id  TEXT NOT NULL,
    chunk_index  INTEGER NOT NULL,
    capacity     INTEGER NOT NULL DEFAULT 10,
    video_count  INTEGER NOT NULL DEFAULT 0,
    synced_count INTEGER NOT NULL DEFAULT 0,
    skip         INTEGER NOT NULL DEFAULT 0,
    created_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    PRIMARY KEY (playlist_id, chunk_index)
);

CREATE TABLE IF NOT EXISTS yt_playlist_chunk_items (
    playlist_id       TEXT NOT NULL,
    chunk_index       INTEGER NOT NULL,
    slot_index        INTEGER NOT NULL,
    video_id          TEXT NOT NULL,
    title             TEXT NOT NULL DEFAULT '',
    channel_title     TEXT NOT NULL DEFAULT '',
    url               TEXT NOT NULL DEFAULT '',
    status            TEXT NOT NULL DEFAULT 'pending',
    wavelink_audio_id INTEGER NOT NULL DEFAULT 0,
    added_at          TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at        TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    PRIMARY KEY (playlist_id, video_id),
    UNIQUE (playlist_id, chunk_index, slot_index),
    FOREIGN KEY (playlist_id, chunk_index) REFERENCES yt_playlist_chunks(playlist_id, chunk_index) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_yt_chunks_active
    ON yt_playlist_chunks(playlist_id, skip, chunk_index);

CREATE INDEX IF NOT EXISTS idx_yt_chunk_items_chunk
    ON yt_playlist_chunk_items(playlist_id, chunk_index, slot_index);
