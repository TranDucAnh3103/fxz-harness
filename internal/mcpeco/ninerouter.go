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
	"time"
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
	baseURL string
	envFile string
	http    *http.Client
}

// NewNineRouterClient creates a 9Router quota client.
func NewNineRouterClient(baseURL, envFile string) *NineRouterClient {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = "http://127.0.0.1:20128"
	}
	if strings.TrimSpace(envFile) == "" {
		envFile = "/opt/harness-agent/config/9router.env"
	}
	return &NineRouterClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		envFile: envFile,
		http:    &http.Client{Timeout: 15 * time.Second},
	}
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

// FetchAllQuotas logs into 9router-go dashboard API and collects quotas for all active connections.
func (c *NineRouterClient) FetchAllQuotas(ctx context.Context) ([]QuotaStatusItem, error) {
	pw, err := readInitialPassword(c.envFile)
	if err != nil {
		return nil, err
	}
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Timeout: 15 * time.Second, Jar: jar}

	loginBody, _ := json.Marshal(map[string]string{"password": pw})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/auth/login", bytes.NewReader(loginBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("9router login: %w", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("9router login HTTP %d", resp.StatusCode)
	}

	provReq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/providers", nil)
	if err != nil {
		return nil, err
	}
	provResp, err := client.Do(provReq)
	if err != nil {
		return nil, fmt.Errorf("9router list providers: %w", err)
	}
	defer func() { _ = provResp.Body.Close() }()
	provRaw, _ := io.ReadAll(io.LimitReader(provResp.Body, 1024*1024))
	if provResp.StatusCode >= 300 {
		return nil, fmt.Errorf("9router providers HTTP %d", provResp.StatusCode)
	}

	conns := parseConnections(provRaw)
	var out []QuotaStatusItem
	for _, conn := range conns {
		if !conn.Active || conn.ID == "" {
			continue
		}
		uReq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/usage/"+conn.ID, nil)
		if err != nil {
			continue
		}
		uResp, err := client.Do(uReq)
		if err != nil {
			continue
		}
		uRaw, _ := io.ReadAll(io.LimitReader(uResp.Body, 1024*1024))
		_ = uResp.Body.Close()
		if uResp.StatusCode >= 300 {
			continue
		}
		items := ParseUsageResponse(conn.ID, conn.Provider, conn.Account, uRaw)
		out = append(out, items...)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].RemainingPct != out[j].RemainingPct {
			return out[i].RemainingPct < out[j].RemainingPct
		}
		return out[i].ModelID < out[j].ModelID
	})
	return out, nil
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
