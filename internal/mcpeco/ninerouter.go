package mcpeco

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/cookiejar"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/pkg/httputil"
)

// QuotaStatusItem represents a model quota line from a 9Router provider connection.
type QuotaStatusItem struct {
	ConnectionID string  `json:"connection_id"`
	Provider     string  `json:"provider"`
	Account      string  `json:"account"`
	ModelID      string  `json:"model_id"`
	DisplayName  string  `json:"display_name"`
	RemainingPct float64 `json:"remaining_pct"`
	Used         float64 `json:"used"`
	Total        float64 `json:"total"`
	Unlimited    bool    `json:"unlimited"`
	ResetAt      string  `json:"reset_at"`
	StatusTier   string  `json:"status_tier"` // ok | yellow | red
}

// NineRouterClient reads provider connection quotas from 9router-go over loopback HTTP.
type NineRouterClient struct {
	baseURL    string
	envFile    string
	http       *http.Client
	authMu     sync.Mutex
	authed     bool
	authClient *http.Client
}

// NewNineRouterClient creates a 9Router quota client with a reusable cookie-jar HTTP client.
func NewNineRouterClient(baseURL, envFile string) *NineRouterClient {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = "http://127.0.0.1:20128"
	}
	if strings.TrimSpace(envFile) == "" {
		envFile = "/opt/harness-agent/config/9router.env"
	}
	jar, _ := cookiejar.New(nil)
	return &NineRouterClient{
		baseURL:    strings.TrimRight(baseURL, "/"),
		envFile:    envFile,
		http:       httputil.NewLowMemClient(15 * time.Second),
		authClient: &http.Client{Timeout: 20 * time.Second, Jar: jar, Transport: httputil.SharedLowMemTransport()},
	}
}

func (c *NineRouterClient) ensureLoggedIn(ctx context.Context, force bool) (*http.Client, error) {
	c.authMu.Lock()
	defer c.authMu.Unlock()
	if c.authClient == nil {
		jar, _ := cookiejar.New(nil)
		c.authClient = &http.Client{Timeout: 20 * time.Second, Jar: jar, Transport: httputil.SharedLowMemTransport()}
	}
	if c.authed && !force {
		return c.authClient, nil
	}
	pw, err := readInitialPassword(c.envFile)
	if err != nil {
		return nil, err
	}
	loginBody, _ := json.Marshal(map[string]string{"password": pw})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/auth/login", bytes.NewReader(loginBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.authClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("9router login: %w", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 {
		c.authed = false
		return nil, fmt.Errorf("9router login HTTP %d", resp.StatusCode)
	}
	c.authed = true
	return c.authClient, nil
}

func (c *NineRouterClient) doAuthedGet(ctx context.Context, path string) ([]byte, int, error) {
	client, err := c.ensureLoggedIn(ctx, false)
	if err != nil {
		return nil, 0, err
	}
	doOnce := func(cl *http.Client) ([]byte, int, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
		if err != nil {
			return nil, 0, err
		}
		resp, err := cl.Do(req)
		if err != nil {
			return nil, 0, err
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
		return raw, resp.StatusCode, nil
	}
	raw, status, err := doOnce(client)
	if err == nil && (status == http.StatusUnauthorized || status == http.StatusForbidden) {
		client, err = c.ensureLoggedIn(ctx, true)
		if err != nil {
			return nil, status, err
		}
		return doOnce(client)
	}
	return raw, status, err
}

func readInitialPassword(envFile string) (string, error) {
	raw, err := os.ReadFile(envFile)
	if err != nil {
		return "", fmt.Errorf("read 9router env %s: %w", envFile, err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "INITIAL_PASSWORD=") {
			pw := strings.TrimSpace(strings.TrimPrefix(line, "INITIAL_PASSWORD="))
			pw = strings.Trim(pw, `"'`)
			if pw != "" {
				return pw, nil
			}
		}
	}
	return "", fmt.Errorf("INITIAL_PASSWORD not found in %s", envFile)
}

// ClassifyQuotaTier maps remaining percentage to ok (>50%), yellow (21..50%), or red (<=20%).
func ClassifyQuotaTier(remainingPct float64, unlimited bool) string {
	if unlimited {
		return "ok"
	}
	if remainingPct <= 20 {
		return "red"
	}
	if remainingPct <= 50 {
		return "yellow"
	}
	return "ok"
}

// FetchAllQuotas reuses cached 9router-go dashboard session and polls active connections concurrently.
func (c *NineRouterClient) FetchAllQuotas(ctx context.Context) ([]QuotaStatusItem, error) {
	provRaw, provStatus, err := c.doAuthedGet(ctx, "/api/providers")
	if err != nil {
		return nil, fmt.Errorf("9router list providers: %w", err)
	}
	if provStatus >= 300 {
		return nil, fmt.Errorf("9router providers HTTP %d", provStatus)
	}

	conns := parseConnections(provRaw)
	var activeConns []providerConn
	for _, conn := range conns {
		if conn.Active && conn.ID != "" {
			activeConns = append(activeConns, conn)
		}
	}

	var (
		wg  sync.WaitGroup
		mu  sync.Mutex
		out []QuotaStatusItem
	)
	sem := make(chan struct{}, 4)
	for _, conn := range activeConns {
		wg.Add(1)
		go func(cn providerConn) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			uRaw, uStatus, uErr := c.doAuthedGet(ctx, "/api/usage/"+cn.ID)
			if uErr != nil || uStatus >= 300 {
				return
			}
			items := ParseUsageResponse(cn.ID, cn.Provider, cn.Account, uRaw)
			mu.Lock()
			out = append(out, items...)
			mu.Unlock()
		}(conn)
	}
	wg.Wait()

	sort.Slice(out, func(i, j int) bool {
		if out[i].RemainingPct != out[j].RemainingPct {
			return out[i].RemainingPct < out[j].RemainingPct
		}
		if out[i].Account != out[j].Account {
			return out[i].Account < out[j].Account
		}
		return out[i].ModelID < out[j].ModelID
	})
	return out, nil
}

// FormatProviderLabel returns a clean human-readable provider display name.
func FormatProviderLabel(provider string) string {
	p := strings.TrimSpace(provider)
	switch strings.ToLower(p) {
	case "antigravity":
		return "Antigravity"
	case "openai":
		return "OpenAI"
	case "claude", "anthropic":
		return "Claude"
	case "gemini", "google":
		return "Gemini"
	case "github", "copilot":
		return "GitHub Copilot"
	case "deepseek":
		return "DeepSeek"
	case "qwen":
		return "Qwen"
	case "groq":
		return "Groq"
	case "openrouter":
		return "OpenRouter"
	case "":
		return "Provider"
	default:
		parts := strings.FieldsFunc(p, func(r rune) bool { return r == '-' || r == '_' || r == ' ' })
		for i, part := range parts {
			if len(part) > 0 {
				parts[i] = strings.ToUpper(part[:1]) + part[1:]
			}
		}
		return strings.Join(parts, " ")
	}
}

var quotaModelTierSuffixes = []string{
	"-xhigh", "-high", "-medium", "-low", "-lite", "-mini", "-pro", "-max",
	"_xhigh", "_high", "_medium", "_low", "_lite", "_mini", "_pro", "_max",
}

// HumanizeQuotaModelName converts a raw model slug (e.g. "gemini-3.1-flash-image") into a clean display name.
func HumanizeQuotaModelName(modelID string) string {
	raw := strings.TrimSpace(modelID)
	if raw == "" {
		return "Unknown"
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool { return r == '-' || r == '_' || r == ' ' })
	for i, part := range parts {
		lower := strings.ToLower(part)
		switch lower {
		case "gpt", "o1", "o3", "o4", "ai", "api":
			parts[i] = strings.ToUpper(lower)
		default:
			if len(part) > 0 {
				parts[i] = strings.ToUpper(part[:1]) + part[1:]
			}
		}
	}
	return strings.Join(parts, " ")
}

func quotaModelFamilyBase(modelID string) (string, bool) {
	s := strings.TrimSpace(modelID)
	lower := strings.ToLower(s)
	for _, suf := range quotaModelTierSuffixes {
		if strings.HasSuffix(lower, suf) && len(s) > len(suf) {
			return s[:len(s)-len(suf)], true
		}
	}
	return s, false
}

// SummarizeQuotaModels collapses model variants sharing a family prefix (e.g. -high/-low/-medium)
// into concise human-readable labels, capping at maxGroups entries.
func SummarizeQuotaModels(modelIDs []string, maxGroups int) string {
	if maxGroups <= 0 {
		maxGroups = 6
	}
	seen := make(map[string]struct{}, len(modelIDs))
	uniq := make([]string, 0, len(modelIDs))
	for _, m := range modelIDs {
		m = strings.TrimSpace(m)
		if m == "" {
			continue
		}
		if _, ok := seen[m]; ok {
			continue
		}
		seen[m] = struct{}{}
		uniq = append(uniq, m)
	}
	sort.Strings(uniq)
	if len(uniq) == 0 {
		return ""
	}
	if len(uniq) == 1 {
		return HumanizeQuotaModelName(uniq[0])
	}

	type familyBucket struct {
		base    string
		members []string
	}
	buckets := make(map[string]*familyBucket)
	var keys []string
	for _, m := range uniq {
		base, hasTier := quotaModelFamilyBase(m)
		key := strings.ToLower(m)
		if hasTier {
			key = "fam:" + strings.ToLower(base)
		}
		b, ok := buckets[key]
		if !ok {
			b = &familyBucket{base: base}
			buckets[key] = b
			keys = append(keys, key)
		}
		b.members = append(b.members, m)
	}
	sort.Slice(keys, func(i, j int) bool {
		bi, bj := buckets[keys[i]], buckets[keys[j]]
		if len(bi.members) != len(bj.members) {
			return len(bi.members) > len(bj.members)
		}
		return strings.ToLower(bi.base) < strings.ToLower(bj.base)
	})

	labels := make([]string, 0, len(keys))
	for _, k := range keys {
		b := buckets[k]
		if len(b.members) >= 2 {
			labels = append(labels, fmt.Sprintf("%s (%d)", HumanizeQuotaModelName(b.base), len(b.members)))
		} else {
			labels = append(labels, HumanizeQuotaModelName(b.members[0]))
		}
	}
	if len(labels) > maxGroups {
		extra := len(labels) - maxGroups
		labels = append(labels[:maxGroups], fmt.Sprintf("và +%d nhóm khác", extra))
	}
	return strings.Join(labels, ", ")
}

// ShortAccountHandle strips email domain suffixes (e.g. "stevejohn0174@gmail.com" -> "stevejohn0174").
func ShortAccountHandle(account string) string {
	a := strings.TrimSpace(account)
	if a == "" {
		return "default"
	}
	if at := strings.IndexByte(a, '@'); at > 0 {
		return a[:at]
	}
	return a
}

func formatQuotaResetICT(resetAt string) string {
	s := strings.TrimSpace(resetAt)
	if s == "" {
		return ""
	}
	loc, err := time.LoadLocation("Asia/Ho_Chi_Minh")
	if err != nil || loc == nil {
		loc = time.FixedZone("ICT", 7*3600)
	}
	if ts, err := time.Parse(time.RFC3339, s); err == nil {
		return ts.In(loc).Format("15:04 02/01")
	}
	return s
}

func poolShortTag(models []string, pct float64) string {
	joined := strings.ToLower(strings.Join(models, " "))
	switch {
	case strings.Contains(joined, "claude") && strings.Contains(joined, "gpt"):
		return fmt.Sprintf("Claude GPT %.0f%%", pct)
	case strings.Contains(joined, "claude"):
		return fmt.Sprintf("Claude %.0f%%", pct)
	case strings.Contains(joined, "weekly"):
		return fmt.Sprintf("Weekly %.0f%%", pct)
	case strings.Contains(joined, "session"):
		return fmt.Sprintf("Session %.0f%%", pct)
	default:
		return fmt.Sprintf("%s %.0f%%", SummarizeQuotaModels(models, 1), pct)
	}
}

// CompactQuotaSummary returns a token-efficient mobile-friendly summary (always <4 KB) so router_get_quota stays inline.
func CompactQuotaSummary(items []QuotaStatusItem, dashboardURL string) map[string]any {
	type acctSummary struct {
		Account      string   `json:"account"`
		Provider     string   `json:"provider"`
		ModelsTotal  int      `json:"models_total"`
		MinPct       float64  `json:"min_pct"`
		YellowCount  int      `json:"yellow_count,omitempty"`
		RedCount     int      `json:"red_count,omitempty"`
		EarliestRst  string   `json:"earliest_reset,omitempty"`
		NotableItems []string `json:"notable,omitempty"`
	}
	type poolSummary struct {
		Provider      string  `json:"provider"`
		Account       string  `json:"account,omitempty"`
		RemainingPct  float64 `json:"remaining_pct"`
		Tier          string  `json:"tier"`
		ResetAt       string  `json:"reset_at,omitempty"`
		ModelCount    int     `json:"model_count"`
		ModelsSummary string  `json:"models_summary"`
		rawModels     []string
	}
	type primaryPoolInfo struct {
		Pct           int    `json:"pct"`
		Tier          string `json:"tier"`
		ModelCount    int    `json:"model_count"`
		ResetICT      string `json:"reset_ict,omitempty"`
		ModelsSummary string `json:"models_summary"`
	}
	type accountCard struct {
		Handle      string          `json:"handle"`
		Provider    string          `json:"provider"`
		Status      string          `json:"status"`
		MinPct      int             `json:"min_pct"`
		ModelsTotal int             `json:"models_total"`
		PrimaryPool primaryPoolInfo `json:"primary_pool"`
		OtherPools  []string        `json:"other_pools,omitempty"`
	}

	byAcct := make(map[string]*acctSummary)
	var order []string
	byPool := make(map[string]*poolSummary)
	var poolOrder []string
	var lowModels []map[string]any
	for _, it := range items {
		key := it.Provider + ":" + it.Account
		st, ok := byAcct[key]
		if !ok {
			st = &acctSummary{
				Account:  it.Account,
				Provider: it.Provider,
				MinPct:   100,
			}
			byAcct[key] = st
			order = append(order, key)
		}
		st.ModelsTotal++
		if !it.Unlimited && it.RemainingPct < st.MinPct {
			st.MinPct = it.RemainingPct
		}
		if it.StatusTier == "red" {
			st.RedCount++
		} else if it.StatusTier == "yellow" {
			st.YellowCount++
		}
		if it.ResetAt != "" && (st.EarliestRst == "" || it.ResetAt < st.EarliestRst) {
			st.EarliestRst = it.ResetAt
		}
		if !it.Unlimited && (it.RemainingPct < 100 || strings.Contains(strings.ToLower(it.ModelID), "hydrogen") || strings.Contains(strings.ToLower(it.ModelID), "flash")) {
			if len(st.NotableItems) < 6 {
				st.NotableItems = append(st.NotableItems, fmt.Sprintf("%s:%.0f%%", it.ModelID, it.RemainingPct))
			}
		}
		if it.StatusTier != "ok" && len(lowModels) < 12 {
			lowModels = append(lowModels, map[string]any{
				"account":       it.Account,
				"model":         it.ModelID,
				"remaining_pct": it.RemainingPct,
				"tier":          it.StatusTier,
				"reset_at":      it.ResetAt,
			})
		}

		roundedPct := int(math.Round(it.RemainingPct))
		poolKey := fmt.Sprintf("%s|%s|%d|%s|%s", strings.ToLower(strings.TrimSpace(it.Provider)), strings.TrimSpace(it.Account), roundedPct, it.StatusTier, strings.TrimSpace(it.ResetAt))
		p, ok := byPool[poolKey]
		if !ok {
			p = &poolSummary{
				Provider:     FormatProviderLabel(it.Provider),
				Account:      strings.TrimSpace(it.Account),
				RemainingPct: float64(roundedPct),
				Tier:         it.StatusTier,
				ResetAt:      strings.TrimSpace(it.ResetAt),
			}
			byPool[poolKey] = p
			poolOrder = append(poolOrder, poolKey)
		}
		p.ModelCount++
		p.rawModels = append(p.rawModels, it.ModelID)
	}
	sort.Strings(order)
	accounts := make([]*acctSummary, 0, len(order))
	for _, k := range order {
		accounts = append(accounts, byAcct[k])
	}
	pools := make([]*poolSummary, 0, len(poolOrder))
	poolsByAcctKey := make(map[string][]*poolSummary)
	for _, k := range poolOrder {
		p := byPool[k]
		p.ModelsSummary = SummarizeQuotaModels(p.rawModels, 5)
		pools = append(pools, p)
		ak := strings.ToLower(p.Provider) + ":" + p.Account
		poolsByAcctKey[ak] = append(poolsByAcctKey[ak], p)
	}
	sort.Slice(pools, func(i, j int) bool {
		if pools[i].RemainingPct != pools[j].RemainingPct {
			return pools[i].RemainingPct < pools[j].RemainingPct
		}
		if pools[i].Provider != pools[j].Provider {
			return pools[i].Provider < pools[j].Provider
		}
		return pools[i].Account < pools[j].Account
	})

	var cards []accountCard
	lowAccounts := 0
	okAccounts := 0
	for _, st := range accounts {
		provLabel := FormatProviderLabel(st.Provider)
		ak := strings.ToLower(provLabel) + ":" + strings.TrimSpace(st.Account)
		acctPools := append([]*poolSummary(nil), poolsByAcctKey[ak]...)
		if len(acctPools) == 0 {
			continue
		}
		// Pick the main pool (largest model count; ties broken by lowest RemainingPct).
		mainIdx := 0
		for i := 1; i < len(acctPools); i++ {
			if acctPools[i].ModelCount > acctPools[mainIdx].ModelCount ||
				(acctPools[i].ModelCount == acctPools[mainIdx].ModelCount && acctPools[i].RemainingPct < acctPools[mainIdx].RemainingPct) {
				mainIdx = i
			}
		}
		mainPool := acctPools[mainIdx]
		var others []string
		for i, p := range acctPools {
			if i == mainIdx {
				continue
			}
			if p.RemainingPct < 100 || p.Tier != "ok" {
				others = append(others, poolShortTag(p.rawModels, p.RemainingPct))
			}
		}
		if len(others) > 3 {
			others = others[:3]
		}
		minPct := int(math.Round(st.MinPct))
		status := ClassifyQuotaTier(float64(minPct), false)
		if status == "ok" && mainPool.Tier != "ok" {
			status = mainPool.Tier
		}
		if status == "ok" {
			okAccounts++
		} else {
			lowAccounts++
		}
		cards = append(cards, accountCard{
			Handle:      ShortAccountHandle(st.Account),
			Provider:    provLabel,
			Status:      status,
			MinPct:      minPct,
			ModelsTotal: st.ModelsTotal,
			PrimaryPool: primaryPoolInfo{
				Pct:           int(math.Round(mainPool.RemainingPct)),
				Tier:          mainPool.Tier,
				ModelCount:    mainPool.ModelCount,
				ResetICT:      formatQuotaResetICT(mainPool.ResetAt),
				ModelsSummary: mainPool.ModelsSummary,
			},
			OtherPools: others,
		})
	}
	sort.Slice(cards, func(i, j int) bool {
		if cards[i].PrimaryPool.Pct != cards[j].PrimaryPool.Pct {
			return cards[i].PrimaryPool.Pct < cards[j].PrimaryPool.Pct
		}
		if cards[i].MinPct != cards[j].MinPct {
			return cards[i].MinPct < cards[j].MinPct
		}
		return cards[i].Handle < cards[j].Handle
	})

	if len(pools) > 12 {
		pools = pools[:12]
	}
	return map[string]any{
		"total_entries": len(items),
		"summary": map[string]int{
			"total_accounts": len(cards),
			"low_accounts":   lowAccounts,
			"ok_accounts":    okAccounts,
		},
		"by_account":    cards,
		"pools":         pools,
		"accounts":      accounts,
		"low_models":    lowModels,
		"dashboard_url": dashboardURL,
	}
}

type providerConn struct {
	ID       string
	Provider string
	Account  string
	Active   bool
}

func parseConnections(raw []byte) []providerConn {
	var env map[string]any
	var list []any
	if err := json.Unmarshal(raw, &env); err == nil {
		if c, ok := env["connections"].([]any); ok {
			list = c
		} else if c, ok := env["providers"].([]any); ok {
			list = c
		}
	} else {
		_ = json.Unmarshal(raw, &list)
	}
	out := make([]providerConn, 0, len(list))
	for _, it := range list {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		id, _ := m["id"].(string)
		prov, _ := m["provider"].(string)
		acc, _ := m["name"].(string)
		if acc == "" {
			acc, _ = m["email"].(string)
		}
		active := true
		switch v := m["isActive"].(type) {
		case bool:
			active = v
		case float64:
			active = v != 0
		}
		out = append(out, providerConn{ID: id, Provider: prov, Account: acc, Active: active})
	}
	return out
}

// ParseUsageResponse parses 9Router /api/usage/{connectionId} JSON into normalized QuotaStatusItem slices.
func ParseUsageResponse(connID, provider, account string, raw []byte) []QuotaStatusItem {
	var payload struct {
		Quotas map[string]struct {
			DisplayName         string  `json:"displayName"`
			RemainingPercentage float64 `json:"remainingPercentage"`
			ResetAt             string  `json:"resetAt"`
			Total               float64 `json:"total"`
			Used                float64 `json:"used"`
			Unlimited           bool    `json:"unlimited"`
		} `json:"quotas"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil
	}
	out := make([]QuotaStatusItem, 0, len(payload.Quotas))
	for modelID, q := range payload.Quotas {
		disp := q.DisplayName
		if disp == "" {
			disp = modelID
		}
		out = append(out, QuotaStatusItem{
			ConnectionID: connID,
			Provider:     provider,
			Account:      account,
			ModelID:      modelID,
			DisplayName:  disp,
			RemainingPct: q.RemainingPercentage,
			Used:         q.Used,
			Total:        q.Total,
			Unlimited:    q.Unlimited,
			ResetAt:      q.ResetAt,
			StatusTier:   ClassifyQuotaTier(q.RemainingPercentage, q.Unlimited),
		})
	}
	return out
}
