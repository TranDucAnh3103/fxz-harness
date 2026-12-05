package mcpeco

import (
	"context"
	"database/sql"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/store"
	"github.com/tranducanh3103/harness-agent/internal/vault"
	_ "modernc.org/sqlite"
)

const NodePilotFrontendURL = "https://node-pilot-frm5.vercel.app"

var (
	allowedSystemdServices = map[string]bool{
		"mysql":            true,
		"hscc-api":         true,
		"tunnel-wavelink":  true,
		"tunnel-memostack": true,
		"tunnel-nodepilot": true,
		"docker":           true,
		"nginx":            true,
		"9router":          true,
		"webhook-bridge":   true,
	}
	allowedDockerContainers = map[string]bool{
		"wavelink-backend":     true,
		"memostack-api":        true,
		"memostack-db":         true,
		"memostack-nginx":      true,
		"wavelink-watchtower":  true,
		"nodepilot-watchtower": true,
	}
	tunnelRegex = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`)
)

// NodePilotClient provides read-only NodePilot telemetry plus PIN-gated VPS & project stack control.
type NodePilotClient struct {
	vault       *vault.Vault
	store       *store.Store
	hsccDBPath  string
	ownerUserID string
}

// NewNodePilotClient creates a NodePilot/VPS controller.
func NewNodePilotClient(v *vault.Vault, st *store.Store, hsccDBPath, ownerUserID string) *NodePilotClient {
	if strings.TrimSpace(hsccDBPath) == "" {
		hsccDBPath = "/home/stephen/nodepilot/data/hscc.db"
	}
	return &NodePilotClient{
		vault:       v,
		store:       st,
		hsccDBPath:  hsccDBPath,
		ownerUserID: strings.TrimSpace(ownerUserID),
	}
}

// Overview returns live NodePilot targets, systemd states, Docker containers, images, and tunnel URLs.
func (c *NodePilotClient) Overview(ctx context.Context) (map[string]any, error) {
	services := []string{"9router", "picoclaw", "webhook-bridge", "mysql", "docker", "hscc-api", "tunnel-wavelink", "tunnel-memostack", "tunnel-nodepilot"}
	svcStates := make(map[string]string, len(services))
	for _, s := range services {
		svcStates[s] = systemctlIsActive(ctx, s)
	}

	containers := runLines(ctx, "docker", "ps", "-a", "--format", "{{.Names}}\t{{.Image}}\t{{.Status}}")
	images := runLines(ctx, "docker", "images", "--format", "{{.Repository}}:{{.Tag}}\t{{.Size}}\t{{.CreatedSince}}")

	targets := c.readManagedTargets(ctx)
	rootUnlocked := false
	var sessionExpiry string
	if c.vault != nil && c.ownerUserID != "" {
		if exp, ok, err := c.vault.RootSessionExpiry(c.ownerUserID); err == nil && ok {
			rootUnlocked = true
			sessionExpiry = exp.Local().Format(time.RFC3339)
		}
	}

	return map[string]any{
		"nodepilot_web":     NodePilotFrontendURL,
		"root_unlocked":     rootUnlocked,
		"session_expiry":    sessionExpiry,
		"systemd_services":  svcStates,
		"docker_containers": containers,
		"docker_images":     images,
		"managed_targets":   targets,
		"tunnel_urls":       ReadAllTunnelURLs(),
	}, nil
}

// ReadAllTunnelURLs parses the latest trycloudflare URL from the 3 known project logs.
func ReadAllTunnelURLs() map[string]string {
	paths := map[string]string{
		"wavelink":  "/home/stephen/quick-tunnel.log",
		"memostack": "/home/stephen/memostack/quick-tunnel.log",
		"nodepilot": "/home/stephen/nodepilot/quick-tunnel.log",
	}
	out := make(map[string]string, len(paths))
	for name, p := range paths {
		if u := readLastTunnelURL(p); u != "" {
			out[name] = u
		} else {
			out[name] = "unavailable"
		}
	}
	return out
}

func readLastTunnelURL(path string) string {
	cmdCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cmdCtx, "tail", "-n", "120", path).Output()
	if err != nil {
		return ""
	}
	matches := tunnelRegex.FindAllString(string(out), -1)
	if len(matches) == 0 {
		return ""
	}
	return matches[len(matches)-1]
}

// MetricsHistory reads recent metric_samples from NodePilot's hscc.db in read-only mode.
func (c *NodePilotClient) MetricsHistory(ctx context.Context, limit int) (map[string]any, error) {
	if limit <= 0 || limit > 60 {
		limit = 20
	}
	db, err := c.openHSCCReadOnly()
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()

	cols, rows, err := queryGenericRows(ctx, db, `SELECT * FROM metric_samples ORDER BY rowid DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("query metric_samples: %w", err)
	}
	return map[string]any{
		"count":   len(rows),
		"columns": cols,
		"samples": rows,
	}, nil
}

// AuditAndBootHistory returns NodePilot audit/task events plus harness boot recovery events.
func (c *NodePilotClient) AuditAndBootHistory(ctx context.Context, limit int) (map[string]any, error) {
	if limit <= 0 || limit > 40 {
		limit = 15
	}
	var auditRows, taskRows []map[string]any
	if db, err := c.openHSCCReadOnly(); err == nil {
		defer func() { _ = db.Close() }()
		_, auditRows, _ = queryGenericRows(ctx, db, `SELECT * FROM audit_events ORDER BY rowid DESC LIMIT ?`, limit)
		_, taskRows, _ = queryGenericRows(ctx, db, `SELECT * FROM task_executions ORDER BY rowid DESC LIMIT ?`, limit)
	}
	var bootEvents []store.BootEvent
	if c.store != nil {
		bootEvents, _ = c.store.ListBootEvents(ctx, limit)
	}
	return map[string]any{
		"boot_events":     bootEvents,
		"audit_events":    auditRows,
		"task_executions": taskRows,
	}, nil
}

// ServiceLogs fetches the last lines of an allowlisted systemd unit or Docker container.
func (c *NodePilotClient) ServiceLogs(ctx context.Context, target string, lines int) (string, error) {
	target = strings.TrimSpace(target)
	if lines <= 0 || lines > 100 {
		lines = 40
	}
	if allowedSystemdServices[target] || target == "picoclaw" {
		cmdCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		out, err := exec.CommandContext(cmdCtx, "journalctl", "-u", target, "-n", fmt.Sprintf("%d", lines), "--no-pager").CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("journalctl %s: %w (%s)", target, err, strings.TrimSpace(string(out)))
		}
		return string(out), nil
	}
	if allowedDockerContainers[target] {
		cmdCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		out, err := exec.CommandContext(cmdCtx, "docker", "logs", "--tail", fmt.Sprintf("%d", lines), target).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("docker logs %s: %w (%s)", target, err, strings.TrimSpace(string(out)))
		}
		return string(out), nil
	}
	return "", fmt.Errorf("target %q không nằm trong allowlist quan sát log", target)
}

// ControlService runs start/stop/restart on an allowlisted systemd service or Docker container after Root PIN check.
func (c *NodePilotClient) ControlService(ctx context.Context, userID, pin, kind, name, action string) (map[string]any, error) {
	if err := c.authorize(userID, pin); err != nil {
		return nil, err
	}
	action = strings.ToLower(strings.TrimSpace(action))
	switch action {
	case "start", "stop", "restart":
	default:
		return nil, fmt.Errorf("action phải là start, stop hoặc restart")
	}

	kind = strings.ToLower(strings.TrimSpace(kind))
	name = strings.TrimSpace(name)
	cmdCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	switch kind {
	case "systemd", "service":
		if !allowedSystemdServices[name] {
			return nil, fmt.Errorf("service %q không nằm trong allowlist điều khiển", name)
		}
		out, err := exec.CommandContext(cmdCtx, "sudo", "-n", "systemctl", action, name).CombinedOutput()
		if err != nil {
			return nil, fmt.Errorf("systemctl %s %s failed: %w (%s)", action, name, err, strings.TrimSpace(string(out)))
		}
		state := systemctlIsActive(ctx, name)
		return map[string]any{
			"kind":        "systemd",
			"target":      name,
			"action":      action,
			"state":       state,
			"tunnel_urls": ReadAllTunnelURLs(),
		}, nil

	case "docker", "container":
		if !allowedDockerContainers[name] {
			return nil, fmt.Errorf("container %q không nằm trong allowlist điều khiển", name)
		}
		out, err := exec.CommandContext(cmdCtx, "docker", action, name).CombinedOutput()
		if err != nil {
			return nil, fmt.Errorf("docker %s %s failed: %w (%s)", action, name, err, strings.TrimSpace(string(out)))
		}
		return map[string]any{
			"kind":   "docker",
			"target": name,
			"action": action,
			"output": strings.TrimSpace(string(out)),
		}, nil

	default:
		return nil, fmt.Errorf("kind phải là systemd hoặc docker")
	}
}

// ControlStack starts/restarts an entire project stack (memostack, wavelink, nodepilot, tunnels, all) after Root PIN check.
func (c *NodePilotClient) ControlStack(ctx context.Context, userID, pin, stack, action string) (map[string]any, error) {
	if err := c.authorize(userID, pin); err != nil {
		return nil, err
	}
	stack = strings.ToLower(strings.TrimSpace(stack))
	action = strings.ToLower(strings.TrimSpace(action))
	if action == "" {
		action = "start"
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	var logLines []string
	run := func(label string, bin string, args ...string) {
		out, err := exec.CommandContext(cmdCtx, bin, args...).CombinedOutput()
		if err != nil {
			logLines = append(logLines, fmt.Sprintf("[ERR] %s: %v (%s)", label, err, strings.TrimSpace(string(out))))
		} else {
			logLines = append(logLines, fmt.Sprintf("[OK] %s", label))
		}
	}

	switch stack {
	case "memostack":
		if action == "restart" {
			run("memostack compose restart", "docker", "compose", "-f", "/home/stephen/memostack/docker-compose.yml", "restart")
		} else {
			run("memostack compose up -d", "docker", "compose", "-f", "/home/stephen/memostack/docker-compose.yml", "up", "-d")
		}
	case "wavelink":
		if action == "redeploy" {
			run("redeploy-wavelink.sh", "/home/stephen/redeploy-wavelink.sh")
		} else {
			run("mysql start", "sudo", "-n", "systemctl", "start", "mysql")
			run("wavelink-backend "+action, "docker", action, "wavelink-backend")
		}
	case "nodepilot":
		run("hscc-api "+action, "sudo", "-n", "systemctl", action, "hscc-api")
	case "tunnels":
		run("restart-tunnel.sh", "/home/stephen/restart-tunnel.sh")
	case "all":
		run("docker.service start", "sudo", "-n", "systemctl", "start", "docker")
		run("mysql.service start", "sudo", "-n", "systemctl", "start", "mysql")
		run("hscc-api start", "sudo", "-n", "systemctl", "start", "hscc-api")
		run("memostack up -d", "docker", "compose", "-f", "/home/stephen/memostack/docker-compose.yml", "up", "-d")
		run("wavelink-backend start", "docker", "start", "wavelink-backend")
		run("tunnels start", "sudo", "-n", "systemctl", "start", "tunnel-wavelink", "tunnel-memostack", "tunnel-nodepilot")
		time.Sleep(3 * time.Second)
	default:
		return nil, fmt.Errorf("stack không hợp lệ (chọn: memostack, wavelink, nodepilot, tunnels, all)")
	}

	return map[string]any{
		"stack":       stack,
		"action":      action,
		"steps":       logLines,
		"tunnel_urls": ReadAllTunnelURLs(),
	}, nil
}

func (c *NodePilotClient) authorize(userID, pin string) error {
	if c.vault == nil {
		return fmt.Errorf("vault chưa được cấu hình")
	}
	uid := strings.TrimSpace(userID)
	if uid == "" {
		uid = c.ownerUserID
	}
	return c.vault.VerifyPINOrSession(uid, pin)
}

func (c *NodePilotClient) openHSCCReadOnly() (*sql.DB, error) {
	dsn := fmt.Sprintf("file:%s?mode=ro&_busy_timeout=3000", c.hsccDBPath)
	return sql.Open("sqlite", dsn)
}

func (c *NodePilotClient) readManagedTargets(ctx context.Context) []map[string]any {
	db, err := c.openHSCCReadOnly()
	if err != nil {
		return nil
	}
	defer func() { _ = db.Close() }()
	_, rows, err := queryGenericRows(ctx, db, `SELECT * FROM managed_targets LIMIT 25`)
	if err != nil {
		return nil
	}
	return rows
}

func queryGenericRows(ctx context.Context, db *sql.DB, query string, args ...any) ([]string, []map[string]any, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		return nil, nil, err
	}
	var out []map[string]any
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, nil, err
		}
		row := make(map[string]any, len(cols))
		for i, col := range cols {
			if b, ok := vals[i].([]byte); ok {
				row[col] = string(b)
			} else {
				row[col] = vals[i]
			}
		}
		out = append(out, row)
	}
	return cols, out, rows.Err()
}

func systemctlIsActive(ctx context.Context, name string) string {
	cmdCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cmdCtx, "systemctl", "is-active", name).Output()
	s := strings.TrimSpace(string(out))
	if s != "" {
		return s
	}
	if err != nil {
		return "inactive"
	}
	return "unknown"
}

func runLines(ctx context.Context, bin string, args ...string) []string {
	cmdCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cmdCtx, bin, args...).Output()
	if err != nil {
		return nil
	}
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		l = strings.TrimSpace(l)
		if l != "" {
			lines = append(lines, l)
		}
	}
	return lines
}
