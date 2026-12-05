CREATE TABLE IF NOT EXISTS learned_memories (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    category      TEXT NOT NULL,
    mem_key       TEXT NOT NULL UNIQUE,
    fact          TEXT NOT NULL,
    confidence    INTEGER NOT NULL DEFAULT 3,
    reinforce_cnt INTEGER NOT NULL DEFAULT 1,
    source        TEXT NOT NULL DEFAULT 'discord',
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    last_used_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE INDEX IF NOT EXISTS idx_learned_memories_rank
    ON learned_memories(confidence DESC, updated_at DESC);

CREATE TABLE IF NOT EXISTS daily_observations (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    obs_date    TEXT NOT NULL,
    category    TEXT NOT NULL,
    summary     TEXT NOT NULL,
    created_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE INDEX IF NOT EXISTS idx_daily_observations_date
    ON daily_observations(obs_date DESC, id DESC);
