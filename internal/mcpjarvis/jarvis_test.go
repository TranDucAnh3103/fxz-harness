package mcpjarvis

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tranducanh3103/harness-agent/internal/vault"
)

func TestCheckDestructive(t *testing.T) {
	mustBlock := []string{
		"rm -rf /",
		"sudo rm -rf /*",
		"sudo reboot",
		"shutdown -h now",
		"sudo systemctl stop sshd",
		"sudo systemctl disable tailscaled",
		"sudo ufw disable",
		"dd if=/dev/zero of=/dev/sda",
	}
	for _, cmd := range mustBlock {
		if blocked, _ := CheckDestructive(cmd); !blocked {
			t.Fatalf("expected destructive guard to block %q", cmd)
		}
	}

	mustAllow := []string{
		"docker ps -a",
		"sudo systemctl restart hscc-api",
		"docker compose -f /home/stephen/memostack/docker-compose.yml up -d",
		"rm -rf /tmp/old-cache",
		"git pull origin main",
		"free -h && df -h",
	}
	for _, cmd := range mustAllow {
		if blocked, reason := CheckDestructive(cmd); blocked {
			t.Fatalf("unexpected destructive block for safe command %q: %s", cmd, reason)
		}
	}
}

func TestRequiresRootPINAndEnforcement(t *testing.T) {
	sensitive := []string{
		"sudo systemctl stop nginx",
		"sudo systemctl restart hscc-api",
		"docker stop wavelink-backend",
		"docker rm -f memostack-api",
		"rm -rf /tmp/testdir",
		"sudo ufw deny 8080",
		"python3 -c 'print(1)'",
		"curl https://example.com",
		"echo hi > /tmp/x",
		"uptime && rm -f /tmp/x",
		"echo ok & rm -rf /tmp/x",
		"/tmp/cat /etc/passwd",
		"find /tmp -fprintf /tmp/pwn '%p\n'",
	}
	for _, cmd := range sensitive {
		if req, _ := RequiresRootPIN(cmd); !req {
			t.Fatalf("expected RequiresRootPIN for %q", cmd)
		}
	}
	safe := []string{
		"docker ps -a",
		"free -h",
		"uptime",
		"uptime && df -h /",
		"journalctl -u picoclaw -n 20 --no-pager",
		"systemctl is-active 9router.service",
	}
	for _, cmd := range safe {
		if req, _ := RequiresRootPIN(cmd); req {
			t.Fatalf("unexpected RequiresRootPIN for safe cmd %q", cmd)
		}
	}

	// Secret path blocking on VPSFileRead & VPSExec
	if !IsForbiddenSecretPath("/opt/harness-agent/secrets/master.key") {
		t.Fatalf("expected master.key to be forbidden")
	}
	if !IsForbiddenSecretPath("/opt/harness-agent/config/harness.env") {
		t.Fatalf("expected harness.env to be forbidden")
	}
	if !IsForbiddenSecretPath("/home/stephen/.ssh/id_ed25519") {
		t.Fatalf("expected ssh key to be forbidden")
	}
	if _, err := VPSFileRead("/opt/harness-agent/secrets/master.key", 1, 10); err == nil {
		t.Fatalf("expected VPSFileRead to reject secret file")
	}
	if !ReferencesSecretPath("cat /opt/harness-agent/config/harness.env") {
		t.Fatalf("expected ReferencesSecretPath to catch harness.env")
	}
	if !ReferencesSecretPath(`cat /opt/harness-agent/sec""rets/master.key`) {
		t.Fatalf("expected ReferencesSecretPath to catch quoted secret path")
	}
	if !ReferencesSecretPath(`cat /opt/harness-agent/secret?/master.k*`) {
		t.Fatalf("expected ReferencesSecretPath to catch globbed secret path")
	}
	if !IsForbiddenSecretPath("/opt/harness-agent/data/webhook-bridge.db") {
		t.Fatalf("expected .db path to be forbidden")
	}

	// Command injection & .service suffix protection in VPSManageUnit
	if _, err := VPSManageUnit(context.Background(), nil, "systemd", "$(id)", "status", "", false); err == nil {
		t.Fatalf("expected invalid unit name injection to be rejected")
	}

	v, err := vault.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := v.SetRootPIN("", "310306", "", ""); err != nil {
		t.Fatal(err)
	}

	// Without fresh PIN, stopping a unit must be blocked!
	res, err := VPSManageUnit(context.Background(), v, "systemd", "nginx", "stop", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if blk, _ := res["blocked_requires_pin"].(bool); !blk {
		t.Fatalf("expected stop without PIN to be blocked, got %#v", res)
	}

	// After fresh PIN verification, sensitive command passes PIN gate (catastrophic check still applies, including .service suffix).
	if _, err := v.VerifyFreshSensitivePIN("owner", "310306", "test"); err != nil {
		t.Fatal(err)
	}
	resSSH, err := VPSManageUnit(context.Background(), v, "systemd", "ssh.service", "stop", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if destr, _ := resSSH["blocked_needs_confirmation"].(bool); !destr {
		t.Fatalf("expected ssh.service to trigger protectedUnits confirmation, got %#v", resSSH)
	}
	res2, err := VPSExec(context.Background(), v, "sudo systemctl stop sshd", "", 5, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if blk, _ := res2["blocked_requires_pin"].(bool); blk {
		t.Fatalf("expected PIN gate to pass after VerifyFreshSensitivePIN, got %#v", res2)
	}
	if destr, _ := res2["blocked_needs_confirmation"].(bool); !destr {
		t.Fatalf("expected catastrophic confirmation after PIN passed for stop sshd, got %#v", res2)
	}
}

func TestVPSFileReadWriteAndBackup(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sample.conf")

	if _, err := VPSFileWrite(nil, p, "line1\nline2\n", "overwrite", ""); err != nil {
		t.Fatalf("initial write failed: %v", err)
	}
	res, err := VPSFileWrite(nil, p, "updated1\nupdated2\nupdated3\n", "overwrite", "")
	if err != nil {
		t.Fatalf("second write failed: %v", err)
	}
	bakPath, _ := res["backup_path"].(string)
	if bakPath == "" {
		t.Fatalf("expected backup_path when overwriting existing file")
	}
	bakRaw, err := os.ReadFile(bakPath)
	if err != nil || !strings.Contains(string(bakRaw), "line1") {
		t.Fatalf("backup content mismatch: %q err=%v", string(bakRaw), err)
	}

	readRes, err := VPSFileRead(p, 2, 2)
	if err != nil {
		t.Fatalf("read failed: %v", err)
	}
	got, _ := readRes["content"].(string)
	if !strings.Contains(got, "updated2") || strings.Contains(got, "updated1") {
		t.Fatalf("unexpected slice content: %q", got)
	}
}

func TestCleanDDGLinkAndStripHTML(t *testing.T) {
	raw := "//duckduckgo.com/l/?uddg=https%3A%2F%2Fgolang.org%2Fdoc&rut=123"
	if got := cleanDDGLink(raw); got != "https://golang.org/doc" {
		t.Fatalf("cleanDDGLink = %q, want https://golang.org/doc", got)
	}
	htmlStr := "<html><script>var x=1;</script><body><h1>Hello</h1><p>World &amp; JARVIS</p></body></html>"
	if got := stripHTML(htmlStr); got != "Hello World & JARVIS" {
		t.Fatalf("stripHTML = %q", got)
	}
}

func TestBoundOutput_FitsInlineMCPBudget(t *testing.T) {
	long := strings.Repeat("a", 12000)
	out := boundOutput(long, 5200)
	if len([]rune(out)) > 5400 {
		t.Fatalf("boundOutput rune length = %d, expected <= 5400", len([]rune(out)))
	}
	if !strings.Contains(out, "chars omitted") {
		t.Fatalf("expected omission marker in bounded output")
	}
}
