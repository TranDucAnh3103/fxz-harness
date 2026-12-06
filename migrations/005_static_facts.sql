CREATE TABLE IF NOT EXISTS static_facts (
    fact_key   TEXT PRIMARY KEY,
    category   TEXT NOT NULL DEFAULT 'infra',
    value      TEXT NOT NULL,
    note       TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE INDEX IF NOT EXISTS idx_static_facts_category ON static_facts(category, fact_key);
