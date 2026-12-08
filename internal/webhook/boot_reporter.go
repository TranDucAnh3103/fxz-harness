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

// StartBootReporter checks Linux /proc/sys/kernel/random/boot_id once after startup;
// if unseen in boot_events, records the VPS boot state and notifies bootChannelID.
func (s *Server) StartBootReporter(ctx context.Context, bootChannelID string) {
	if s.store == nil || s.notifier == nil || strings.TrimSpace(bootChannelID) == "" {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		select {
		case <-ctx.Done():
			return
		case <-s.stopFlusher:
			return
		case <-time.After(22 * time.Second):
		}
		s.checkAndReportBootOnce(ctx, bootChannelID)
	}()
}

func (s *Server) checkAndReportBootOnce(ctx context.Context, bootChannelID string) {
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
	units := []string{"9router", "picoclaw", "webhook-bridge", "mysql", "docker", "hscc-api", "cloudflared-homeserver"}
	var svcPairs []string
	var downList []string
	for _, u := range units {
		st := quickSystemctlState(ctx, u)
		svcPairs = append(svcPairs, fmt.Sprintf("%s=%s", u, st))
		if st != "active" {
			downList = append(downList, fmt.Sprintf("%s(%s)", u, st))
		}
	}

	tunnels := mcpeco.ReadAllTunnelURLs()
	tunnelsBytes, _ := json.Marshal(tunnels)
	errSummary := strings.Join(downList, ", ")

	inserted, rowID, err := s.store.TryRecordBootEvent(ctx, store.BootEvent{
		BootID:          bootID,
		BootedAt:        time.Now().In(loc).Format("2006-01-02 15:04:05 ICT"),
		UptimeSec:       uptimeSec,
		ServicesSummary: strings.Join(svcPairs, ", "),
		TunnelsJSON:     string(tunnelsBytes),
		ErrorsSummary:   errSummary,
	})
	if err != nil || !inserted {
		return
	}

	statusLine := "[OK] Toàn bộ dịch vụ và Cloudflare Tunnel đã sẵn sàng."
	if len(downList) > 0 {
		statusLine = fmt.Sprintf("[WARN] Có %d dịch vụ chưa chạy: %s (có thể mở khóa PIN Root bằng /np-unlock rồi nhắn khởi động ngay tại kênh này).", len(downList), errSummary)
	}

	prefs := s.store.GetOutputStylePrefs(ctx)
	msg := formatBootReportMessage(rowID, time.Now().In(loc).Format("2006-01-02 15:04:05 ICT"), uptimeSec, statusLine, tunnels, svcPairs, prefs)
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
	routerLine := ""
	routerRow := ""
	if r := strings.TrimSpace(tunnels["9router"]); r != "" {
		routerLine = "\n- 9Router URL: " + r
		routerRow = "\n9Router URL      | " + r
	}
	if prefs.NoTables {
		return textutil.LimitDiscordLinkEmbeds(fmt.Sprintf(
			"**[FXZ harness] Báo cáo Khởi động `homeserver310306` (`boot #%d`)**\n"+
				"- Thời điểm phát hiện: `%s` | Uptime: `%ds`\n"+
				"- Trạng thái: %s\n"+
				"- WaveLink URL: %s\n"+
				"- MemoStack URL: %s\n"+
				"- NodePilot URL: %s%s\n"+
				"- Services: `%s`",
			rowID,
			detectedAt,
			uptimeSec,
			statusLine,
			tunnels["wavelink"],
			tunnels["memostack"],
			tunnels["nodepilot"],
			routerLine,
			strings.Join(svcPairs, " | "),
		), 1)
	}
	return textutil.LimitDiscordLinkEmbeds(fmt.Sprintf(
		"**[FXZ harness] Báo cáo Khởi động `homeserver310306` (`boot #%d`)**\n"+
			"- Thời điểm phát hiện: `%s` | Uptime: `%ds`\n"+
			"- Trạng thái: %s\n"+
			"```text\n"+
			"Dịch vụ / Tunnel | Giá trị\n"+
			"-----------------+----------------------------------------------------------\n"+
			"WaveLink URL     | %s\n"+
			"MemoStack URL    | %s\n"+
			"NodePilot URL    | %s%s\n"+
			"Services         | %s\n"+
			"```",
		rowID,
		detectedAt,
		uptimeSec,
		statusLine,
		tunnels["wavelink"],
		tunnels["memostack"],
		tunnels["nodepilot"],
		routerRow,
		trimRunes(strings.Join(svcPairs, " | "), 56),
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
