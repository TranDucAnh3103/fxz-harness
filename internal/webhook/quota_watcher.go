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

const (
	defaultQuotaAlertCooldown    = 4 * time.Hour
	quotaDigestStateKey          = "__digest__"
	quotaYellowRecoverThreshold  = 55.0
	quotaRedRecoverThreshold     = 25.0
	quotaSignificantDropDeltaPct = 10.0
	quotaResetBucketDuration     = 10 * time.Minute
)

// StartQuotaWatcher periodically checks 9Router provider quotas and alerts announceChannelID
// at most once every defaultQuotaAlertCooldown (4 hours), deduplicated per account.
func (s *Server) StartQuotaWatcher(ctx context.Context, interval time.Duration, routerBaseURL, routerEnvFile, announceChannelID string) {
	s.StartQuotaWatcherWithCooldown(ctx, interval, defaultQuotaAlertCooldown, routerBaseURL, routerEnvFile, announceChannelID)
}

// StartQuotaWatcherWithCooldown periodically checks 9Router provider quotas and enforces a minimum
// cooldown between Discord alerts to avoid duplicate/spammed notifications.
func (s *Server) StartQuotaWatcherWithCooldown(ctx context.Context, interval, cooldown time.Duration, routerBaseURL, routerEnvFile, announceChannelID string) {
	if s.store == nil || s.notifier == nil || strings.TrimSpace(announceChannelID) == "" {
		return
	}
	if interval <= 0 {
		interval = 300 * time.Second
	}
	if cooldown <= 0 {
		cooldown = defaultQuotaAlertCooldown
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
		s.pollQuotaOnce(ctx, nr, announceChannelID, cooldown, time.Now().UTC())

		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.stopFlusher:
				return
			case now := <-ticker.C:
				s.pollQuotaOnce(ctx, nr, announceChannelID, cooldown, now.UTC())
			}
		}
	}()
}

func (s *Server) pollQuotaOnce(ctx context.Context, nr *mcpeco.NineRouterClient, announceChannelID string, cooldown time.Duration, now time.Time) {
	pollCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	if cooldown <= 0 {
		cooldown = defaultQuotaAlertCooldown
	}
	now = now.UTC()

	if digest, ok, err := s.store.GetQuotaAlertState(pollCtx, quotaDigestStateKey); err == nil && ok && !digest.NotifiedAt.IsZero() {
		if now.Sub(digest.NotifiedAt) < cooldown {
			return
		}
	}

	items, err := nr.FetchAllQuotas(pollCtx)
	if err != nil {
		s.logger.Warn("9router quota check failed", "error", err)
		return
	}

	loc, _ := time.LoadLocation("Asia/Ho_Chi_Minh")
	if loc == nil {
		loc = time.FixedZone("ICT", 7*3600)
	}

	alerts, pendingStates, recoveredKeys := s.planQuotaAlerts(pollCtx, items, now)
	for _, key := range recoveredKeys {
		_ = s.store.ClearQuotaAlert(pollCtx, key)
	}
	if len(alerts) == 0 {
		return
	}

	embed := buildQuotaAlertEmbed(alerts, loc)
	if err := s.notifier.SendEmbedToChannel(pollCtx, announceChannelID, embed); err != nil {
		s.logger.Warn("send quota alert failed; keeping previous alert state for retry", "error", err)
		return
	}

	for _, st := range pendingStates {
		if err := s.store.SaveQuotaAlertState(pollCtx, st); err != nil {
			s.logger.Warn("save quota account alert state failed", "key", st.AlertKey, "error", err)
		}
	}
	if err := s.store.SaveQuotaAlertState(pollCtx, store.QuotaAlertState{
		AlertKey:     quotaDigestStateKey,
		Tier:         "digest",
		RemainingPct: float64(len(pendingStates)),
		ResetAt:      "",
		NotifiedAt:   now,
	}); err != nil {
		s.logger.Warn("save quota digest state failed", "error", err)
	}
}

func (s *Server) planQuotaAlerts(ctx context.Context, items []mcpeco.QuotaStatusItem, now time.Time) ([]mcpeco.QuotaStatusItem, []store.QuotaAlertState, []string) {
	type acctBucket struct {
		key       string
		allMinPct float64
		hasFinite bool
		lowItems  []mcpeco.QuotaStatusItem
		worstTier string
		lowMinPct float64
		lowReset  string
	}

	buckets := make(map[string]*acctBucket)
	var order []string
	for _, it := range items {
		key := quotaAccountStateKey(it)
		b, ok := buckets[key]
		if !ok {
			b = &acctBucket{key: key, allMinPct: 100, lowMinPct: 100}
			buckets[key] = b
			order = append(order, key)
		}
		if !it.Unlimited {
			if !b.hasFinite || it.RemainingPct < b.allMinPct {
				b.allMinPct = it.RemainingPct
				b.hasFinite = true
			}
		}
		if it.StatusTier == "yellow" || it.StatusTier == "red" {
			b.lowItems = append(b.lowItems, it)
			if len(b.lowItems) == 1 || it.RemainingPct < b.lowMinPct {
				b.lowMinPct = it.RemainingPct
				b.lowReset = normalizeQuotaResetBucket(it.ResetAt)
			}
			if it.StatusTier == "red" || b.worstTier == "" {
				b.worstTier = it.StatusTier
			}
		}
	}
	sort.Strings(order)

	var (
		alerts        []mcpeco.QuotaStatusItem
		pendingStates []store.QuotaAlertState
		recoveredKeys []string
	)
	for _, key := range order {
		b := buckets[key]
		prev, hasPrev, err := s.store.GetQuotaAlertState(ctx, key)
		if err != nil {
			continue
		}
		if len(b.lowItems) == 0 {
			// Hysteresis: clear alert state only once quota meaningfully recovers above 55%.
			if hasPrev && (!b.hasFinite || b.allMinPct >= quotaYellowRecoverThreshold) {
				recoveredKeys = append(recoveredKeys, key)
			}
			continue
		}

		// Hysteresis when stepping down from red to yellow: stay in red state until >= 25%.
		if hasPrev && prev.Tier == "red" && b.worstTier == "yellow" && b.lowMinPct < quotaRedRecoverThreshold {
			b.worstTier = "red"
		}

		if shouldNotifyQuotaAccount(prev, hasPrev, b.worstTier, b.lowMinPct, b.lowReset) {
			alerts = append(alerts, b.lowItems...)
			pendingStates = append(pendingStates, store.QuotaAlertState{
				AlertKey:     key,
				Tier:         b.worstTier,
				RemainingPct: b.lowMinPct,
				ResetAt:      b.lowReset,
				NotifiedAt:   now,
			})
		}
	}
	return alerts, pendingStates, recoveredKeys
}

func shouldNotifyQuotaAccount(prev store.QuotaAlertState, hasPrev bool, tier string, remainingPct float64, resetBucket string) bool {
	if !hasPrev {
		return true
	}
	if prev.Tier == "yellow" && tier == "red" {
		return true
	}
	if prev.ResetAt != resetBucket {
		return true
	}
	if tier == "red" {
		// Remind once per cooldown window (4h) while account remains critical.
		return true
	}
	if remainingPct <= prev.RemainingPct-quotaSignificantDropDeltaPct {
		return true
	}
	return false
}

func quotaAccountStateKey(it mcpeco.QuotaStatusItem) string {
	prov := strings.ToLower(strings.TrimSpace(it.Provider))
	handle := strings.ToLower(strings.TrimSpace(mcpeco.ShortAccountHandle(it.Account)))
	if handle != "" && handle != "default" {
		return fmt.Sprintf("acct:%s|%s", prov, handle)
	}
	if connID := strings.TrimSpace(it.ConnectionID); connID != "" {
		return fmt.Sprintf("conn:%s", connID)
	}
	return fmt.Sprintf("acct:%s|default", prov)
}

func normalizeQuotaResetBucket(resetAt string) string {
	s := strings.TrimSpace(resetAt)
	if s == "" {
		return ""
	}
	if ts, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return ts.UTC().Truncate(quotaResetBucketDuration).Format(time.RFC3339)
	}
	if ts, err := time.Parse(time.RFC3339, s); err == nil {
		return ts.UTC().Truncate(quotaResetBucketDuration).Format(time.RFC3339)
	}
	return s
}

type quotaPoolGroup struct {
	provider     string
	account      string
	statusTier   string
	remainingPct int
	resetDisp    string
	models       []string
}

type quotaAccountGroup struct {
	provider  string
	account   string
	worstTier string
	minPct    int
	pools     []*quotaPoolGroup
}

func groupQuotaAlertAccounts(alerts []mcpeco.QuotaStatusItem, loc *time.Location) ([]*quotaAccountGroup, bool) {
	pools, hasRed := groupQuotaAlertPools(alerts, loc)
	acctMap := make(map[string]*quotaAccountGroup)
	var accounts []*quotaAccountGroup

	for _, p := range pools {
		key := fmt.Sprintf("%s|%s", strings.ToLower(p.provider), strings.ToLower(p.account))
		ag, ok := acctMap[key]
		if !ok {
			ag = &quotaAccountGroup{
				provider:  p.provider,
				account:   p.account,
				worstTier: p.statusTier,
				minPct:    p.remainingPct,
			}
			acctMap[key] = ag
			accounts = append(accounts, ag)
		}
		if p.statusTier == "red" {
			ag.worstTier = "red"
		}
		if p.remainingPct < ag.minPct {
			ag.minPct = p.remainingPct
		}
		ag.pools = append(ag.pools, p)
	}

	sort.Slice(accounts, func(i, j int) bool {
		ri := accounts[i].worstTier == "red"
		rj := accounts[j].worstTier == "red"
		if ri != rj {
			return ri
		}
		if accounts[i].minPct != accounts[j].minPct {
			return accounts[i].minPct < accounts[j].minPct
		}
		if accounts[i].provider != accounts[j].provider {
			return accounts[i].provider < accounts[j].provider
		}
		return accounts[i].account < accounts[j].account
	})
	return accounts, hasRed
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
	accounts, hasRed := groupQuotaAlertAccounts(alerts, loc)
	color := embedColorAmber
	title := "⚠️ Quota 9Router mức thấp"
	if hasRed {
		color = embedColorRed
		title = "🔴 Quota 9Router sắp cạn"
	}

	var desc strings.Builder
	for idx, ag := range accounts {
		acctLabel := fmt.Sprintf("**%s**", ag.provider)
		if ag.account != "" && ag.account != "default" {
			acctLabel = fmt.Sprintf("**%s** · %s", ag.account, ag.provider)
		}
		desc.WriteString(acctLabel + "\n")
		for _, g := range ag.pools {
			badge := "🟡"
			if g.statusTier == "red" {
				badge = "🔴"
			}
			resetPart := ""
			if strings.TrimSpace(g.resetDisp) != "" {
				resetPart = fmt.Sprintf(" · Reset `%s`", g.resetDisp)
			}
			if len(g.models) == 1 {
				desc.WriteString(fmt.Sprintf("%s **%d%%** · %s%s\n",
					badge, g.remainingPct, mcpeco.HumanizeQuotaModelName(g.models[0]), resetPart))
			} else {
				summary := mcpeco.SummarizeQuotaModels(g.models, 4)
				desc.WriteString(fmt.Sprintf("%s **%d%%** · %d model chính%s\n-# %s\n",
					badge, g.remainingPct, len(g.models), resetPart, summary))
			}
		}
		if idx < len(accounts)-1 {
			desc.WriteString("\n")
		}
	}

	var previewParts []string
	for i, ag := range accounts {
		if i >= 2 {
			break
		}
		label := ag.provider
		if ag.account != "" && ag.account != "default" {
			label = ag.account
		}
		previewParts = append(previewParts, fmt.Sprintf("%s %d%%", label, ag.minPct))
	}
	preview := title
	if len(previewParts) > 0 {
		extra := ""
		if len(accounts) > 2 {
			extra = fmt.Sprintf(", +%d khác", len(accounts)-2)
		}
		preview = fmt.Sprintf("%s: %s%s", title, strings.Join(previewParts, ", "), extra)
	}

	return DiscordEmbed{
		Title:               title,
		Description:         strings.TrimSpace(desc.String()),
		Color:               color,
		Footer:              &DiscordEmbedFooter{Text: "Cập nhật tối đa 4 giờ/lần · Bấm nút bên dưới để xem chi tiết"},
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
	accounts, hasRed := groupQuotaAlertAccounts(alerts, loc)

	var sb strings.Builder
	if hasRed {
		sb.WriteString("### 🔴 Quota 9Router sắp cạn\n\n")
	} else {
		sb.WriteString("### ⚠️ Quota 9Router mức thấp\n\n")
	}

	for idx, ag := range accounts {
		acctPart := fmt.Sprintf("**%s**", ag.provider)
		if ag.account != "" && ag.account != "default" {
			acctPart = fmt.Sprintf("**%s** · %s", ag.account, ag.provider)
		}
		if len(ag.pools) == 1 {
			g := ag.pools[0]
			statusText := "Mức thấp"
			if g.statusTier == "red" {
				statusText = "Sắp hết"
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
		} else {
			sb.WriteString(acctPart + "\n")
			for _, g := range ag.pools {
				statusText := "Mức thấp"
				if g.statusTier == "red" {
					statusText = "Sắp hết"
				}
				resetPart := ""
				if strings.TrimSpace(g.resetDisp) != "" {
					resetPart = fmt.Sprintf(" · Reset `%s`", g.resetDisp)
				}
				if len(g.models) == 1 {
					sb.WriteString(fmt.Sprintf("- **%d%%** (%s) · %s%s\n",
						g.remainingPct, statusText, mcpeco.HumanizeQuotaModelName(g.models[0]), resetPart))
				} else {
					summary := mcpeco.SummarizeQuotaModels(g.models, 5)
					sb.WriteString(fmt.Sprintf("- **%d%%** (%s) · %d model chính%s\n  -# %s\n",
						g.remainingPct, statusText, len(g.models), resetPart, summary))
				}
			}
		}
		if idx < len(accounts)-1 {
			sb.WriteString("\n")
		}
	}

	sb.WriteString("\n-# Gõ `/quota` để xem chi tiết toàn bộ tài khoản (tối đa 4 giờ/lần)")
	return sb.String()
}

func formatResetICT(resetAt string, loc *time.Location) string {
	if ts, err := time.Parse(time.RFC3339, resetAt); err == nil {
		return ts.In(loc).Format("15:04 02/01")
	}
	return resetAt
}
