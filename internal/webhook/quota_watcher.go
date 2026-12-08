package webhook

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpeco"
	"github.com/tranducanh3103/harness-agent/internal/store"
)

// StartQuotaWatcher periodically checks 9Router provider quotas and alerts announceChannelID on yellow/red thresholds.
func (s *Server) StartQuotaWatcher(ctx context.Context, interval time.Duration, routerBaseURL, routerEnvFile, announceChannelID string) {
	if s.store == nil || s.notifier == nil || strings.TrimSpace(announceChannelID) == "" {
		return
	}
	if interval <= 0 {
		interval = 300 * time.Second
	}
	nr := mcpeco.NewNineRouterClient(routerBaseURL, routerEnvFile)

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		select {
		case <-ctx.Done():
			return
		case <-s.stopFlusher:
			return
		case <-time.After(40 * time.Second):
		}
		s.pollQuotaOnce(ctx, nr, announceChannelID)

		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.stopFlusher:
				return
			case <-ticker.C:
				s.pollQuotaOnce(ctx, nr, announceChannelID)
			}
		}
	}()
}

func (s *Server) pollQuotaOnce(ctx context.Context, nr *mcpeco.NineRouterClient, announceChannelID string) {
	pollCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	items, err := nr.FetchAllQuotas(pollCtx)
	if err != nil {
		s.logger.Warn("9router quota check failed", "error", err)
		return
	}

	loc, _ := time.LoadLocation("Asia/Ho_Chi_Minh")
	if loc == nil {
		loc = time.FixedZone("ICT", 7*3600)
	}

	var alerts []mcpeco.QuotaStatusItem
	for _, it := range items {
		key := fmt.Sprintf("%s:%s", it.ConnectionID, it.ModelID)
		if it.StatusTier == "ok" {
			_ = s.store.ClearQuotaAlert(pollCtx, key)
			continue
		}
		shouldSend, err := s.store.ShouldSendQuotaAlert(pollCtx, key, it.StatusTier, it.ResetAt, it.RemainingPct)
		if err != nil || !shouldSend {
			continue
		}
		alerts = append(alerts, it)
	}
	if len(alerts) == 0 {
		return
	}

	prefs := s.store.GetOutputStylePrefs(pollCtx)
	msg := formatQuotaAlertMessage(alerts, loc, prefs)
	if err := s.notifier.SendToChannel(pollCtx, announceChannelID, msg); err != nil {
		s.logger.Warn("send quota alert failed; clearing alert state for retry", "error", err)
		for _, it := range alerts {
			key := fmt.Sprintf("%s:%s", it.ConnectionID, it.ModelID)
			_ = s.store.ClearQuotaAlert(pollCtx, key)
		}
	}
}

func formatQuotaAlertMessage(alerts []mcpeco.QuotaStatusItem, loc *time.Location, prefs store.OutputStylePrefs) string {
	if loc == nil {
		loc = time.FixedZone("ICT", 7*3600)
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("**[FXZ harness] Cảnh báo Quota 9Router (%d model chạm ngưỡng)**\n", len(alerts)))
	if prefs.NoTables {
		for _, a := range alerts {
			lvl := "[WARN]"
			if a.StatusTier == "red" {
				lvl = "[CRIT]"
			}
			resetDisp := formatResetICT(a.ResetAt, loc)
			sb.WriteString(fmt.Sprintf("- `%s` `%s` / `%s` — Còn lại: `%.0f%%` | Reset: `%s` (ICT)\n",
				lvl, strings.TrimSpace(a.Provider), strings.TrimSpace(a.ModelID), a.RemainingPct, resetDisp))
		}
	} else {
		sb.WriteString("```text\n")
		sb.WriteString("Mức    | Provider    | Model                     | Còn lại | Reset (ICT)\n")
		sb.WriteString("-------+-------------+---------------------------+---------+----------------\n")
		for _, a := range alerts {
			lvl := "[WARN]"
			if a.StatusTier == "red" {
				lvl = "[CRIT]"
			}
			resetDisp := formatResetICT(a.ResetAt, loc)
			sb.WriteString(fmt.Sprintf("%-6s | %-11s | %-25s | %6.0f%% | %s\n",
				lvl, trimRunes(a.Provider, 11), trimRunes(a.ModelID, 25), a.RemainingPct, resetDisp))
		}
		sb.WriteString("```\n")
	}
	sb.WriteString("Gõ `/quota` để xem chi tiết toàn bộ model hoặc thêm tài khoản/provider trên 9Router.")
	return sb.String()
}

func formatResetICT(resetAt string, loc *time.Location) string {
	if ts, err := time.Parse(time.RFC3339, resetAt); err == nil {
		return ts.In(loc).Format("15:04 02/01")
	}
	return resetAt
}
