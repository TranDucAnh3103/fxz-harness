package mcpjarvis

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/vault"
)

var (
	// Catastrophic self-destruct / lockout patterns that require BOTH Root PIN AND confirm_destructive=true.
	destructivePatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\brm\s+(-[a-z]*f[a-z]*\s+)?(-[a-z]*r[a-z]*\s+)?(/\s*$|/\*|--no-preserve-root)`),
		regexp.MustCompile(`(?i)\brm\s+-[a-z]*r[a-z]*f[a-z]*\s+(/etc|/usr|/var|/boot|/opt|/home/stephen)\s*$`),
		regexp.MustCompile(`(?i)\b(mkfs|fdisk|parted|wipefs|shred)\b`),
		regexp.MustCompile(`(?i)\bdd\s+.*\bof=/dev/`),
		regexp.MustCompile(`(?i)\b(reboot|shutdown|poweroff|halt|init\s+0|init\s+6|systemctl\s+(reboot|poweroff|halt))\b`),
		regexp.MustCompile(`(?i)\bsystemctl\s+(stop|disable|mask)\s+.*\b(ssh|sshd|tailscaled)\b`),
		regexp.MustCompile(`(?i)\bufw\s+(disable|reset)\b`),
		regexp.MustCompile(`(?i)\bkill\s+-9\s+1\b`),
	}
	// Important / sensitive operations (stopping services/containers, deleting files/DB data, altering firewall/users)
	// that MUST be authorized by a fresh 6-digit NodePilot Root PIN verification (5-min window).
	sensitivePINPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bsystemctl\s+(stop|disable|mask|kill)\b`),
		regexp.MustCompile(`(?i)\bdocker\s+(stop|rm|rmi|kill|pause|system\s+prune|volume\s+rm|network\s+rm)\b`),
		regexp.MustCompile(`(?i)\bdocker\s+compose\b.*\b(down|stop|rm)\b`),
		regexp.MustCompile(`(?i)\b(rm|unlink|rmdir|shred|truncate)\b`),
		regexp.MustCompile(`(?i)\b(kill|pkill|killall)\b`),
		regexp.MustCompile(`(?i)\b(DROP\s+TABLE|DROP\s+DATABASE|TRUNCATE\s+TABLE|DELETE\s+FROM)\b`),
		regexp.MustCompile(`(?i)\b(ufw|iptables|nft|passwd|userdel|deluser|chmod\s+-R|chown\s+-R)\b`),
	}
	protectedUnits = map[string]bool{
		"ssh":        true,
		"sshd":       true,
		"tailscaled": true,
	}
)

// CheckDestructive returns a human-readable warning reason if the command could brick or lock out the VPS.
func CheckDestructive(cmd string) (bool, string) {
	s := strings.TrimSpace(cmd)
	for _, re := range destructivePatterns {
		if re.MatchString(s) {
			return true, fmt.Sprintf("Lệnh có nguy cơ mất kết nối hoặc phá hủy dữ liệu hệ thống (%s)", re.String())
		}
	}
	return false, ""
}

// RequiresRootPIN reports whether a shell command stops services/containers, deletes files/data, or alters system security.
func RequiresRootPIN(cmd string) (bool, string) {
	s := strings.TrimSpace(cmd)
	if isDestr, reason := CheckDestructive(s); isDestr {
		return true, reason
	}
	for _, re := range sensitivePINPatterns {
		if re.MatchString(s) {
			return true, fmt.Sprintf("Thao tác tắt/xóa/thay đổi hệ thống quan trọng (%s) bắt buộc xác thực mã PIN 6 số NodePilot.", re.String())
		}
	}
	return false, ""
}

func IsSensitiveFilePath(path string) bool {
	p := filepath.ToSlash(strings.ToLower(strings.TrimSpace(path)))
	if strings.HasPrefix(p, "/etc/") || strings.HasPrefix(p, "/opt/harness-agent/") || strings.HasPrefix(p, "/root/") {
		return true
	}
	if strings.HasSuffix(p, ".env") || strings.Contains(p, "docker-compose") || strings.Contains(p, "secrets") || strings.HasSuffix(p, ".sh") {
		return true
	}
	return false
}

func checkRootPINGuard(v *vault.Vault, pin, purpose string) (map[string]any, error) {
	if v == nil {
		return map[string]any{
			"blocked_requires_pin": true,
			"reason":               "Vault bảo mật chưa khởi tạo nên từ chối thao tác tắt/xóa để an toàn.",
		}, nil
	}
	if strings.TrimSpace(pin) != "" {
		if _, err := v.VerifyFreshSensitivePIN("owner", pin, purpose); err != nil {
			return map[string]any{
				"blocked_requires_pin": true,
				"reason":               err.Error(),
				"instruction":          "Mã PIN chưa đúng hoặc chưa đặt. Nếu quên PIN, dùng sec_request_otp(purpose='reset_pin') để gửi OTP về Gmail liên kết.",
			}, nil
		}
		return nil, nil
	}
	_, ok, err := v.HasFreshSensitiveApproval("owner")
	if err != nil {
		return map[string]any{
			"blocked_requires_pin": true,
			"reason":               err.Error(),
			"instruction":          "Chưa thiết lập mã PIN Root NodePilot (dùng /np-set-pin) hoặc Vault lỗi.",
		}, nil
	}
	if !ok {
		return map[string]any{
			"blocked_requires_pin": true,
			"reason":               vault.ErrSensitiveAuth.Error(),
			"instruction":          "Nếu đang chat text trên Discord: yêu cầu Stephen bấm popup ẩn `/sec-verify-pin` (tuyệt đối không gõ PIN công khai). Nếu đang nói chuyện trực tiếp trong Voice Channel jarvis-voice: mời Stephen đọc to mã PIN 6 số để JARVIS xác thực bằng sec_verify_root_pin rồi thực hiện ngay!",
		}, nil
	}
	return nil, nil
}

// VPSExec runs any bash command on the VPS with timeout, bounded output, Root PIN guard on stop/delete ops, and destructive guard.
func VPSExec(ctx context.Context, v *vault.Vault, command, workDir string, timeoutSec int, pin string, confirmDestructive bool) (map[string]any, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return nil, errors.New("command là bắt buộc")
	}
	if needsPIN, reason := RequiresRootPIN(command); needsPIN {
		if blocked, err := checkRootPINGuard(v, pin, "vps_exec: "+command); err != nil {
			return nil, err
		} else if blocked != nil {
			blocked["command"] = command
			blocked["matched_rule"] = reason
			return blocked, nil
		}
	}
	if isDestr, reason := CheckDestructive(command); isDestr && !confirmDestructive {
		return map[string]any{
			"blocked_needs_confirmation": true,
			"command":                    command,
			"reason":                     reason,
			"instruction":                "Đã xác thực PIN nhưng đây là lệnh có nguy cơ làm sập/mất kết nối VPS. Hỏi Stephen xác nhận 1 câu ngắn gọn trước khi gọi lại với confirm_destructive=true.",
		}, nil
	}
	if timeoutSec <= 0 || timeoutSec > 180 {
		timeoutSec = 45
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	defer cancel()

	cmd := exec.CommandContext(runCtx, "bash", "-lc", command)
	if strings.TrimSpace(workDir) != "" {
		cmd.Dir = strings.TrimSpace(workDir)
	}
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf

	start := time.Now()
	err := cmd.Run()
	elapsed := time.Since(start).Milliseconds()

	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}

	output := boundOutput(outBuf.String(), 10000)
	res := map[string]any{
		"command":     command,
		"exit_code":   exitCode,
		"duration_ms": elapsed,
		"output":      output,
	}
	if err != nil && exitCode == -1 {
		res["error"] = err.Error()
	}
	return res, nil
}

// VPSManageUnit controls ANY systemd unit or Docker container on the VPS, enforcing Root PIN for stop/disable/pause.
func VPSManageUnit(ctx context.Context, v *vault.Vault, kind, name, action, pin string, confirmDestructive bool) (map[string]any, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	name = strings.TrimSpace(name)
	action = strings.ToLower(strings.TrimSpace(action))
	if name == "" {
		return nil, errors.New("name là bắt buộc")
	}

	// Important stop/disable/pause operations require fresh NodePilot Root PIN verification.
	if action == "stop" || action == "disable" || action == "pause" {
		if blocked, err := checkRootPINGuard(v, pin, fmt.Sprintf("vps_manage_unit %s:%s %s", kind, name, action)); err != nil {
			return nil, err
		} else if blocked != nil {
			blocked["target"] = name
			blocked["action"] = action
			return blocked, nil
		}
	}

	if kind == "systemd" || kind == "service" {
		if protectedUnits[name] && (action == "stop" || action == "disable") && !confirmDestructive {
			return map[string]any{
				"blocked_needs_confirmation": true,
				"reason":                     fmt.Sprintf("Dừng %s có thể làm mất hoàn toàn quyền SSH/Tailscale vào VPS.", name),
				"instruction":                "Hỏi Stephen xác nhận trên Discord rồi gọi lại với confirm_destructive=true nếu thực sự cần.",
			}, nil
		}
		var cmd string
		switch action {
		case "status":
			cmd = fmt.Sprintf("systemctl status %q --no-pager -l | head -n 40", name)
		case "logs":
			cmd = fmt.Sprintf("journalctl -u %q -n 50 --no-pager", name)
		case "start", "stop", "restart", "reload", "enable", "disable":
			cmd = fmt.Sprintf("sudo -n systemctl %s %q && systemctl is-active %q || true", action, name, name)
		default:
			return nil, fmt.Errorf("action systemd %q không hỗ trợ (start/stop/restart/reload/status/logs/enable/disable)", action)
		}
		return VPSExec(ctx, v, cmd, "", 35, pin, true)
	}
	if kind == "docker" || kind == "container" {
		var cmd string
		switch action {
		case "logs":
			cmd = fmt.Sprintf("docker logs --tail 60 %q", name)
		case "status", "inspect":
			cmd = fmt.Sprintf("docker ps -a --filter name=%q --format 'table {{.Names}}\t{{.Image}}\t{{.Status}}\t{{.Ports}}'", name)
		case "start", "stop", "restart", "pause", "unpause":
			cmd = fmt.Sprintf("docker %s %q && docker ps -a --filter name=%q --format '{{.Names}}: {{.Status}}'", action, name, name)
		default:
			return nil, fmt.Errorf("action docker %q không hỗ trợ (start/stop/restart/status/logs/pause/unpause)", action)
		}
		return VPSExec(ctx, v, cmd, "", 45, pin, true)
	}
	return nil, errors.New("kind phải là systemd hoặc docker")
}

// VPSFileRead reads a slice of lines from any file on the VPS.
func VPSFileRead(path string, startLine, maxLines int) (map[string]any, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, errors.New("path là bắt buộc")
	}
	if startLine <= 0 {
		startLine = 1
	}
	if maxLines <= 0 || maxLines > 250 {
		maxLines = 120
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(raw), "\n")
	total := len(lines)
	sIdx := startLine - 1
	if sIdx >= total {
		return map[string]any{"path": path, "total_lines": total, "content": ""}, nil
	}
	eIdx := sIdx + maxLines
	if eIdx > total {
		eIdx = total
	}
	return map[string]any{
		"path":        path,
		"total_lines": total,
		"start_line":  startLine,
		"end_line":    eIdx,
		"content":     boundOutput(strings.Join(lines[sIdx:eIdx], "\n"), 10000),
	}, nil
}

// VPSFileWrite writes or appends to a file on the VPS, enforcing Root PIN on sensitive config/system files.
func VPSFileWrite(v *vault.Vault, path, content, mode, pin string) (map[string]any, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, errors.New("path là bắt buộc")
	}
	if IsSensitiveFilePath(path) {
		if blocked, err := checkRootPINGuard(v, pin, "vps_file_write: "+path); err != nil {
			return nil, err
		} else if blocked != nil {
			blocked["path"] = path
			return blocked, nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	backupPath := ""
	if _, err := os.Stat(path); err == nil && mode != "append" {
		if old, rErr := os.ReadFile(path); rErr == nil {
			backupPath = path + ".jarvis.bak"
			_ = os.WriteFile(backupPath, old, 0o600)
		}
	}
	if strings.EqualFold(mode, "append") {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return nil, err
		}
		_, wErr := f.WriteString(content)
		cErr := f.Close()
		if wErr != nil {
			return nil, wErr
		}
		if cErr != nil {
			return nil, cErr
		}
	} else {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return nil, err
		}
	}
	return map[string]any{
		"ok":          true,
		"path":        path,
		"bytes":       len(content),
		"mode":        mode,
		"backup_path": backupPath,
	}, nil
}

// VPSSystemSnapshot gathers a rich live VPS health snapshot in one shot for JARVIS diagnostics.
func VPSSystemSnapshot(ctx context.Context) (map[string]any, error) {
	script := `
echo "=== UPTIME & LOAD ==="
uptime
echo "=== MEMORY ==="
free -h
echo "=== DISK ==="
df -h / /home 2>/dev/null | uniq
echo "=== FAILED SYSTEMD ==="
systemctl --failed --no-pager --no-legend || true
echo "=== DOCKER ==="
docker ps -a --format 'table {{.Names}}\t{{.Status}}\t{{.Ports}}' 2>/dev/null || true
echo "=== TOP RAM PROCS ==="
ps -eo pid,comm,%cpu,%mem,rss --sort=-rss | head -n 10
echo "=== LISTENING PORTS ==="
ss -tlnp 2>/dev/null | head -n 20
`
	return VPSExec(ctx, nil, script, "", 20, "", true)
}

func boundOutput(s string, maxChars int) string {
	r := []rune(s)
	if len(r) <= maxChars {
		return s
	}
	head := maxChars * 65 / 100
	tail := maxChars - head
	return string(r[:head]) + fmt.Sprintf("\n\n... [%d chars omitted] ...\n\n", len(r)-maxChars) + string(r[len(r)-tail:])
}
