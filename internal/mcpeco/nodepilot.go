package mcpeco

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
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
	criticalStopServices = map[string]bool{
		"docker":         true,
		"nginx":          true,
		"9router":        true,
		"webhook-bridge": true,
		"hscc-api":       true,
		"mysql":          true,
		"picoclaw":       true,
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

	hsccMu sync.Mutex
	hsccDB *sql.DB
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
	svcStates := systemctlIsActiveBatch(ctx, services)

	var containers, images []string
	var targets []map[string]any
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		containers = runDockerLines(ctx, "ps", "-a", "--format", "{{.Names}}\t{{.Image}}\t{{.Status}}")
	}()
	go func() {
		defer wg.Done()
		images = runDockerLines(ctx, "images", "--format", "{{.Repository}}:{{.Tag}}\t{{.Size}}\t{{.CreatedSince}}")
	}()
	go func() {
		defer wg.Done()
		targets = c.readManagedTargets(ctx)
	}()
	wg.Wait()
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
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	const tailBytes int64 = 16 * 1024
	if st, err := f.Stat(); err == nil && st.Size() > tailBytes {
		_, _ = f.Seek(-tailBytes, io.SeekEnd)
	}
	out, err := io.ReadAll(io.LimitReader(f, tailBytes+1024))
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
	db, err := c.getHSCCReadOnly()
	if err != nil {
		return nil, err
	}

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
	if db, err := c.getHSCCReadOnly(); err == nil {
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

func normalizeServiceTarget(target string) string {
	return strings.TrimSuffix(strings.TrimSpace(target), ".service")
}

// ServiceLogs fetches the last lines of an allowlisted systemd unit or Docker container.
func (c *NodePilotClient) ServiceLogs(ctx context.Context, target string, lines int) (string, error) {
	rawTarget := strings.TrimSpace(target)
	normSvc := normalizeServiceTarget(rawTarget)
	if lines <= 0 || lines > 100 {
		lines = 40
	}
	if allowedSystemdServices[normSvc] || normSvc == "picoclaw" {
		cmdCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		out, err := exec.CommandContext(cmdCtx, "journalctl", "-u", normSvc, "-n", fmt.Sprintf("%d", lines), "--no-pager").CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("journalctl %s: %w (%s)", normSvc, err, strings.TrimSpace(string(out)))
		}
		return string(out), nil
	}
	if allowedDockerContainers[rawTarget] {
		cmdCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		out, err := runDockerCombined(cmdCtx, "logs", "--tail", fmt.Sprintf("%d", lines), rawTarget)
		if err != nil {
			return "", fmt.Errorf("docker logs %s: %w (%s)", rawTarget, err, strings.TrimSpace(string(out)))
		}
		return string(out), nil
	}
	return "", fmt.Errorf("target %q không nằm trong allowlist quan sát log", rawTarget)
}

// ControlService runs start/stop/restart on an allowlisted systemd service or Docker container after Root PIN check.
func (c *NodePilotClient) ControlService(ctx context.Context, userID, pin, kind, name, action string) (map[string]any, error) {
	action = strings.ToLower(strings.TrimSpace(action))
	switch action {
	case "start", "stop", "restart":
	default:
		return nil, fmt.Errorf("action phải là start, stop hoặc restart")
	}

	kind = strings.ToLower(strings.TrimSpace(kind))
	name = strings.TrimSpace(name)
	if (kind == "systemd" || kind == "service") && action == "stop" && criticalStopServices[normalizeServiceTarget(name)] {
		if err := c.authorizeFreshSensitive(userID, pin, "vps_control_service stop:"+name); err != nil {
			return nil, err
		}
	} else {
		if err := c.authorize(userID, pin); err != nil {
			return nil, err
		}
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	switch kind {
	case "systemd", "service":
		normSvc := normalizeServiceTarget(name)
		if !allowedSystemdServices[normSvc] {
			return nil, fmt.Errorf("service %q không nằm trong allowlist điều khiển", name)
		}
		out, err := exec.CommandContext(cmdCtx, "sudo", "-n", "/usr/bin/systemctl", action, normSvc).CombinedOutput()
		if err != nil {
			return nil, fmt.Errorf("systemctl %s %s failed: %w (%s)", action, normSvc, err, strings.TrimSpace(string(out)))
		}
		state := systemctlIsActive(ctx, normSvc)
		return map[string]any{
			"kind":        "systemd",
			"target":      normSvc,
			"action":      action,
			"state":       state,
			"tunnel_urls": ReadAllTunnelURLs(),
		}, nil

	case "docker", "container":
		if !allowedDockerContainers[name] {
			return nil, fmt.Errorf("container %q không nằm trong allowlist điều khiển", name)
		}
		out, err := runDockerCombined(cmdCtx, action, name)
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
	switch action {
	case "start", "restart", "redeploy":
	default:
		return nil, fmt.Errorf("action không hợp lệ (chọn: start, restart, redeploy)")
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
			run("mysql start", "sudo", "-n", "/usr/bin/systemctl", "start", "mysql")
			out, err := runDockerCombined(cmdCtx, action, "wavelink-backend")
			if err != nil {
				logLines = append(logLines, fmt.Sprintf("[ERR] wavelink-backend %s: %v (%s)", action, err, strings.TrimSpace(string(out))))
			} else {
				logLines = append(logLines, fmt.Sprintf("[OK] wavelink-backend %s", action))
			}
		}
	case "nodepilot":
		if action == "redeploy" {
			return nil, fmt.Errorf("stack nodepilot chỉ hỗ trợ start hoặc restart")
		}
		run("hscc-api "+action, "sudo", "-n", "/usr/bin/systemctl", action, "hscc-api")
	case "tunnels":
		run("restart-tunnel.sh", "/home/stephen/restart-tunnel.sh")
	case "all":
		run("docker.service start", "sudo", "-n", "/usr/bin/systemctl", "start", "docker")
		run("mysql.service start", "sudo", "-n", "/usr/bin/systemctl", "start", "mysql")
		run("hscc-api start", "sudo", "-n", "/usr/bin/systemctl", "start", "hscc-api")
		run("memostack up -d", "docker", "compose", "-f", "/home/stephen/memostack/docker-compose.yml", "up", "-d")
		if out, err := runDockerCombined(cmdCtx, "start", "wavelink-backend"); err != nil {
			logLines = append(logLines, fmt.Sprintf("[ERR] wavelink-backend start: %v (%s)", err, strings.TrimSpace(string(out))))
		} else {
			logLines = append(logLines, "[OK] wavelink-backend start")
		}
		run("tunnels start", "sudo", "-n", "/usr/bin/systemctl", "start", "tunnel-wavelink", "tunnel-memostack", "tunnel-nodepilot")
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

func (c *NodePilotClient) authorizeFreshSensitive(userID, pin, purpose string) error {
	if c.vault == nil {
		return fmt.Errorf("vault chưa được cấu hình")
	}
	if strings.TrimSpace(pin) != "" {
		_, err := c.vault.VerifyFreshSensitivePIN("owner", pin, purpose)
		return err
	}
	if _, ok, err := c.vault.HasFreshSensitiveApproval("owner"); err != nil {
		return err
	} else if ok {
		return nil
	}
	return fmt.Errorf("dừng dịch vụ trọng yếu yêu cầu Root PIN 6 số còn hạn 5 phút (/sec-verify-pin)")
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

func (c *NodePilotClient) getHSCCReadOnly() (*sql.DB, error) {
	c.hsccMu.Lock()
	defer c.hsccMu.Unlock()
	if c.hsccDB != nil {
		return c.hsccDB, nil
	}
	dsn := fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(3000)", c.hsccDBPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	c.hsccDB = db
	return db, nil
}

func (c *NodePilotClient) readManagedTargets(ctx context.Context) []map[string]any {
	db, err := c.getHSCCReadOnly()
	if err != nil {
		return nil
	}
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

func systemctlIsActiveBatch(ctx context.Context, names []string) map[string]string {
	outMap := make(map[string]string, len(names))
	if len(names) == 0 {
		return outMap
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	args := append([]string{"is-active"}, names...)
	out, _ := exec.CommandContext(cmdCtx, "systemctl", args...).Output()
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	for i, name := range names {
		state := "inactive"
		if i < len(lines) {
			if s := strings.TrimSpace(lines[i]); s != "" {
				state = s
			}
		}
		outMap[name] = state
	}
	return outMap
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

func runDockerCombined(ctx context.Context, args ...string) ([]byte, error) {
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil && (strings.Contains(strings.ToLower(string(out)), "permission denied") || strings.Contains(strings.ToLower(string(out)), "cannot connect to the docker daemon")) {
		sudoArgs := append([]string{"-n", "/usr/bin/docker"}, args...)
		return exec.CommandContext(ctx, "sudo", sudoArgs...).CombinedOutput()
	}
	return out, err
}

func runDockerLines(ctx context.Context, args ...string) []string {
	cmdCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	out, err := runDockerCombined(cmdCtx, args...)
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
