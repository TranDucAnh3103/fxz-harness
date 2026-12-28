package webhook

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpservers/gitsys"
)

const (
	healthRAMWarnMiB       = 300
	healthDiskWarnPct      = 85.0
	cloudreveDiskWarnPct   = 80.0
	cloudreveDiskCritPct   = 90.0
	cloudreveUploadsDirEnv = "CLOUDREVE_UPLOADS_DIR"
	healthRepeatAlertWait  = 60 * time.Minute
	artifactMaxAge         = 24 * time.Hour
)

// StartHealthWatcher runs a 0-token Go vitals monitor (replacing the 30-min LLM heartbeat)
// and alerts Discord only on degradation or recovery.
func (s *Server) StartHealthWatcher(ctx context.Context, interval time.Duration, alertChannelID string) {
	if s.notifier == nil || strings.TrimSpace(alertChannelID) == "" {
		return
	}
	if interval <= 0 {
		interval = 2 * time.Minute
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		select {
		case <-ctx.Done():
			return
		case <-s.stopFlusher:
			return
		case <-time.After(30 * time.Second):
		}

		var wasDegraded bool
		var lastAlertSig string
		var lastAlertAt time.Time

		checkOnce := func() {
			checkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()

			vitals, err := gitsys.ReadSystemVitals(checkCtx, true, false)
			if err != nil {
				s.logger.Warn("health watcher vitals read failed", "error", err)
				return
			}
			issues := evaluateHealthIssues(vitals)
			issues = append(issues, evaluateCloudreveHealth(checkCtx, s.vault)...)
			if len(issues) == 0 {
				if wasDegraded {
					wasDegraded = false
					lastAlertSig = ""
					embed := buildHealthRecoveryEmbed(vitals)
					if sendErr := s.notifier.SendEmbedToChannel(checkCtx, alertChannelID, embed); sendErr != nil {
						s.logger.Warn("health recovery alert failed", "error", sendErr)
					}
				}
				return
			}

			sig := strings.Join(issues, ";")
			if !wasDegraded || sig != lastAlertSig || time.Since(lastAlertAt) >= healthRepeatAlertWait {
				wasDegraded = true
				lastAlertSig = sig
				lastAlertAt = time.Now()
				embed := buildHealthAlertEmbed(vitals, issues)
				if sendErr := s.notifier.SendEmbedToChannel(checkCtx, alertChannelID, embed); sendErr != nil {
					s.logger.Warn("health alert send failed", "error", sendErr)
				}
			}
		}

		checkOnce()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.stopFlusher:
				return
			case <-ticker.C:
				checkOnce()
			}
		}
	}()
}

func healthVitalsFields(v gitsys.SystemVitals) []DiscordEmbedField {
	ramUsed := v.RAMUsedMiB
	if ramUsed == 0 && v.RAMTotalMiB >= v.RAMAvailMiB {
		ramUsed = v.RAMTotalMiB - v.RAMAvailMiB
	}
	ramPct := v.RAMUsedPct
	if ramPct == 0 && v.RAMTotalMiB > 0 {
		ramPct = float64(ramUsed) * 100.0 / float64(v.RAMTotalMiB)
	}
	diskVal := fmt.Sprintf("%.1f%%", v.DiskUsedPct)
	if v.DiskTotalGiB > 0 {
		diskVal = fmt.Sprintf("%.1f / %.1f GiB (%.1f%%)", v.DiskUsedGiB, v.DiskTotalGiB, v.DiskUsedPct)
	}
	return []DiscordEmbedField{
		{Name: "CPU", Value: fmt.Sprintf("**%.1f%%**", v.CPUUsedPct), Inline: true},
		{Name: "RAM", Value: fmt.Sprintf("**%d / %d MiB** (%.1f%%)", ramUsed, v.RAMTotalMiB, ramPct), Inline: true},
		{Name: "Disk", Value: diskVal, Inline: true},
	}
}

func buildHealthRecoveryEmbed(v gitsys.SystemVitals) DiscordEmbed {
	ramUsed := v.RAMUsedMiB
	if ramUsed == 0 && v.RAMTotalMiB >= v.RAMAvailMiB {
		ramUsed = v.RAMTotalMiB - v.RAMAvailMiB
	}
	ramPct := v.RAMUsedPct
	if ramPct == 0 && v.RAMTotalMiB > 0 {
		ramPct = float64(ramUsed) * 100.0 / float64(v.RAMTotalMiB)
	}
	return DiscordEmbed{
		Title:               fmt.Sprintf("✅ Hệ thống đã ổn định · %s", v.Hostname),
		Description:         "Tất cả tài nguyên và dịch vụ lõi đều đang hoạt động bình thường.",
		Color:               embedColorGreen,
		Fields:              healthVitalsFields(v),
		NotificationPreview: fmt.Sprintf("✅ Hệ thống ổn định · %s (CPU %.0f%% · RAM %.0f%% · Disk %.0f%%)", v.Hostname, v.CPUUsedPct, ramPct, v.DiskUsedPct),
		Components: []DiscordActionRow{
			makeActionRow(
				makeCustomButton("Kiểm tra máy chủ", "ui:go:check-server", discordButtonSecondary),
				makeLinkButton("Mở NodePilot", "https://nodepilot.stephen.id.vn"),
			),
		},
	}
}

func buildHealthAlertEmbed(v gitsys.SystemVitals, issues []string) DiscordEmbed {
	var desc strings.Builder
	var previewParts []string
	for idx, iss := range issues {
		desc.WriteString("• " + iss + "\n")
		if idx < 2 {
			previewParts = append(previewParts, cleanNotificationPreview(iss, 60))
		}
	}
	preview := fmt.Sprintf("⚠️ Cảnh báo hệ thống · %s", v.Hostname)
	if len(previewParts) > 0 {
		extra := ""
		if len(issues) > 2 {
			extra = fmt.Sprintf(" (+%d)", len(issues)-2)
		}
		preview = fmt.Sprintf("⚠️ Cảnh báo %s: %s%s", v.Hostname, strings.Join(previewParts, " · "), extra)
	}
	return DiscordEmbed{
		Title:               fmt.Sprintf("⚠️ Cảnh báo hệ thống · %s", v.Hostname),
		Description:         strings.TrimSpace(desc.String()),
		Color:               embedColorAmber,
		Fields:              healthVitalsFields(v),
		NotificationPreview: preview,
		Components: []DiscordActionRow{
			makeActionRow(
				makeCustomButton("Kiểm tra máy chủ", "ui:go:check-server", discordButtonPrimary),
				makeCustomButton("Xem dịch vụ", "ui:go:services", discordButtonSecondary),
				makeCustomButton("Xem Docker", "ui:go:docker", discordButtonSecondary),
				makeLinkButton("Mở NodePilot", "https://nodepilot.stephen.id.vn"),
			),
		},
	}
}
func formatHealthVitalsLine(v gitsys.SystemVitals) string {
	ramUsed := v.RAMUsedMiB
	if ramUsed == 0 && v.RAMTotalMiB >= v.RAMAvailMiB {
		ramUsed = v.RAMTotalMiB - v.RAMAvailMiB
	}
	ramPct := v.RAMUsedPct
	if ramPct == 0 && v.RAMTotalMiB > 0 {
		ramPct = float64(ramUsed) * 100.0 / float64(v.RAMTotalMiB)
	}
	diskPart := fmt.Sprintf("**%.1f%%**", v.DiskUsedPct)
	if v.DiskTotalGiB > 0 {
		diskPart = fmt.Sprintf("**%.1f / %.1f GiB (%.1f%%)**", v.DiskUsedGiB, v.DiskTotalGiB, v.DiskUsedPct)
	}
	return fmt.Sprintf("CPU **%.1f%%** · RAM **%d / %d MiB (%.1f%%)** · Disk %s",
		v.CPUUsedPct, ramUsed, v.RAMTotalMiB, ramPct, diskPart)
}

func formatHealthRecoveryMessage(v gitsys.SystemVitals) string {
	return fmt.Sprintf("✅ **Hệ thống đã ổn định trở lại** (`%s`)\n> %s",
		v.Hostname, formatHealthVitalsLine(v))
}

func formatHealthAlertMessage(v gitsys.SystemVitals, issues []string) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("⚠️ **Cảnh báo hệ thống** (`%s`)\n", v.Hostname))
	for _, iss := range issues {
		sb.WriteString("> - " + iss + "\n")
	}
	sb.WriteString("> - " + formatHealthVitalsLine(v))
	return sb.String()
}

func evaluateHealthIssues(v gitsys.SystemVitals) []string {
	var issues []string
	if v.RAMTotalMiB > 0 && v.RAMAvailMiB < healthRAMWarnMiB {
		issues = append(issues, fmt.Sprintf("RAM trống thấp: **%d MiB** (ngưỡng %d MiB)", v.RAMAvailMiB, healthRAMWarnMiB))
	}
	if v.DiskUsedPct > healthDiskWarnPct {
		issues = append(issues, fmt.Sprintf("Disk gần đầy: **%.1f%%** (ngưỡng %.0f%%)", v.DiskUsedPct, healthDiskWarnPct))
	}
	if len(v.SystemdServices) > 0 {
		units := make([]string, 0, len(v.SystemdServices))
		for u := range v.SystemdServices {
			units = append(units, u)
		}
		sort.Strings(units)
		for _, u := range units {
			st := strings.TrimSpace(v.SystemdServices[u])
			if st != "active" {
				issues = append(issues, fmt.Sprintf("Dịch vụ `%s` đang `%s`", u, st))
			}
		}
	}
	return issues
}

func evaluateCloudreveDiskIssue(usedPct float64, usedBytes, totalBytes uint64) string {
	if totalBytes == 0 {
		return ""
	}
	usedGiB := float64(usedBytes) / (1024 * 1024 * 1024)
	totalGiB := float64(totalBytes) / (1024 * 1024 * 1024)
	if usedPct >= cloudreveDiskCritPct {
		return fmt.Sprintf("Cloudreve sắp đầy nghiêm trọng: **%.1f / %.1f GiB (%.1f%%)** (ngưỡng %.0f%% — cần mở rộng loopback image)", usedGiB, totalGiB, usedPct, cloudreveDiskCritPct)
	}
	if usedPct >= cloudreveDiskWarnPct {
		return fmt.Sprintf("Cloudreve dùng cao: **%.1f / %.1f GiB (%.1f%%)** (ngưỡng %.0f%%)", usedGiB, totalGiB, usedPct, cloudreveDiskWarnPct)
	}
	return ""
}

func evaluateCloudreveHealth(_ context.Context, _ any) []string {
	dir := strings.TrimSpace(os.Getenv(cloudreveUploadsDirEnv))
	if dir == "" {
		dir = "/srv/cloudreve/uploads"
	}
	if used, total, pct, ok := readPathUsagePct(dir); ok {
		if msg := evaluateCloudreveDiskIssue(pct, used, total); msg != "" {
			return []string{msg}
		}
	}
	return nil
}

// StartMaintenanceLoop periodically truncates the SQLite WAL and prunes stale MCP artifact files.
func (s *Server) StartMaintenanceLoop(ctx context.Context, interval time.Duration, artifactsDir string) {
	if interval <= 0 {
		interval = 30 * time.Minute
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		runOnce := func() {
			if s.store != nil {
				mCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				if err := s.store.CheckpointWAL(mCtx); err != nil {
					s.logger.Warn("sqlite wal checkpoint failed", "error", err)
				}
				cancel()
			}
			if dir := strings.TrimSpace(artifactsDir); dir != "" {
				if removed := pruneOldArtifacts(dir, artifactMaxAge); removed > 0 {
					s.logger.Info("pruned stale mcp artifacts", "dir", dir, "removed", removed)
				}
			}
		}

		// Initial maintenance shortly after startup.
		select {
		case <-ctx.Done():
			return
		case <-s.stopFlusher:
			return
		case <-time.After(2 * time.Minute):
			runOnce()
		}

		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.stopFlusher:
				return
			case <-ticker.C:
				runOnce()
			}
		}
	}()
}

func pruneOldArtifacts(dir string, maxAge time.Duration) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	cutoff := time.Now().Add(-maxAge)
	removed := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			if os.Remove(filepath.Join(dir, e.Name())) == nil {
				removed++
			}
		}
	}
	return removed
}
