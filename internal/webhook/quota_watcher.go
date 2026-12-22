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

	embed := buildQuotaAlertEmbed(alerts, loc)
	if err := s.notifier.SendEmbedToChannel(pollCtx, announceChannelID, embed); err != nil {
		s.logger.Warn("send quota alert failed; clearing alert state for retry", "error", err)
		for _, it := range alerts {
			key := fmt.Sprintf("%s:%s", it.ConnectionID, it.ModelID)
			_ = s.store.ClearQuotaAlert(pollCtx, key)
		}
	}
}

type quotaPoolGroup struct {
	provider     string
	account      string
	statusTier   string
	remainingPct int
	resetDisp    string
	models       []string
}

func groupQuotaAlertPools(alerts []mcpeco.QuotaStatusItem, loc *time.Location) ([]*quotaPoolGroup, bool) {
	if loc == nil {
		loc = time.FixedZone("ICT", 7*3600)
	}
	groupsByKey := make(map[string]*quotaPoolGroup)
	var groups []*quotaPoolGroup
	hasRed := false

	for _, a := range alerts {
		prov := mcpeco.FormatProviderLabel(a.Provider)
		handle := mcpeco.ShortAccountHandle(a.Account)
		tier := strings.ToLower(strings.TrimSpace(a.StatusTier))
		if tier == "red" {
			hasRed = true
		}
		pct := int(math.Round(a.RemainingPct))
		resetDisp := formatResetICT(a.ResetAt, loc)
		key := fmt.Sprintf("%s|%s|%s|%d|%s", strings.ToLower(prov), strings.ToLower(handle), tier, pct, resetDisp)
		g, ok := groupsByKey[key]
		if !ok {
			g = &quotaPoolGroup{
				provider:     prov,
				account:      handle,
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
		return groups[i].account < groups[j].account
	})
	return groups, hasRed
}

func buildQuotaAlertEmbed(alerts []mcpeco.QuotaStatusItem, loc *time.Location) DiscordEmbed {
	groups, hasRed := groupQuotaAlertPools(alerts, loc)
	color := embedColorAmber
	title := "⚠️ Quota 9Router mức thấp"
	if hasRed {
		color = embedColorRed
		title = "🔴 Quota 9Router sắp cạn"
	}

	var desc strings.Builder
	for idx, g := range groups {
		badge := "🟡"
		if g.statusTier == "red" {
			badge = "🔴"
		}
		acctLabel := g.provider
		if g.account != "" && g.account != "default" {
			acctLabel = fmt.Sprintf("**%s** · %s", g.account, g.provider)
		} else {
			acctLabel = fmt.Sprintf("**%s**", g.provider)
		}
		resetPart := ""
		if strings.TrimSpace(g.resetDisp) != "" {
			resetPart = fmt.Sprintf(" · Reset `%s`", g.resetDisp)
		}
		if len(g.models) == 1 {
			desc.WriteString(fmt.Sprintf("%s\n%s **%d%%** · %s%s\n",
				acctLabel, badge, g.remainingPct, mcpeco.HumanizeQuotaModelName(g.models[0]), resetPart))
		} else {
			summary := mcpeco.SummarizeQuotaModels(g.models, 4)
			desc.WriteString(fmt.Sprintf("%s\n%s **%d%%** · %d model chính%s\n-# %s\n",
				acctLabel, badge, g.remainingPct, len(g.models), resetPart, summary))
		}
		if idx < len(groups)-1 {
			desc.WriteString("\n")
		}
	}

	var previewParts []string
	for i, g := range groups {
		if i >= 2 {
			break
		}
		label := g.provider
		if g.account != "" && g.account != "default" {
			label = g.account
		}
		previewParts = append(previewParts, fmt.Sprintf("%s %d%%", label, g.remainingPct))
	}
	preview := title
	if len(previewParts) > 0 {
		extra := ""
		if len(groups) > 2 {
			extra = fmt.Sprintf(", +%d khác", len(groups)-2)
		}
		preview = fmt.Sprintf("%s: %s%s", title, strings.Join(previewParts, ", "), extra)
	}

	return DiscordEmbed{
		Title:               title,
		Description:         strings.TrimSpace(desc.String()),
		Color:               color,
		Footer:              &DiscordEmbedFooter{Text: "Bấm nút bên dưới để xem chi tiết toàn bộ tài khoản"},
		NotificationPreview: preview,
		Components: []DiscordActionRow{
			makeActionRow(
				makeCustomButton("Xem toàn bộ hạn mức", "ui:go:quota", discordButtonPrimary),
				makeCustomButton("Thêm tài khoản AI", "ui:go:router-oauth", discordButtonSecondary),
				makeLinkButton("Mở bảng 9Router", mcpeco.NineRouterPublicURL),
			),
		},
	}
}

func formatQuotaAlertMessage(alerts []mcpeco.QuotaStatusItem, loc *time.Location, _ store.OutputStylePrefs) string {
	groups, hasRed := groupQuotaAlertPools(alerts, loc)

	var sb strings.Builder
	if hasRed {
		sb.WriteString("### 🔴 Quota 9Router sắp cạn\n\n")
	} else {
		sb.WriteString("### ⚠️ Quota 9Router mức thấp\n\n")
	}

	for idx, g := range groups {
		statusText := "Mức thấp"
		if g.statusTier == "red" {
			statusText = "Sắp hết"
		}
		acctPart := g.provider
		if g.account != "" && g.account != "default" {
			acctPart = fmt.Sprintf("**%s** · %s", g.account, g.provider)
		} else {
			acctPart = fmt.Sprintf("**%s**", g.provider)
		}
		resetPart := ""
		if strings.TrimSpace(g.resetDisp) != "" {
			resetPart = fmt.Sprintf(" · Reset `%s`", g.resetDisp)
		}
		if len(g.models) == 1 {
			sb.WriteString(fmt.Sprintf("%s — **%d%%** (%s) · %s%s\n",
				acctPart, g.remainingPct, statusText, mcpeco.HumanizeQuotaModelName(g.models[0]), resetPart))
		} else {
			summary := mcpeco.SummarizeQuotaModels(g.models, 5)
			sb.WriteString(fmt.Sprintf("%s — **%d%%** (%s) · %d model chính%s\n-# %s\n",
				acctPart, g.remainingPct, statusText, len(g.models), resetPart, summary))
		}
		if idx < len(groups)-1 {
			sb.WriteString("\n")
		}
	}

	sb.WriteString("\n-# Gõ `/quota` để xem chi tiết toàn bộ tài khoản")
	return sb.String()
}

func formatResetICT(resetAt string, loc *time.Location) string {
	if ts, err := time.Parse(time.RFC3339, resetAt); err == nil {
		return ts.In(loc).Format("15:04 02/01")
	}
	return resetAt
}
