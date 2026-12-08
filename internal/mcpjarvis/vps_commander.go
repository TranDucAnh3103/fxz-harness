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

	"github.com/tranducanh3103/harness-agent/internal/mcpservers/gitsys"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

const maxExecCaptureBytes = 64 * 1024 // 64 KiB RAM cap per command

var (
	validUnitNamePattern = regexp.MustCompile(`^[a-zA-Z0-9@._-]+$`)

	// Catastrophic self-destruct / lockout patterns that require BOTH Root PIN AND confirm_destructive=true.
	destructivePatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\brm\s+(-[a-z]*f[a-z]*\s+)?(-[a-z]*r[a-z]*\s+)?(/\s*$|/\*|--no-preserve-root)`),
		regexp.MustCompile(`(?i)\brm\s+-[a-z]*r[a-z]*f[a-z]*\s+(/etc|/usr|/var|/boot|/opt|/home/stephen)\s*$`),
		regexp.MustCompile(`(?i)\b(mkfs|fdisk|parted|wipefs|shred)\b`),
		regexp.MustCompile(`(?i)\bdd\s+.*\bof=/dev/`),
		regexp.MustCompile(`(?i)\b(reboot|shutdown|poweroff|halt|init\s+0|init\s+6|systemctl\s+(reboot|poweroff|halt))\b`),
		regexp.MustCompile(`(?i)\bsystemctl\s+(stop|disable|mask)\s+.*\b(ssh|sshd|tailscaled)(\.service)?\b`),
		regexp.MustCompile(`(?i)\bufw\s+(disable|reset)\b`),
		regexp.MustCompile(`(?i)\bkill\s+-9\s+1\b`),
	}

	// Secret exfiltration / forbidden target indicators blocked even with PIN in vps_exec.
	secretCmdPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)/opt/harness-agent/secrets\b`),
		regexp.MustCompile(`(?i)/opt/harness-agent/config/(harness\.env|9router\.env|picoclaw-config\.json)`),
		regexp.MustCompile(`(?i)/opt/harness-agent/data/9router/db/`),
		regexp.MustCompile(`(?i)\b(master\.key|reset_key\.txt|ipc\.key|vault\.enc|groq\.key\.enc|gemini\.key\.enc)\b`),
		regexp.MustCompile(`(?i)(/\.ssh/|id_ed25519|id_rsa|authorized_keys|/\.config/gh/)`),
		regexp.MustCompile(`(?i)(/etc/shadow|/etc/gshadow|/etc/sudoers|/proc/[^/\s]+/environ)`),
		regexp.MustCompile(`(?i)/home/stephen/memostack/\.env\b`),
		regexp.MustCompile(`(?i)(^|[;&|]\s*)(printenv|env)\s*($|[;&|])`),
	}

	protectedUnits = map[string]bool{
		"ssh":              true,
		"sshd":             true,
		"tailscaled":       true,
		"docker":           true,
		"containerd":       true,
		"dbus":             true,
		"systemd-journald": true,
		"systemd-resolved": true,
	}

	safeReadOnlyBinaries = map[string]bool{
		"uptime":     true,
		"free":       true,
		"df":         true,
		"ps":         true,
		"ss":         true,
		"ls":         true,
		"head":       true,
		"tail":       true,
		"wc":         true,
		"grep":       true,
		"egrep":      true,
		"rg":         true,
		"sort":       true,
		"uniq":       true,
		"cut":        true,
		"tr":         true,
		"cat":        true,
		"stat":       true,
		"du":         true,
		"date":       true,
		"uname":      true,
		"hostname":   true,
		"who":        true,
		"w":          true,
		"id":         true,
		"journalctl": true,
		"lsblk":      true,
		"lscpu":      true,
		"ip":         true,
		"echo":       true,
		"find":       true,
		"top":        true,
		"ping":       true,
	}

	safeSystemctlSubcmds = map[string]bool{
		"status":      true,
		"is-active":   true,
		"is-enabled":  true,
		"list-units":  true,
		"list-timers": true,
		"show":        true,
		"--failed":    true,
	}

	safeDockerSubcmds = map[string]bool{
		"ps":      true,
		"images":  true,
		"logs":    true,
		"inspect": true,
		"version": true,
		"info":    true,
	}

	safeGitSubcmds = map[string]bool{
		"status":    true,
		"log":       true,
		"diff":      true,
		"branch":    true,
		"show":      true,
		"rev-parse": true,
	}

	benignStderrDevNull = regexp.MustCompile(`2>\s*/dev/null`)
)

// limitedBuffer captures at most max bytes to prevent OOM on low-RAM hosts.
type limitedBuffer struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	if l.buf.Len() >= l.max {
		l.truncated = true
		return origLen, nil
	}
	rem := l.max - l.buf.Len()
	if len(p) > rem {
		_, _ = l.buf.Write(p[:rem])
		l.truncated = true
		return origLen, nil
	}
	_, _ = l.buf.Write(p)
	return origLen, nil
}

func (l *limitedBuffer) String() string {
	s := l.buf.String()
	if l.truncated {
		s += "\n... [output truncated at 64 KiB cap]"
	}
	return s
}

func normalizePathForPolicy(path string) string {
	cleaned := filepath.Clean(strings.TrimSpace(path))
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil && resolved != "" {
		cleaned = resolved
	} else if parentResolved, err := filepath.EvalSymlinks(filepath.Dir(cleaned)); err == nil && parentResolved != "" {
		cleaned = filepath.Join(parentResolved, filepath.Base(cleaned))
	}
	return filepath.ToSlash(strings.ToLower(cleaned))
}

// IsForbiddenSecretPath reports whether path points to credentials, vault keys, SSH keys, or OS auth files.
func IsForbiddenSecretPath(path string) bool {
	p := normalizePathForPolicy(path)
	if p == "" || p == "." {
		return false
	}
	forbiddenPrefixes := []string{
		"/opt/harness-agent/secrets",
		"/opt/harness-agent/data/9router/db",
		"/etc/shadow",
		"/etc/gshadow",
		"/etc/sudoers",
		"/root/.ssh",
	}
	for _, pref := range forbiddenPrefixes {
		if p == pref || strings.HasPrefix(p, pref+"/") {
			return true
		}
	}
	if strings.Contains(p, "/.ssh/") || strings.Contains(p, "/.config/gh/") {
		return true
	}
	if strings.HasPrefix(p, "/proc/") && strings.HasSuffix(p, "/environ") {
		return true
	}
	if strings.HasPrefix(p, "/opt/harness-agent/config/") {
		base := filepath.Base(p)
		if strings.HasSuffix(base, ".env") || strings.Contains(base, "picoclaw-config.json") || strings.Contains(base, ".bak") {
			return true
		}
	}
	base := filepath.Base(p)
	if strings.HasSuffix(base, ".env") || strings.HasSuffix(base, ".key") || strings.HasSuffix(base, ".enc") ||
		strings.HasSuffix(base, ".pem") || strings.HasSuffix(base, ".p12") ||
		strings.HasSuffix(base, ".db") || strings.HasSuffix(base, ".db-wal") || strings.HasSuffix(base, ".db-shm") ||
		base == "reset_key.txt" || base == "id_ed25519" || base == "id_rsa" || base == "authorized_keys" {
		return true
	}
	return false
}

// ReferencesSecretPath reports whether a shell command attempts to inspect secret/credential paths or dump env.
func ReferencesSecretPath(cmd string) bool {
	s := strings.TrimSpace(cmd)
	stripped := strings.NewReplacer(`"`, "", `'`, "", `\`, "").Replace(s)
	for _, re := range secretCmdPatterns {
		if re.MatchString(s) || re.MatchString(stripped) {
			return true
		}
	}
	// Catch glob obfuscations like /opt/harness-agent/secret?/master.k* or ~/.ssh/id_*
	globSensitiveHints := []string{
		"secret", "master", "vault", "reset_key", "ipc.key", ".env",
		"/opt/harness-agent/", "/etc/shadow", "/etc/gshadow", "/etc/sudoers",
		"/.ssh/", "/.config/gh/", "id_ed25519", "id_rsa", "authorized_keys",
	}
	for _, tok := range strings.Fields(strings.ToLower(stripped)) {
		if !strings.ContainsAny(tok, "*?[") {
			continue
		}
		for _, hint := range globSensitiveHints {
			if strings.Contains(tok, hint) {
				return true
			}
		}
	}
	return false
}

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

// IsSafeReadOnlyCommand returns true ONLY when cmd is a single-line allowlisted read-only diagnostic command
// without subshells, heredocs, output redirections, or script interpreters.
func IsSafeReadOnlyCommand(cmd string) bool {
	s := strings.TrimSpace(cmd)
	if s == "" || strings.ContainsAny(s, "\n\r`") {
		return false
	}
	if strings.Contains(s, "$(") || strings.Contains(s, "<<") || strings.Contains(s, "<(") || strings.Contains(s, ">(") {
		return false
	}
	// Strip benign "2>/dev/null" before rejecting any '>' redirection.
	sanitized := benignStderrDevNull.ReplaceAllString(s, "")
	if strings.Contains(sanitized, ">") {
		return false
	}

	segments, ok := splitShellSegmentsStrict(sanitized)
	if !ok || len(segments) == 0 {
		return false
	}
	isAllowedBinPath := func(raw string) bool {
		if !strings.Contains(raw, "/") {
			return true
		}
		cleaned := filepath.ToSlash(filepath.Clean(raw))
		return strings.HasPrefix(cleaned, "/usr/bin/") || strings.HasPrefix(cleaned, "/bin/")
	}
	for _, seg := range segments {
		fields := strings.Fields(seg)
		if len(fields) == 0 {
			continue
		}
		if !isAllowedBinPath(fields[0]) {
			return false
		}
		bin := filepath.Base(fields[0])
		switch bin {
		case "sudo":
			// Only permit read-only "sudo -n docker ps|images|logs|inspect|version|info" without PIN.
			idx := 1
			for idx < len(fields) && strings.HasPrefix(fields[idx], "-") {
				if fields[idx] != "-n" {
					return false
				}
				idx++
			}
			if idx >= len(fields) || !isAllowedBinPath(fields[idx]) || filepath.Base(fields[idx]) != "docker" {
				return false
			}
			if idx+1 >= len(fields) || !safeDockerSubcmds[fields[idx+1]] {
				return false
			}
		case "systemctl":
			if len(fields) < 2 || !safeSystemctlSubcmds[fields[1]] {
				return false
			}
		case "docker":
			if len(fields) < 2 || !safeDockerSubcmds[fields[1]] {
				return false
			}
		case "git":
			subIdx := 1
			for subIdx < len(fields) && fields[subIdx] == "-C" {
				subIdx += 2
			}
			if subIdx >= len(fields) || !safeGitSubcmds[fields[subIdx]] {
				return false
			}
		case "find":
			for _, f := range fields[1:] {
				fl := strings.ToLower(f)
				if fl == "-exec" || fl == "-execdir" || fl == "-delete" || fl == "-ok" || fl == "-okdir" ||
					fl == "-fprint" || fl == "-fprint0" || fl == "-fprintf" || fl == "-fls" {
					return false
				}
			}
		default:
			if !safeReadOnlyBinaries[bin] {
				return false
			}
		}
	}
	return true
}

func splitShellSegmentsStrict(s string) ([]string, bool) {
	var segs []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			cur.WriteByte(ch)
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			cur.WriteByte(ch)
			continue
		}
		if !inSingle && !inDouble {
			if ch == ';' || ch == '|' {
				segs = append(segs, strings.TrimSpace(cur.String()))
				cur.Reset()
				if ch == '|' && i+1 < len(s) && s[i+1] == '|' {
					i++
				}
				continue
			}
			if ch == '&' {
				if i+1 < len(s) && s[i+1] == '&' {
					segs = append(segs, strings.TrimSpace(cur.String()))
					cur.Reset()
					i++
					continue
				}
				// Reject unquoted single '&' background execution operator.
				return nil, false
			}
		}
		cur.WriteByte(ch)
	}
	if tail := strings.TrimSpace(cur.String()); tail != "" {
		segs = append(segs, tail)
	}
	return segs, true
}

// RequiresRootPIN enforces PIN-by-default: any command outside the safe read-only allowlist requires a fresh 6-digit Root PIN.
func RequiresRootPIN(cmd string) (bool, string) {
	s := strings.TrimSpace(cmd)
	if isDestr, reason := CheckDestructive(s); isDestr {
		return true, reason
	}
	if IsSafeReadOnlyCommand(s) {
		return false, ""
	}
	return true, "Chính sách PIN-by-default: mọi lệnh ghi, script (python/bash/curl), sudo, hoặc điều khiển dịch vụ/Docker đều bắt buộc xác thực mã PIN 6 số NodePilot."
}

func IsSensitiveFilePath(path string) bool {
	p := normalizePathForPolicy(path)
	if IsForbiddenSecretPath(path) {
		return true
	}
	if strings.HasPrefix(p, "/etc/") || strings.HasPrefix(p, "/opt/harness-agent/") || strings.HasPrefix(p, "/root/") {
		return true
	}
	if strings.HasSuffix(p, ".env") || strings.Contains(p, "docker-compose") || strings.Contains(p, "secrets") || strings.HasSuffix(p, ".sh") {
		return true
	}
	base := filepath.Base(p)
	if base == ".bashrc" || base == ".bash_profile" || base == ".profile" || base == ".zshrc" || base == ".zprofile" {
		return true
	}
	return false
}

func cleanExecEnv() []string {
	secretKeys := []string{
		"TOKEN", "SECRET", "PASSWORD", "API_KEY", "MASTER_KEY", "RESET_KEY", "IPC_KEY", "PRIVATE_KEY",
	}
	raw := os.Environ()
	out := make([]string, 0, len(raw))
	for _, kv := range raw {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		ku := strings.ToUpper(k)
		drop := false
		for _, bad := range secretKeys {
			if strings.Contains(ku, bad) {
				drop = true
				break
			}
		}
		if !drop {
			out = append(out, kv)
		}
	}
	return out
}

func checkRootPINGuard(v *vault.Vault, pin, purpose string) (map[string]any, error) {
	if v == nil {
		return map[string]any{
			"blocked_requires_pin": true,
			"reason":               "Vault bảo mật chưa khởi tạo nên từ chối thao tác nhạy cảm để an toàn.",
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

// VPSExec runs a bash command on the VPS with secret-path denial, PIN-by-default guard, destructive guard, clean env, and 64 KiB output cap.
func VPSExec(ctx context.Context, v *vault.Vault, command, workDir string, timeoutSec int, pin string, confirmDestructive bool) (map[string]any, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return nil, errors.New("command là bắt buộc")
	}
	if ReferencesSecretPath(command) {
		return map[string]any{
			"blocked_secret_policy": true,
			"command":               command,
			"reason":                "Chặn truy cập tệp bí mật, khóa mã hóa hoặc biến môi trường chứa token (.env, secrets/, .ssh/, /proc/*/environ).",
		}, nil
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
	cmd.Env = cleanExecEnv()
	if strings.TrimSpace(workDir) != "" {
		cmd.Dir = strings.TrimSpace(workDir)
	}
	outBuf := &limitedBuffer{max: maxExecCaptureBytes}
	cmd.Stdout = outBuf
	cmd.Stderr = outBuf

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

	output := boundOutput(outBuf.String(), 5200)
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

func runDirectCommand(ctx context.Context, timeout time.Duration, bin string, args ...string) (string, int, int64, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, args...)
	cmd.Env = cleanExecEnv()
	outBuf := &limitedBuffer{max: maxExecCaptureBytes}
	cmd.Stdout = outBuf
	cmd.Stderr = outBuf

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
	return outBuf.String(), exitCode, elapsed, err
}

func runDockerCommand(ctx context.Context, timeout time.Duration, args ...string) (string, int, int64, error) {
	out, code, elapsed, err := runDirectCommand(ctx, timeout, "docker", args...)
	if err != nil && (strings.Contains(strings.ToLower(out), "permission denied") || strings.Contains(strings.ToLower(out), "cannot connect to the docker daemon")) {
		sudoArgs := append([]string{"-n", "/usr/bin/docker"}, args...)
		return runDirectCommand(ctx, timeout, "sudo", sudoArgs...)
	}
	return out, code, elapsed, err
}

// VPSManageUnit controls a validated systemd unit or Docker container directly (no shell interpolation),
// enforcing Root PIN for all mutating actions and normalizing .service suffixes.
func VPSManageUnit(ctx context.Context, v *vault.Vault, kind, name, action, pin string, confirmDestructive bool) (map[string]any, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	name = strings.TrimSpace(name)
	action = strings.ToLower(strings.TrimSpace(action))
	if name == "" {
		return nil, errors.New("name là bắt buộc")
	}
	if !validUnitNamePattern.MatchString(name) {
		return nil, fmt.Errorf("tên unit/container %q chứa ký tự không hợp lệ", name)
	}

	if action != "status" && action != "logs" && action != "inspect" {
		if blocked, err := checkRootPINGuard(v, pin, fmt.Sprintf("vps_manage_unit %s:%s %s", kind, name, action)); err != nil {
			return nil, err
		} else if blocked != nil {
			blocked["target"] = name
			blocked["action"] = action
			return blocked, nil
		}
	}

	if kind == "systemd" || kind == "service" {
		baseName := strings.TrimSuffix(strings.ToLower(name), ".service")
		if protectedUnits[baseName] && (action == "stop" || action == "disable") && !confirmDestructive {
			return map[string]any{
				"blocked_needs_confirmation": true,
				"reason":                     fmt.Sprintf("Dừng %s có thể làm mất hoàn toàn quyền SSH/Tailscale hoặc dịch vụ lõi VPS.", name),
				"instruction":                "Hỏi Stephen xác nhận trên Discord rồi gọi lại với confirm_destructive=true nếu thực sự cần.",
			}, nil
		}
		var out string
		var code int
		var elapsed int64
		var err error
		switch action {
		case "status":
			out, code, elapsed, err = runDirectCommand(ctx, 15*time.Second, "systemctl", "status", name, "--no-pager", "-l")
		case "logs":
			out, code, elapsed, err = runDirectCommand(ctx, 15*time.Second, "journalctl", "-u", name, "-n", "50", "--no-pager")
		case "start", "stop", "restart", "reload", "enable", "disable":
			out, code, elapsed, err = runDirectCommand(ctx, 35*time.Second, "sudo", "-n", "/usr/bin/systemctl", action, name)
			stateOut, _, _, _ := runDirectCommand(ctx, 5*time.Second, "systemctl", "is-active", name)
			if s := strings.TrimSpace(stateOut); s != "" {
				out = strings.TrimSpace(out + "\nstate: " + s)
			}
		default:
			return nil, fmt.Errorf("action systemd %q không hỗ trợ (start/stop/restart/reload/status/logs/enable/disable)", action)
		}
		res := map[string]any{
			"kind":        "systemd",
			"target":      name,
			"action":      action,
			"exit_code":   code,
			"duration_ms": elapsed,
			"output":      boundOutput(out, 5200),
		}
		if err != nil && code == -1 {
			res["error"] = err.Error()
		}
		return res, nil
	}

	if kind == "docker" || kind == "container" {
		var out string
		var code int
		var elapsed int64
		var err error
		switch action {
		case "logs":
			out, code, elapsed, err = runDockerCommand(ctx, 20*time.Second, "logs", "--tail", "60", name)
		case "status", "inspect":
			out, code, elapsed, err = runDockerCommand(ctx, 15*time.Second, "ps", "-a", "--filter", "name="+name, "--format", "table {{.Names}}\t{{.Image}}\t{{.Status}}\t{{.Ports}}")
		case "start", "stop", "restart", "pause", "unpause":
			out, code, elapsed, err = runDockerCommand(ctx, 45*time.Second, action, name)
		default:
			return nil, fmt.Errorf("action docker %q không hỗ trợ (start/stop/restart/status/logs/pause/unpause)", action)
		}
		res := map[string]any{
			"kind":        "docker",
			"target":      name,
			"action":      action,
			"exit_code":   code,
			"duration_ms": elapsed,
			"output":      boundOutput(out, 5200),
		}
		if err != nil && code == -1 {
			res["error"] = err.Error()
		}
		return res, nil
	}
	return nil, errors.New("kind phải là systemd hoặc docker")
}

// VPSFileRead reads a slice of lines from a non-secret file on the VPS.
func VPSFileRead(path string, startLine, maxLines int) (map[string]any, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, errors.New("path là bắt buộc")
	}
	if IsForbiddenSecretPath(path) {
		return nil, fmt.Errorf("từ chối đọc tệp bí mật/nhạy cảm theo chính sách Zero-Trust: %s", filepath.Base(path))
	}
	if startLine <= 0 {
		startLine = 1
	}
	if maxLines <= 0 || maxLines > 250 {
		maxLines = 120
	}
	cleaned := filepath.Clean(path)
	info, err := os.Stat(cleaned)
	if err != nil {
		return nil, err
	}
	const maxReadBytes = 2 * 1024 * 1024
	if info.Size() > maxReadBytes {
		return nil, fmt.Errorf("tệp quá lớn (%d bytes > giới hạn %d bytes), hãy dùng tail/head qua vps_exec", info.Size(), maxReadBytes)
	}
	raw, err := os.ReadFile(cleaned)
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

// VPSFileWrite writes or appends to a file on the VPS, blocking secret/auth files and enforcing Root PIN + 0600 mode on sensitive files.
func VPSFileWrite(v *vault.Vault, path, content, mode, pin string) (map[string]any, error) {
	path = filepath.Clean(strings.TrimSpace(path))
	if path == "" || path == "." {
		return nil, errors.New("path là bắt buộc")
	}
	if IsForbiddenSecretPath(path) {
		return nil, fmt.Errorf("từ chối ghi đè tệp bí mật/khóa hệ thống: %s", filepath.Base(path))
	}
	sensitive := IsSensitiveFilePath(path)
	if sensitive {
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
	if info, err := os.Stat(path); err == nil && mode != "append" && info.Size() <= 2*1024*1024 {
		if old, rErr := os.ReadFile(path); rErr == nil {
			backupPath = path + ".jarvis.bak"
			_ = os.WriteFile(backupPath, old, 0o600)
		}
	}
	filePerm := os.FileMode(0o644)
	if sensitive {
		filePerm = 0o600
	}
	if strings.EqualFold(mode, "append") {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, filePerm)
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
		if err := os.WriteFile(path, []byte(content), filePerm); err != nil {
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

// VPSSystemSnapshot gathers a rich live VPS health snapshot safely without shell interpolation.
func VPSSystemSnapshot(ctx context.Context) (map[string]any, error) {
	var sb strings.Builder
	addSection := func(title, out string) {
		sb.WriteString("=== " + title + " ===\n")
		sb.WriteString(strings.TrimSpace(out))
		sb.WriteString("\n")
	}
	start := time.Now()
	vitals, _ := gitsys.ReadSystemVitals(ctx, false, false)
	addSection("CPU", fmt.Sprintf("CPU: %.1f%% (%d cores)", vitals.CPUUsedPct, vitals.CPUCores))
	if out, _, _, _ := runDirectCommand(ctx, 5*time.Second, "uptime", "-p"); out != "" {
		addSection("UPTIME", out)
	}
	if out, _, _, _ := runDirectCommand(ctx, 5*time.Second, "free", "-h"); out != "" {
		addSection("MEMORY", out)
	}
	if vitals.DiskTotalGiB > 0 {
		addSection("DISK", fmt.Sprintf("Disk: %.1f GiB / %.1f GiB (%.1f%%)", vitals.DiskUsedGiB, vitals.DiskTotalGiB, vitals.DiskUsedPct))
	} else if out, _, _, _ := runDirectCommand(ctx, 5*time.Second, "df", "-h", "/"); out != "" {
		addSection("DISK", out)
	}
	if out, _, _, _ := runDirectCommand(ctx, 5*time.Second, "systemctl", "--failed", "--no-pager", "--no-legend"); true {
		if strings.TrimSpace(out) == "" {
			out = "none"
		}
		addSection("FAILED SYSTEMD", out)
	}
	if out, _, _, _ := runDockerCommand(ctx, 6*time.Second, "ps", "-a", "--format", "table {{.Names}}\t{{.Status}}\t{{.Ports}}"); out != "" {
		addSection("DOCKER", out)
	}
	if out, _, _, _ := runDirectCommand(ctx, 5*time.Second, "ps", "-eo", "pid,comm,%cpu,%mem,rss", "--sort=-rss"); out != "" {
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) > 10 {
			lines = lines[:10]
		}
		addSection("TOP RAM PROCS", strings.Join(lines, "\n"))
	}
	if out, _, _, _ := runDirectCommand(ctx, 5*time.Second, "ss", "-tln"); out != "" {
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) > 18 {
			lines = lines[:18]
		}
		addSection("LISTENING PORTS", strings.Join(lines, "\n"))
	}
	return map[string]any{
		"exit_code":   0,
		"duration_ms": time.Since(start).Milliseconds(),
		"output":      boundOutput(sb.String(), 5200),
	}, nil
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
