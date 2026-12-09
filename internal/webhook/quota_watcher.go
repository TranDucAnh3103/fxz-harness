package webhook

import (
	"context"
	"fmt"
	"math"
	"sort"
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

func formatQuotaAlertMessage(alerts []mcpeco.QuotaStatusItem, loc *time.Location, _ store.OutputStylePrefs) string {
	if loc == nil {
		loc = time.FixedZone("ICT", 7*3600)
	}
	type quotaPoolGroup struct {
		provider     string
		statusTier   string
		remainingPct int
		resetDisp    string
		models       []string
	}
	groupsByKey := make(map[string]*quotaPoolGroup)
	var groups []*quotaPoolGroup
	hasRed := false

	for _, a := range alerts {
		prov := mcpeco.FormatProviderLabel(a.Provider)
		tier := strings.ToLower(strings.TrimSpace(a.StatusTier))
		if tier == "red" {
			hasRed = true
		}
		pct := int(math.Round(a.RemainingPct))
		resetDisp := formatResetICT(a.ResetAt, loc)
		key := fmt.Sprintf("%s|%s|%d|%s", strings.ToLower(prov), tier, pct, resetDisp)
		g, ok := groupsByKey[key]
		if !ok {
			g = &quotaPoolGroup{
				provider:     prov,
				statusTier:   tier,
				remainingPct: pct,
				resetDisp:    resetDisp,
			}
			groupsByKey[key] = g
			groups = append(groups, g)
		}
		g.models = append(g.models, strings.TrimSpace(a.ModelID))
	}

	sort.Slice(groups, func(i, j int) bool {
		ri := groups[i].statusTier == "red"
		rj := groups[j].statusTier == "red"
		if ri != rj {
			return ri
		}
		if groups[i].remainingPct != groups[j].remainingPct {
			return groups[i].remainingPct < groups[j].remainingPct
		}
		if groups[i].provider != groups[j].provider {
			return groups[i].provider < groups[j].provider
		}
		return groups[i].resetDisp < groups[j].resetDisp
	})

	var sb strings.Builder
	if hasRed {
		sb.WriteString("🔴 **Cảnh báo Quota 9Router (sắp cạn)**\n\n")
	} else {
		sb.WriteString("⚠️ **Cảnh báo Quota 9Router**\n\n")
	}

	for idx, g := range groups {
		statusText := "Mức thấp"
		if g.statusTier == "red" {
			statusText = "Sắp hết"
		}
		resetPart := ""
		if strings.TrimSpace(g.resetDisp) != "" {
			resetPart = fmt.Sprintf(" · Reset **%s**", g.resetDisp)
		}
		if len(g.models) == 1 {
			sb.WriteString(fmt.Sprintf("> **%s** · %s — Còn **%d%%** (%s)%s\n",
				g.provider, mcpeco.HumanizeQuotaModelName(g.models[0]), g.remainingPct, statusText, resetPart))
		} else {
			summary := mcpeco.SummarizeQuotaModels(g.models, 6)
			sb.WriteString(fmt.Sprintf("> **%s** — Còn **%d%%** (%s)%s\n",
				g.provider, g.remainingPct, statusText, resetPart))
			sb.WriteString(fmt.Sprintf("> Nhóm %d model dùng chung: %s\n", len(g.models), summary))
		}
		if idx < len(groups)-1 {
			sb.WriteString("\n")
		}
	}

	sb.WriteString("\nGõ `/quota` để xem chi tiết toàn bộ tài khoản.")
	return sb.String()
}

func formatResetICT(resetAt string, loc *time.Location) string {
	if ts, err := time.Parse(time.RFC3339, resetAt); err == nil {
		return ts.In(loc).Format("15:04 02/01")
	}
	return resetAt
}
