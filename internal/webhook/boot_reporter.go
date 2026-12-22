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

	statusLine := "Toàn bộ dịch vụ và ứng dụng Docker đã sẵn sàng."
	if len(snap.DownList) > 0 {
		statusLine = fmt.Sprintf("Cần kiểm tra (%d mục chưa sẵn sàng sau %ds chờ): %s.", len(snap.DownList), int(bootWaitMax.Seconds()), errSummary)
	}

	nowStr := time.Now().In(loc).Format("2006-01-02 15:04:05 ICT")
	embed := buildBootReportEmbed(
		rowID,
		nowStr,
		uptimeSec,
		snap.ShutdownCause,
		statusLine,
		tunnels,
		snap.SvcPairs,
		snap.DockerPairs,
	)
	if err := s.notifier.SendEmbedToChannel(ctx, bootChannelID, embed); err != nil {
		prefs := s.store.GetOutputStylePrefs(ctx)
		msg := formatBootReportMessageWithMeta(
			rowID,
			nowStr,
			uptimeSec,
			snap.ShutdownCause,
			statusLine,
			tunnels,
			snap.SvcPairs,
			snap.DockerPairs,
			prefs,
		)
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

func countBootPairs(pairs []string, okState string) (ready int, total int, degraded []string) {
	for _, p := range pairs {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		total++
		name, state, ok := strings.Cut(p, "=")
		if !ok {
			degraded = append(degraded, p)
			continue
		}
		if strings.EqualFold(strings.TrimSpace(state), okState) {
			ready++
		} else {
			degraded = append(degraded, fmt.Sprintf("%s (%s)", strings.TrimSpace(name), strings.TrimSpace(state)))
		}
	}
	return ready, total, degraded
}

func buildBootReportEmbed(
	rowID int64,
	detectedAt string,
	uptimeSec int64,
	shutdownCause string,
	statusLine string,
	tunnels map[string]string,
	svcPairs []string,
	dockerPairs []string,
) DiscordEmbed {
	svcReady, svcTotal, svcDegraded := countBootPairs(svcPairs, "active")
	dkReady, dkTotal, dkDegraded := countBootPairs(dockerPairs, "up")
	degraded := append(svcDegraded, dkDegraded...)

	color := embedColorGreen
	title := fmt.Sprintf("🚀 Homeserver vừa khởi động lại · Lần #%d", rowID)
	if len(degraded) > 0 {
		color = embedColorAmber
		title = fmt.Sprintf("⚠️ Homeserver vừa khởi động lại · Lần #%d", rowID)
	}

	var statusParts []string
	if svcTotal > 0 {
		statusParts = append(statusParts, fmt.Sprintf("**%d/%d** dịch vụ", svcReady, svcTotal))
	}
	if dkTotal > 0 {
		statusParts = append(statusParts, fmt.Sprintf("**%d/%d** Docker", dkReady, dkTotal))
	}
	statusVal := strings.TrimSpace(statusLine)
	if len(degraded) == 0 && len(statusParts) > 0 {
		statusVal = "Sẵn sàng (" + strings.Join(statusParts, " · ") + ")"
	} else if len(statusParts) > 0 {
		statusVal = strings.Join(statusParts, " · ")
	}

	fields := []DiscordEmbedField{
		{Name: "Trạng thái", Value: statusVal, Inline: true},
		{Name: "Uptime", Value: fmt.Sprintf("**%ds**", uptimeSec), Inline: true},
	}
	if c := strings.TrimSpace(shutdownCause); c != "" {
		fields = append(fields, DiscordEmbedField{Name: "Lần tắt trước", Value: c, Inline: false})
	}
	if len(degraded) > 0 {
		fields = append(fields, DiscordEmbedField{Name: "Cần kiểm tra", Value: strings.Join(degraded, ", "), Inline: false})
	}

	var links []string
	if u := strings.TrimSpace(tunnels["wavelink"]); u != "" {
		links = append(links, fmt.Sprintf("[WaveLink](%s)", u))
	}
	if u := strings.TrimSpace(tunnels["memostack"]); u != "" {
		links = append(links, fmt.Sprintf("[MemoStack](%s)", u))
	}
	if u := strings.TrimSpace(tunnels["nodepilot"]); u != "" {
		links = append(links, fmt.Sprintf("[NodePilot](%s)", u))
	}
	if u := strings.TrimSpace(tunnels["9router"]); u != "" {
		links = append(links, fmt.Sprintf("[9Router](%s)", u))
	}
	if len(links) > 0 {
		fields = append(fields, DiscordEmbedField{Name: "Truy cập nhanh", Value: strings.Join(links, " · "), Inline: false})
	}

	var previewParts []string
	if svcTotal > 0 {
		previewParts = append(previewParts, fmt.Sprintf("%d/%d dịch vụ", svcReady, svcTotal))
	}
	if dkTotal > 0 {
		previewParts = append(previewParts, fmt.Sprintf("%d/%d Docker", dkReady, dkTotal))
	}
	preview := fmt.Sprintf("🚀 Homeserver khởi động lại (#%d)", rowID)
	if len(degraded) == 0 {
		if len(previewParts) > 0 {
			preview = fmt.Sprintf("🚀 Homeserver khởi động lại (#%d) · %s sẵn sàng", rowID, strings.Join(previewParts, ", "))
		} else {
			preview = fmt.Sprintf("🚀 Homeserver khởi động lại (#%d) · Đã sẵn sàng", rowID)
		}
	} else {
		shown := degraded
		extra := ""
		if len(shown) > 2 {
			extra = fmt.Sprintf(", +%d", len(shown)-2)
			shown = shown[:2]
		}
		preview = fmt.Sprintf("⚠️ Homeserver khởi động lại (#%d) · %d mục cần kiểm tra: %s%s", rowID, len(degraded), strings.Join(shown, ", "), extra)
	}

	actionBtns := []DiscordButton{
		makeCustomButton("Kiểm tra máy chủ", "ui:go:check-server", discordButtonPrimary),
		makeCustomButton("Khởi động dịch vụ", "ui:go:vps-start", discordButtonSecondary),
	}
	if len(degraded) > 0 {
		actionBtns = append(actionBtns, makeCustomButton("Mở khóa Root", "ui:modal:np-unlock", discordButtonDanger))
	}
	if u := strings.TrimSpace(tunnels["nodepilot"]); u != "" {
		actionBtns = append(actionBtns, makeLinkButton("Mở NodePilot", u))
	}

	return DiscordEmbed{
		Title:               title,
		Color:               color,
		Fields:              fields,
		Footer:              &DiscordEmbedFooter{Text: strings.TrimSpace(detectedAt)},
		NotificationPreview: preview,
		Components:          []DiscordActionRow{makeActionRow(actionBtns...)},
	}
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
	_ store.OutputStylePrefs,
) string {
	svcReady, svcTotal, svcDegraded := countBootPairs(svcPairs, "active")
	dkReady, dkTotal, dkDegraded := countBootPairs(dockerPairs, "up")
	degraded := append(svcDegraded, dkDegraded...)

	var sb strings.Builder
	if len(degraded) > 0 {
		sb.WriteString(fmt.Sprintf("⚠️ **Homeserver vừa khởi động lại** (lần #%d)\n", rowID))
	} else {
		sb.WriteString(fmt.Sprintf("🚀 **Homeserver vừa khởi động lại** (lần #%d)\n", rowID))
	}
	sb.WriteString(fmt.Sprintf("> Thời điểm: **%s** · Uptime **%ds**\n", strings.TrimSpace(detectedAt), uptimeSec))
	if c := strings.TrimSpace(shutdownCause); c != "" {
		sb.WriteString(fmt.Sprintf("> Lần tắt trước: %s\n", c))
	}

	var readyParts []string
	if svcTotal > 0 {
		readyParts = append(readyParts, fmt.Sprintf("**%d/%d** dịch vụ", svcReady, svcTotal))
	}
	if dkTotal > 0 {
		readyParts = append(readyParts, fmt.Sprintf("**%d/%d** Docker", dkReady, dkTotal))
	}
	if len(degraded) == 0 && len(readyParts) > 0 {
		sb.WriteString(fmt.Sprintf("> Trạng thái: Sẵn sàng (%s)\n", strings.Join(readyParts, " · ")))
	} else {
		if len(readyParts) > 0 {
			sb.WriteString(fmt.Sprintf("> Trạng thái: %s (%s)\n", strings.TrimSpace(statusLine), strings.Join(readyParts, " · ")))
		} else {
			sb.WriteString(fmt.Sprintf("> Trạng thái: %s\n", strings.TrimSpace(statusLine)))
		}
		if len(degraded) > 0 {
			sb.WriteString(fmt.Sprintf("> Cần kiểm tra: %s\n", strings.Join(degraded, ", ")))
		}
	}

	var links []string
	if u := strings.TrimSpace(tunnels["wavelink"]); u != "" {
		links = append(links, "- WaveLink: "+u)
	}
	if u := strings.TrimSpace(tunnels["memostack"]); u != "" {
		links = append(links, "- MemoStack: "+u)
	}
	if u := strings.TrimSpace(tunnels["nodepilot"]); u != "" {
		links = append(links, "- NodePilot: "+u)
	}
	if u := strings.TrimSpace(tunnels["9router"]); u != "" {
		links = append(links, "- 9Router: "+u)
	}
	if len(links) > 0 {
		sb.WriteString("\nTruy cập nhanh:\n")
		sb.WriteString(strings.Join(links, "\n"))
	}
	return textutil.LimitDiscordLinkEmbeds(strings.TrimRight(sb.String(), "\n"), 1)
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
