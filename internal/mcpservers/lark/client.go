package lark

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/pkg/httputil"
	"github.com/tranducanh3103/harness-agent/internal/pkg/textutil"
)

// CompactTask represents a pre-filtered Lark task item.
type CompactTask struct {
	TaskID      string `json:"task_id"`
	Summary     string `json:"summary"`
	DueLocal    string `json:"due_local,omitempty"`
	IsCompleted bool   `json:"is_completed"`
}

// Client interacts with Lark Open API Task v2, Wiki, and Bitable endpoints.
type Client struct {
	baseURL        string
	wikiToken      string
	defaultTableID string
	tokens         *TokenManager
	httpClient     *http.Client
	loc            *time.Location

	appTokMu    sync.Mutex
	appTokCache map[string]string
}

// NewClient creates a Lark Open API client defaulting to Asia/Ho_Chi_Minh timezone.
func NewClient(baseURL string, tokens *TokenManager, httpClient *http.Client) *Client {
	if baseURL == "" {
		baseURL = "https://open.larksuite.com"
	}
	if httpClient == nil {
		httpClient = httputil.NewLowMemClient(15 * time.Second)
	}
	loc, err := time.LoadLocation("Asia/Ho_Chi_Minh")
	if err != nil {
		loc = time.FixedZone("ICT", 7*3600)
	}
	return &Client{
		baseURL:     strings.TrimRight(baseURL, "/"),
		tokens:      tokens,
		httpClient:  httpClient,
		loc:         loc,
		appTokCache: make(map[string]string),
	}
}

// ConfigureBitable sets the default Lark Wiki node token and Bitable table ID for dynamic schedule queries.
func (c *Client) ConfigureBitable(wikiToken, defaultTableID string) {
	c.wikiToken = strings.TrimSpace(wikiToken)
	c.defaultTableID = strings.TrimSpace(defaultTableID)
}

// ListTasks retrieves personal tasks from Lark Task v2 API.
func (c *Client) ListTasks(ctx context.Context, completed bool, limit int) ([]CompactTask, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 25 {
		limit = 25
	}

	u, err := url.Parse(c.baseURL + "/open-apis/task/v2/tasks")
	if err != nil {
		return nil, fmt.Errorf("parse lark tasks url: %w", err)
	}
	q := u.Query()
	q.Set("page_size", strconv.Itoa(limit))
	q.Set("completed", strconv.FormatBool(completed))
	u.RawQuery = q.Encode()

	body, err := c.doGet(ctx, u.String())
	if err != nil {
		return nil, err
	}

	var raw struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Items []struct {
				GUID        string `json:"guid"`
				Summary     string `json:"summary"`
				CompletedAt string `json:"completed_at"`
				Due         *struct {
					Timestamp string `json:"timestamp"`
				} `json:"due"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("decode lark tasks response: %w", err)
	}
	if raw.Code != 0 {
		return nil, fmt.Errorf("lark tasks api error (code=%d): %s", raw.Code, raw.Msg)
	}

	tasks := make([]CompactTask, 0, len(raw.Data.Items))
	for _, it := range raw.Data.Items {
		dueStr := ""
		if it.Due != nil && it.Due.Timestamp != "" {
			dueStr = c.formatUnixMillis(it.Due.Timestamp)
		}
		tasks = append(tasks, CompactTask{
			TaskID:      it.GUID,
			Summary:     textutil.TruncateUTF8(it.Summary, 160),
			DueLocal:    dueStr,
			IsCompleted: it.CompletedAt != "" && it.CompletedAt != "0",
		})
	}
	return tasks, nil
}

func (c *Client) doGet(ctx context.Context, endpoint string) ([]byte, error) {
	token, err := c.tokens.GetToken(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create lark request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute lark request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := httputil.ReadBounded(resp.Body, httputil.DefaultMaxBodyBytes)
	if err != nil {
		return nil, fmt.Errorf("read lark response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("lark api error (status %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, nil
}

func (c *Client) formatUnixMillis(msStr string) string {
	ms, err := strconv.ParseInt(msStr, 10, 64)
	if err != nil {
		return msStr
	}
	return time.UnixMilli(ms).In(c.loc).Format("2006-01-02 15:04")
}
