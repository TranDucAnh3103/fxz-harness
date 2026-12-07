package mcpjarvis

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpproto"
	"github.com/tranducanh3103/harness-agent/internal/pkg/version"
	"github.com/tranducanh3103/harness-agent/internal/store"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

// RegisterTools registers all JARVIS tools (VPS full control, Web Search/Fetch, Gmail, Google Calendar, GitHub Extended, Monitor/RSS).
func RegisterTools(srv *mcpproto.Server, st *store.Store, v *vault.Vault, logger *slog.Logger) {
	gw := NewGoogleWorkspaceClient(v)
	gh := NewGitHubExtClient()

	auditVPS := func(ctx context.Context, action, detail string) {
		if st == nil {
			return
		}
		_, _ = st.AddDailyObservation(ctx, time.Now().Format("2006-01-02"), "vps-jarvis", fmt.Sprintf("[%s] %s", action, trimToChars(detail, 240)))
	}

	// --- 1. Full JARVIS VPS Control (5 tools, with NodePilot Root PIN guard on stop/delete/sensitive writes) ---
	srv.Register(mcpproto.Tool{
		Name:        "vps_exec",
		Description: "Run VPS bash command. stop/kill/rm/delete/drop/firewall/system-edit require fresh 6-digit NodePilot Root PIN (or inline pin).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"command"},
			"properties": map[string]any{
				"command":             map[string]any{"type": "string", "description": "bash command"},
				"working_dir":         map[string]any{"type": "string"},
				"timeout_sec":         map[string]any{"type": "integer", "description": "sec (45..180)"},
				"pin":                 map[string]any{"type": "string", "description": "6-digit Root PIN (spoken ok)"},
				"confirm_destructive": map[string]any{"type": "boolean", "description": "true only after explicit confirm"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Command            string `json:"command"`
				WorkingDir         string `json:"working_dir"`
				TimeoutSec         int    `json:"timeout_sec"`
				PIN                string `json:"pin"`
				ConfirmDestructive bool   `json:"confirm_destructive"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			res, err := VPSExec(ctx, v, in.Command, in.WorkingDir, in.TimeoutSec, in.PIN, in.ConfirmDestructive)
			if err != nil {
				return "", err
			}
			auditVPS(ctx, "vps_exec", in.Command)
			return marshalJSON(res)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "vps_manage_unit",
		Description: "Manage systemd/Docker unit. stop/disable requires fresh 6-digit Root PIN.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"kind", "name", "action"},
			"properties": map[string]any{
				"kind":                map[string]any{"type": "string", "enum": []string{"systemd", "docker"}},
				"name":                map[string]any{"type": "string"},
				"action":              map[string]any{"type": "string", "enum": []string{"status", "logs", "start", "stop", "restart", "reload", "enable", "disable"}},
				"pin":                 map[string]any{"type": "string", "description": "6-digit Root PIN"},
				"confirm_destructive": map[string]any{"type": "boolean"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Kind               string `json:"kind"`
				Name               string `json:"name"`
				Action             string `json:"action"`
				PIN                string `json:"pin"`
				ConfirmDestructive bool   `json:"confirm_destructive"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			res, err := VPSManageUnit(ctx, v, in.Kind, in.Name, in.Action, in.PIN, in.ConfirmDestructive)
			if err != nil {
				return "", err
			}
			auditVPS(ctx, "vps_manage_unit", fmt.Sprintf("%s:%s %s", in.Kind, in.Name, in.Action))
			return marshalJSON(res)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "vps_file_read",
		Description: "Read lines from VPS file.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"path"},
			"properties": map[string]any{
				"path":       map[string]any{"type": "string"},
				"start_line": map[string]any{"type": "integer"},
				"max_lines":  map[string]any{"type": "integer"},
			},
		},
		Handler: func(_ context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Path      string `json:"path"`
				StartLine int    `json:"start_line"`
				MaxLines  int    `json:"max_lines"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			res, err := VPSFileRead(in.Path, in.StartLine, in.MaxLines)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "vps_file_write",
		Description: "Write/append VPS file (auto .jarvis.bak; sensitive paths require 6-digit Root PIN).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"path", "content"},
			"properties": map[string]any{
				"path":    map[string]any{"type": "string"},
				"content": map[string]any{"type": "string"},
				"mode":    map[string]any{"type": "string", "enum": []string{"overwrite", "append"}},
				"pin":     map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Path    string `json:"path"`
				Content string `json:"content"`
				Mode    string `json:"mode"`
				PIN     string `json:"pin"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			res, err := VPSFileWrite(v, in.Path, in.Content, in.Mode, in.PIN)
			if err != nil {
				return "", err
			}
			auditVPS(ctx, "vps_file_write", in.Path)
			return marshalJSON(res)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "vps_system_snapshot",
		Description: "Full VPS snapshot: CPU %, uptime, RAM, Disk, failed systemd, Docker, top RAM, ports.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
			res, err := VPSSystemSnapshot(ctx)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})

	// --- 2. Web Search & Fetch (2 tools) ---
	srv.Register(mcpproto.Tool{
		Name:        "web_search",
		Description: "Internet web search (DuckDuckGo).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"query"},
			"properties": map[string]any{
				"query":       map[string]any{"type": "string"},
				"max_results": map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Query      string `json:"query"`
				MaxResults int    `json:"max_results"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			hits, err := WebSearch(ctx, in.Query, in.MaxResults)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"count": len(hits), "results": hits})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "web_fetch",
		Description: "Fetch readable text/JSON from URL.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"url"},
			"properties": map[string]any{
				"url":       map[string]any{"type": "string"},
				"max_chars": map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				URL      string `json:"url"`
				MaxChars int    `json:"max_chars"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			res, err := WebFetch(ctx, in.URL, in.MaxChars)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})

	// --- 3. Gmail & Google Calendar (5 tools) ---
	srv.Register(mcpproto.Tool{
		Name:        "gmail_search",
		Description: "Search Gmail messages (query syntax).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query":       map[string]any{"type": "string"},
				"max_results": map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Query      string `json:"query"`
				MaxResults int    `json:"max_results"`
			}
			_ = json.Unmarshal(raw, &in)
			msgs, err := gw.GmailSearch(ctx, in.Query, in.MaxResults)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"count": len(msgs), "messages": msgs})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "gmail_read",
		Description: "Read Gmail message by ID.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"message_id"},
			"properties": map[string]any{
				"message_id": map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				MessageID string `json:"message_id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			res, err := gw.GmailRead(ctx, in.MessageID)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "gmail_send",
		Description: "Create Gmail draft (draft_only=true default) or send (draft_only=false).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"to", "subject", "body"},
			"properties": map[string]any{
				"to":         map[string]any{"type": "string"},
				"subject":    map[string]any{"type": "string"},
				"body":       map[string]any{"type": "string"},
				"draft_only": map[string]any{"type": "boolean"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				To        string `json:"to"`
				Subject   string `json:"subject"`
				Body      string `json:"body"`
				DraftOnly *bool  `json:"draft_only"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			// Safe default: always create a draft unless caller explicitly passes draft_only=false.
			draftOnly := true
			if in.DraftOnly != nil {
				draftOnly = *in.DraftOnly
			}
			res, err := gw.GmailSend(ctx, in.To, in.Subject, in.Body, draftOnly)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "gcal_list_events",
		Description: "List upcoming Google Calendar events (days default 7).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"days":  map[string]any{"type": "integer"},
				"query": map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Days  int    `json:"days"`
				Query string `json:"query"`
			}
			_ = json.Unmarshal(raw, &in)
			evs, err := gw.CalendarListEvents(ctx, in.Days, in.Query)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"count": len(evs), "events": evs})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "gcal_create_event",
		Description: "Create Google Calendar event (RFC3339 +07:00).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"summary", "start_time"},
			"properties": map[string]any{
				"summary":     map[string]any{"type": "string"},
				"start_time":  map[string]any{"type": "string"},
				"end_time":    map[string]any{"type": "string"},
				"description": map[string]any{"type": "string"},
				"location":    map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Summary     string `json:"summary"`
				StartTime   string `json:"start_time"`
				EndTime     string `json:"end_time"`
				Description string `json:"description"`
				Location    string `json:"location"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			res, err := gw.CalendarCreateEvent(ctx, in.Summary, in.StartTime, in.EndTime, in.Description, in.Location)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})

	// --- 4. GitHub Extended (5 tools) ---
	srv.Register(mcpproto.Tool{
		Name:        "gh_list_issues",
		Description: "List GitHub issues (owner/repo).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"repo"},
			"properties": map[string]any{
				"repo":  map[string]any{"type": "string"},
				"state": map[string]any{"type": "string"},
				"limit": map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Repo  string `json:"repo"`
				State string `json:"state"`
				Limit int    `json:"limit"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", err
			}
			items, err := gh.ListIssues(ctx, in.Repo, in.State, in.Limit)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"count": len(items), "issues": items})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "gh_create_issue",
		Description: "Create GitHub issue.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"repo", "title"},
			"properties": map[string]any{
				"repo":   map[string]any{"type": "string"},
				"title":  map[string]any{"type": "string"},
				"body":   map[string]any{"type": "string"},
				"labels": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Repo   string   `json:"repo"`
				Title  string   `json:"title"`
				Body   string   `json:"body"`
				Labels []string `json:"labels"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", err
			}
			res, err := gh.CreateIssue(ctx, in.Repo, in.Title, in.Body, in.Labels)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "gh_comment",
		Description: "Comment on GitHub Issue/PR.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"repo", "number", "body"},
			"properties": map[string]any{
				"repo":   map[string]any{"type": "string"},
				"number": map[string]any{"type": "integer"},
				"body":   map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Repo   string `json:"repo"`
				Number int    `json:"number"`
				Body   string `json:"body"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", err
			}
			res, err := gh.CommentIssueOrPR(ctx, in.Repo, in.Number, in.Body)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "gh_workflow_runs",
		Description: "List GitHub Actions workflow runs.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"repo"},
			"properties": map[string]any{
				"repo":  map[string]any{"type": "string"},
				"limit": map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Repo  string `json:"repo"`
				Limit int    `json:"limit"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", err
			}
			runs, err := gh.WorkflowRuns(ctx, in.Repo, in.Limit)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"count": len(runs), "runs": runs})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "gh_read_file",
		Description: "Read file from GitHub repo.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"repo", "path"},
			"properties": map[string]any{
				"repo": map[string]any{"type": "string"},
				"path": map[string]any{"type": "string"},
				"ref":  map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Repo string `json:"repo"`
				Path string `json:"path"`
				Ref  string `json:"ref"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", err
			}
			res, err := gh.ReadFile(ctx, in.Repo, in.Path, in.Ref)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})

	// --- 5. Web/API Monitor & RSS (2 tools) ---
	srv.Register(mcpproto.Tool{
		Name:        "http_check_endpoints",
		Description: "Ping URLs/APIs concurrently; return HTTP status & latency.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"urls"},
			"properties": map[string]any{
				"urls": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				URLs []string `json:"urls"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", err
			}
			if len(in.URLs) == 0 {
				return "", fmt.Errorf("urls không được để trống")
			}
			res := CheckEndpoints(ctx, in.URLs)
			return marshalJSON(map[string]any{"count": len(res), "checks": res})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "rss_read_feed",
		Description: "Read RSS 2.0 / Atom feed entries.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"url"},
			"properties": map[string]any{
				"url":   map[string]any{"type": "string"},
				"limit": map[string]any{"type": "integer"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				URL   string `json:"url"`
				Limit int    `json:"limit"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", err
			}
			res, err := ReadRSSFeed(ctx, strings.TrimSpace(in.URL), in.Limit)
			if err != nil {
				return "", err
			}
			return marshalJSON(res)
		},
	})

	_ = logger
}

// NewServer constructs the configured mcp-jarvis stdio server.
func NewServer(st *store.Store, v *vault.Vault, logger *slog.Logger) *mcpproto.Server {
	srv := mcpproto.NewServer("mcp-jarvis", version.Version, logger)
	RegisterTools(srv, st, v, logger)
	return srv
}

func marshalJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("marshal jarvis output: %w", err)
	}
	return string(b), nil
}
