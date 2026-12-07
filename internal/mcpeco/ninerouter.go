package mcpeco

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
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

// CompactQuotaSummary returns a token-efficient summary (always <3.5 KB) so router_get_quota stays inline without artifact spill.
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
	byAcct := make(map[string]*acctSummary)
	var order []string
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
	}
	sort.Strings(order)
	accounts := make([]*acctSummary, 0, len(order))
	for _, k := range order {
		accounts = append(accounts, byAcct[k])
	}
	return map[string]any{
		"total_entries": len(items),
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
