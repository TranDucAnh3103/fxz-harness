package webhook

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpeco"
	"github.com/tranducanh3103/harness-agent/internal/pkg/textutil"
	"github.com/tranducanh3103/harness-agent/internal/store"
)

const (
	bootInitialWait  = 15 * time.Second
	bootPollInterval = 5 * time.Second
	bootWaitMax      = 180 * time.Second
)

var (
	bootStageUnits = []string{
		"9router",
		"webhook-bridge",
		"picoclaw",
		"tailscaled",
		"nginx",
		"cloudflared-homeserver",
		"mysql",
		"docker",
		"hscc-api",
	}
	bootRequiredContainers = []string{
		"wavelink-backend",
		"memostack-db",
		"memostack-api",
		"homeserver-watchtower",
	}
)

type bootReadinessSnapshot struct {
	SvcPairs      []string
	DockerPairs   []string
	DownList      []string
	AllReady      bool
	ShutdownCause string
}

// StartBootReporter checks Linux /proc/sys/kernel/random/boot_id once after startup;
// waits for the full Stage 1 -> 2 -> 3 pipeline to settle (up to 180s), then records
// the VPS boot state and sends a single report to bootChannelID.
func (s *Server) StartBootReporter(ctx context.Context, bootChannelID string) {
	if s.store == nil || s.notifier == nil || strings.TrimSpace(bootChannelID) == "" {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		snap, ok := waitForBootReadiness(
			ctx,
			s.stopFlusher,
			bootInitialWait,
			bootPollInterval,
			bootWaitMax,
			collectBootReadiness,
		)
		if !ok {
			return
		}
		s.reportBootSnapshot(ctx, bootChannelID, snap)
	}()
}

func waitForBootReadiness(
	ctx context.Context,
	stopCh <-chan struct{},
	initialWait, pollInterval, maxWait time.Duration,
	probe func(context.Context) bootReadinessSnapshot,
) (bootReadinessSnapshot, bool) {
	if initialWait > 0 {
		t := time.NewTimer(initialWait)
		select {
		case <-ctx.Done():
			t.Stop()
			return bootReadinessSnapshot{}, false
		case <-stopCh:
			t.Stop()
			return bootReadinessSnapshot{}, false
		case <-t.C:
		}
	}

	deadline := time.Now().Add(maxWait)
	snap := probe(ctx)
	if snap.AllReady || maxWait <= 0 {
		return snap, true
	}

	if pollInterval <= 0 {
		pollInterval = 5 * time.Second
	}
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for !snap.AllReady && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return bootReadinessSnapshot{}, false
		case <-stopCh:
			return bootReadinessSnapshot{}, false
		case <-ticker.C:
			snap = probe(ctx)
		}
	}
	return snap, true
}

func collectBootReadiness(ctx context.Context) bootReadinessSnapshot {
	svcStates := make(map[string]string, len(bootStageUnits))
	for _, u := range bootStageUnits {
		svcStates[u] = quickSystemctlState(ctx, u)
	}
	containerStates := readDockerContainerStates(ctx)
	snap := evaluateBootReadiness(svcStates, containerStates)
	snap.ShutdownCause = detectLastShutdownReason(ctx)
	return snap
}

func evaluateBootReadiness(svcStates, containerStates map[string]string) bootReadinessSnapshot {
	var svcPairs []string
	var dockerPairs []string
	var downList []string

	for _, u := range bootStageUnits {
		st := strings.TrimSpace(svcStates[u])
		if st == "" {
			st = "unknown"
		}
		svcPairs = append(svcPairs, fmt.Sprintf("%s=%s", u, st))
		if st != "active" {
			downList = append(downList, fmt.Sprintf("systemd:%s(%s)", u, st))
		}
	}

	for _, c := range bootRequiredContainers {
		rawStatus, ok := containerStates[c]
		if !ok || strings.TrimSpace(rawStatus) == "" {
			dockerPairs = append(dockerPairs, fmt.Sprintf("%s=missing", c))
			downList = append(downList, fmt.Sprintf("docker:%s(missing)", c))
			continue
		}
		lower := strings.ToLower(strings.TrimSpace(rawStatus))
		shortSt := "down"
		if strings.HasPrefix(lower, "up") {
			if strings.Contains(lower, "unhealthy") {
				shortSt = "unhealthy"
				downList = append(downList, fmt.Sprintf("docker:%s(unhealthy)", c))
			} else if strings.Contains(lower, "health: starting") {
				shortSt = "starting"
				downList = append(downList, fmt.Sprintf("docker:%s(starting)", c))
			} else {
				shortSt = "up"
			}
		} else {
			downList = append(downList, fmt.Sprintf("docker:%s(%s)", c, strings.TrimSpace(rawStatus)))
		}
		dockerPairs = append(dockerPairs, fmt.Sprintf("%s=%s", c, shortSt))
	}

	return bootReadinessSnapshot{
		SvcPairs:    svcPairs,
		DockerPairs: dockerPairs,
		DownList:    downList,
		AllReady:    len(downList) == 0,
	}
}

func (s *Server) reportBootSnapshot(ctx context.Context, bootChannelID string, snap bootReadinessSnapshot) {
	bootRaw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return // non-Linux or restricted procfs
	}
	bootID := strings.TrimSpace(string(bootRaw))
	if bootID == "" {
		return
	}

	loc, _ := time.LoadLocation("Asia/Ho_Chi_Minh")
	if loc == nil {
		loc = time.FixedZone("ICT", 7*3600)
	}

	uptimeSec := readUptimeSeconds()
	tunnels := mcpeco.ReadAllTunnelURLs()
	tunnelsBytes, _ := json.Marshal(tunnels)
	errSummary := strings.Join(snap.DownList, ", ")
	combinedSummary := strings.Join(append(append([]string{}, snap.SvcPairs...), snap.DockerPairs...), ", ")

	inserted, rowID, err := s.store.TryRecordBootEvent(ctx, store.BootEvent{
		BootID:          bootID,
		BootedAt:        time.Now().In(loc).Format("2006-01-02 15:04:05 ICT"),
		UptimeSec:       uptimeSec,
		ServicesSummary: combinedSummary,
		TunnelsJSON:     string(tunnelsBytes),
		ErrorsSummary:   errSummary,
	})
	if err != nil || !inserted {
		return
	}

	statusLine := "[OK] Toàn bộ Harness, Tailscale, Nginx, Cloudflare Tunnel, DB và Docker đã sẵn sàng."
	if len(snap.DownList) > 0 {
		statusLine = fmt.Sprintf("[WARN] Sau %ds chờ vẫn còn %d mục chưa sẵn sàng: %s (dùng /np-unlock để điều khiển từ xa tại đây).", int(bootWaitMax.Seconds()), len(snap.DownList), errSummary)
	}

	prefs := s.store.GetOutputStylePrefs(ctx)
	msg := formatBootReportMessageWithMeta(
		rowID,
		time.Now().In(loc).Format("2006-01-02 15:04:05 ICT"),
		uptimeSec,
		snap.ShutdownCause,
		statusLine,
		tunnels,
		snap.SvcPairs,
		snap.DockerPairs,
		prefs,
	)
	if err := s.notifier.SendToChannel(ctx, bootChannelID, msg); err != nil {
		s.logger.Warn("send boot report failed; queuing in outbox", "error", err)
		if _, outErr := s.store.EnqueueOutbox(ctx, bootChannelID, msg, fmt.Sprintf("boot:%d", rowID)); outErr != nil {
			s.logger.Error("enqueue boot report outbox failed", "error", outErr)
		}
		return
	}
	_ = s.store.MarkBootEventNotified(ctx, rowID)
}

func formatBootReportMessage(rowID int64, detectedAt string, uptimeSec int64, statusLine string, tunnels map[string]string, svcPairs []string, prefs store.OutputStylePrefs) string {
	return formatBootReportMessageWithMeta(rowID, detectedAt, uptimeSec, "", statusLine, tunnels, svcPairs, nil, prefs)
}

func formatBootReportMessageWithMeta(
	rowID int64,
	detectedAt string,
	uptimeSec int64,
	shutdownCause string,
	statusLine string,
	tunnels map[string]string,
	svcPairs []string,
	dockerPairs []string,
	prefs store.OutputStylePrefs,
) string {
	routerLine := ""
	routerRow := ""
	if r := strings.TrimSpace(tunnels["9router"]); r != "" {
		routerLine = "\n- 9Router URL: " + r
		routerRow = "\n9Router URL      | " + r
	}
	causeLine := ""
	causeRow := ""
	if c := strings.TrimSpace(shutdownCause); c != "" {
		causeLine = fmt.Sprintf("\n- Lần tắt trước: `%s`", c)
		causeRow = fmt.Sprintf("\nLần tắt trước    | %s", c)
	}
	dockerLine := ""
	dockerRow := ""
	if len(dockerPairs) > 0 {
		dockerLine = fmt.Sprintf("\n- Docker: `%s`", strings.Join(dockerPairs, " | "))
		dockerRow = fmt.Sprintf("\nDocker           | %s", trimRunes(strings.Join(dockerPairs, " | "), 56))
	}

	if prefs.NoTables {
		return textutil.LimitDiscordLinkEmbeds(fmt.Sprintf(
			"**[FXZ harness] Báo cáo Khởi động `homeserver310306` (`boot #%d`)**\n"+
				"- Thời điểm phát hiện: `%s` | Uptime: `%ds`%s\n"+
				"- Trạng thái: %s\n"+
				"- WaveLink URL: %s\n"+
				"- MemoStack URL: %s\n"+
				"- NodePilot URL: %s%s\n"+
				"- Services: `%s`%s",
			rowID,
			detectedAt,
			uptimeSec,
			causeLine,
			statusLine,
			tunnels["wavelink"],
			tunnels["memostack"],
			tunnels["nodepilot"],
			routerLine,
			strings.Join(svcPairs, " | "),
			dockerLine,
		), 1)
	}
	return textutil.LimitDiscordLinkEmbeds(fmt.Sprintf(
		"**[FXZ harness] Báo cáo Khởi động `homeserver310306` (`boot #%d`)**\n"+
			"- Thời điểm phát hiện: `%s` | Uptime: `%ds`\n"+
			"- Trạng thái: %s\n"+
			"```text\n"+
			"Dịch vụ / Tunnel | Giá trị\n"+
			"-----------------+----------------------------------------------------------%s\n"+
			"WaveLink URL     | %s\n"+
			"MemoStack URL    | %s\n"+
			"NodePilot URL    | %s%s\n"+
			"Services         | %s%s\n"+
			"```",
		rowID,
		detectedAt,
		uptimeSec,
		statusLine,
		causeRow,
		tunnels["wavelink"],
		tunnels["memostack"],
		tunnels["nodepilot"],
		routerRow,
		trimRunes(strings.Join(svcPairs, " | "), 56),
		dockerRow,
	), 1)
}

func readUptimeSeconds() int64 {
	raw, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(raw))
	if len(fields) == 0 {
		return 0
	}
	f, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0
	}
	return int64(f)
}

func quickSystemctlState(ctx context.Context, unit string) string {
	cmdCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cmdCtx, "systemctl", "is-active", unit).Output()
	s := strings.TrimSpace(string(out))
	if s != "" {
		return s
	}
	if err != nil {
		return "inactive"
	}
	return "unknown"
}

func readDockerContainerStates(ctx context.Context) map[string]string {
	outMap := make(map[string]string)
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "docker", "ps", "-a", "--format", "{{.Names}}={{.Status}}").CombinedOutput()
	if err != nil && (strings.Contains(strings.ToLower(string(out)), "permission denied") || strings.Contains(strings.ToLower(string(out)), "cannot connect to the docker daemon")) {
		cctx2, cancel2 := context.WithTimeout(ctx, 3*time.Second)
		defer cancel2()
		out, err = exec.CommandContext(cctx2, "sudo", "-n", "/usr/bin/docker", "ps", "-a", "--format", "{{.Names}}={{.Status}}").CombinedOutput()
	}
	if err != nil {
		return outMap
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if name, st, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			outMap[strings.TrimSpace(name)] = strings.TrimSpace(st)
		}
	}
	return outMap
}

func detectLastShutdownReason(ctx context.Context) string {
	cmdCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cmdCtx, "last", "-x", "-n", "6", "reboot", "shutdown").Output()
	if err != nil {
		return "Không rõ"
	}
	return parseLastShutdownReason(string(out))
}

func parseLastShutdownReason(raw string) string {
	var kinds []string
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if f[0] == "reboot" || f[0] == "shutdown" {
			kinds = append(kinds, f[0])
		}
	}
	if len(kinds) < 2 {
		return "Khởi động lần đầu / Chưa có lịch sử"
	}
	// kinds[0] is the current boot ("reboot"); kinds[1] tells whether prior session ended cleanly.
	switch kinds[1] {
	case "shutdown":
		return "Tắt máy bình thường (clean shutdown)"
	case "reboot":
		return "Mất điện đột ngột / Crash (unclean power loss)"
	default:
		return "Không rõ"
	}
}
