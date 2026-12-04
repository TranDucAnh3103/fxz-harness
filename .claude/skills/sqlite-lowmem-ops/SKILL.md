---
name: sqlite-lowmem-ops
description: >-
  Manages SQLite schema migrations, PRAGMA low-memory tuning, webhook
  deduplication, notification outbox retries, and online backups using
  Pure Go modernc.org/sqlite. Use when modifying migrations/*.sql,
  internal/store/*, or troubleshooting SQLITE_BUSY and database growth.
---

# SQLite Low-Memory & Deduplication Operations

Reference schema: [06-database-sqlite-schema.md](../../../docs/06-database-sqlite-schema.md).

## Mandatory Connection & PRAGMA Settings

Use Pure Go `modernc.org/sqlite` (zero CGO) with `SetMaxOpenConns(1)` and apply these `PRAGMA` statements immediately upon opening the connection:

```sql
PRAGMA journal_mode = WAL;
PRAGMA synchronous = NORMAL;
PRAGMA busy_timeout = 5000;
PRAGMA foreign_keys = ON;
PRAGMA cache_size = -4000;
PRAGMA mmap_size = 0;
PRAGMA temp_store = FILE;
PRAGMA wal_autocheckpoint = 1000;
```

Never enable `mmap_size > 0` because memory-mapped pages inflate RSS on the 3.51 GiB homeserver.

## Steps

1. **Schema changes:** Add numbered SQL files under `migrations/` (e.g., `002_add_index.sql`), embedded via `//go:embed` and recorded in `schema_migrations`.
2. **Webhook Idempotency:** Always insert with `ON CONFLICT(provider, delivery_id) DO NOTHING` and check `dedup_key` within the 10-minute window before enqueueing LLM work.
3. **Testing:** Write store tests in `internal/store/*_test.go` using `t.TempDir()` so tests stay parallel-safe and leave zero stray `.db` files.

## Validation

* Run `go test -race -count=1 ./internal/store/...`.
* On `homeserver310306`, verify integrity and perform online backups only via:
  ```bash
  sqlite3 /var/lib/harness-agent/agent.db "PRAGMA integrity_check;"
  sqlite3 /var/lib/harness-agent/agent.db ".backup '/var/lib/harness-agent/backups/agent-manual.db'"
  ```
  Never copy a live WAL-mode `.db` file with plain `cp` while the service is running.
