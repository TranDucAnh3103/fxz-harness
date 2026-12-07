package mcpstate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/tranducanh3103/harness-agent/internal/mcpproto"
)

// DefaultReadOnlyDBs maps short logical DB aliases to allowlisted SQLite files on homeserver310306.
func DefaultReadOnlyDBs() map[string]string {
	return map[string]string{
		"harness":   "/opt/harness-agent/data/webhook-bridge.db",
		"nodepilot": "/home/stephen/nodepilot/data/hscc.db",
	}
}

// ParseReadOnlyDBMap parses optional FXZ_SQLITE_RO_DBS ("alias=/path,alias2=/path2") into an allowlist map.
func ParseReadOnlyDBMap(envVal string) map[string]string {
	out := DefaultReadOnlyDBs()
	trimmed := strings.TrimSpace(envVal)
	if trimmed == "" {
		return out
	}
	custom := make(map[string]string)
	for _, entry := range strings.Split(trimmed, ",") {
		parts := strings.SplitN(strings.TrimSpace(entry), "=", 2)
		if len(parts) != 2 {
			continue
		}
		alias := strings.ToLower(strings.TrimSpace(parts[0]))
		path := strings.TrimSpace(parts[1])
		if alias != "" && path != "" {
			custom[alias] = path
		}
	}
	if len(custom) > 0 {
		return custom
	}
	return out
}

var (
	forbiddenSQLKeywordRe = regexp.MustCompile(`(?i)\b(INSERT|UPDATE|DELETE|DROP|ALTER|CREATE|REPLACE|PRAGMA|ATTACH|DETACH|VACUUM|REINDEX|LOAD_EXTENSION|SAVEPOINT|RELEASE|BEGIN|COMMIT|ROLLBACK)\b`)
	sensitiveTableRe      = regexp.MustCompile(`(?i)\b(users|refresh_sessions|smtp_config|auth_email_allowlist|sessions|tokens|secrets|credentials|vault|passwords)\b`)
	sqlStringLiteralRe    = regexp.MustCompile(`'([^']|'')*'`)
)

// ValidateReadOnlySQL ensures sqlText is a single SELECT/WITH/EXPLAIN read-only query
// without mutating statements, PRAGMAs, multi-statement semicolons, or sensitive tables.
func ValidateReadOnlySQL(rawSQL string) (string, error) {
	s := strings.TrimSpace(rawSQL)
	s = strings.TrimSpace(strings.TrimSuffix(s, ";"))
	if s == "" {
		return "", errors.New("sql query is required")
	}
	if strings.Contains(s, ";") {
		return "", errors.New("multiple SQL statements (';') are not allowed")
	}
	if strings.Contains(s, "--") || strings.Contains(s, "/*") || strings.Contains(s, "*/") {
		return "", errors.New("SQL comments ('--', '/*') are not allowed")
	}

	// Inspect keywords outside string literals so literal filters don't false-positive.
	scrubbed := sqlStringLiteralRe.ReplaceAllString(s, "''")
	upperFields := strings.Fields(strings.ToUpper(scrubbed))
	if len(upperFields) == 0 {
		return "", errors.New("sql query is required")
	}
	switch upperFields[0] {
	case "SELECT", "WITH":
	case "EXPLAIN":
		if len(upperFields) < 2 || (upperFields[1] != "SELECT" && (len(upperFields) < 4 || upperFields[1] != "QUERY" || upperFields[2] != "PLAN" || upperFields[3] != "SELECT")) {
			return "", errors.New("EXPLAIN is only allowed for SELECT queries")
		}
	default:
		return "", fmt.Errorf("only SELECT/WITH read-only queries are allowed (got %q)", upperFields[0])
	}

	if m := forbiddenSQLKeywordRe.FindString(scrubbed); m != "" {
		return "", fmt.Errorf("forbidden SQL keyword %q in read-only query", strings.ToUpper(m))
	}
	if m := sensitiveTableRe.FindString(scrubbed); m != "" {
		return "", fmt.Errorf("access to sensitive table %q is denied", strings.ToLower(m))
	}
	return s, nil
}

// QuerySQLiteReadOnly executes a validated SELECT query against an allowlisted SQLite file in kernel mode=ro.
func QuerySQLiteReadOnly(ctx context.Context, dbMap map[string]string, dbAlias, rawSQL string, limit int) (map[string]any, error) {
	if len(dbMap) == 0 {
		dbMap = DefaultReadOnlyDBs()
	}
	alias := strings.ToLower(strings.TrimSpace(dbAlias))
	if alias == "" {
		alias = "harness"
	}
	dbPath, ok := dbMap[alias]
	if !ok {
		keys := make([]string, 0, len(dbMap))
		for k := range dbMap {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return nil, fmt.Errorf("unknown sqlite db alias %q (allowed: %s)", alias, strings.Join(keys, ", "))
	}

	cleanSQL, err := ValidateReadOnlySQL(rawSQL)
	if err != nil {
		return nil, err
	}

	if limit <= 0 {
		limit = 50
	} else if limit > 200 {
		limit = 200
	}

	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// Kernel read-only URI + query_only PRAGMA ensures mutations fail at the SQLite engine level too.
	// If cross-user WAL files (-shm/-wal) deny access, retry once with immutable=1 so read-only
	// inspection of stephen's hscc.db still works without elevating privileges.
	dsns := []string{
		fmt.Sprintf("file:%s?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(3000)", dbPath),
		fmt.Sprintf("file:%s?mode=ro&immutable=1&_pragma=query_only(1)", dbPath),
	}
	var db *sql.DB
	var rows *sql.Rows
	for idx, dsn := range dsns {
		candDB, openErr := sql.Open("sqlite", dsn)
		if openErr != nil {
			err = openErr
			continue
		}
		candDB.SetMaxOpenConns(1)
		candRows, qErr := candDB.QueryContext(runCtx, cleanSQL)
		if qErr == nil {
			db = candDB
			rows = candRows
			err = nil
			break
		}
		_ = candDB.Close()
		err = qErr
		if idx == 0 && strings.Contains(strings.ToLower(qErr.Error()), "unable to open") {
			continue
		}
		break
	}
	if err != nil {
		return nil, fmt.Errorf("sqlite query failed: %w", err)
	}
	defer func() { _ = db.Close() }()
	defer func() { _ = rows.Close() }()

	cols, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("read columns: %w", err)
	}

	const maxPayloadBytes = 12 * 1024
	totalBytes := 0
	outRows := make([]map[string]any, 0, minInt(limit, 32))
	truncated := false

	scanDest := make([]any, len(cols))
	scanPtrs := make([]any, len(cols))
	for i := range cols {
		scanPtrs[i] = &scanDest[i]
	}

	for rows.Next() {
		if len(outRows) >= limit {
			truncated = true
			break
		}
		if err := rows.Scan(scanPtrs...); err != nil {
			return nil, fmt.Errorf("scan row: %w", err)
		}
		rowObj := make(map[string]any, len(cols))
		for i, col := range cols {
			val := scanDest[i]
			switch v := val.(type) {
			case []byte:
				rowObj[col] = truncateRunes(string(v), 500)
			case string:
				rowObj[col] = truncateRunes(v, 500)
			default:
				rowObj[col] = v
			}
		}
		encoded, _ := json.Marshal(rowObj)
		if totalBytes+len(encoded) > maxPayloadBytes && len(outRows) > 0 {
			truncated = true
			break
		}
		totalBytes += len(encoded)
		outRows = append(outRows, rowObj)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate rows: %w", err)
	}

	return map[string]any{
		"db":        alias,
		"columns":   cols,
		"row_count": len(outRows),
		"truncated": truncated,
		"rows":      outRows,
	}, nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// RegisterSQLiteReadOnlyTool registers sqlite_query_readonly onto srv with an allowlisted DB map.
func RegisterSQLiteReadOnlyTool(srv *mcpproto.Server, dbMap map[string]string) {
	if len(dbMap) == 0 {
		dbMap = ParseReadOnlyDBMap(os.Getenv("FXZ_SQLITE_RO_DBS"))
	}
	aliases := make([]string, 0, len(dbMap))
	for k := range dbMap {
		aliases = append(aliases, k)
	}
	sort.Strings(aliases)

	srv.Register(mcpproto.Tool{
		Name:        "sqlite_query_readonly",
		Description: fmt.Sprintf("Run bounded read-only SELECT queries against allowlisted SQLite DBs (%s).", strings.Join(aliases, ", ")),
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"sql"},
			"properties": map[string]any{
				"db":    map[string]any{"type": "string", "enum": aliases, "description": "Allowlisted DB alias (default: harness)"},
				"sql":   map[string]any{"type": "string", "description": "Single SELECT or WITH read-only SQL query"},
				"limit": map[string]any{"type": "integer", "description": "Max rows to return (1-200, default 50)"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				DB    string `json:"db"`
				SQL   string `json:"sql"`
				Limit int    `json:"limit"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			res, err := QuerySQLiteReadOnly(ctx, dbMap, in.DB, in.SQL, in.Limit)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})
}
