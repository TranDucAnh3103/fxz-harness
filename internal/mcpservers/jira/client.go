package jira

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/pkg/httputil"
)

const defaultJiraFields = "summary,status,priority,assignee,issuetype,updated,duedate"

// Client talks to the Jira Cloud REST API v3 using pre-filtered field projections.
type Client struct {
	baseURL    string
	authHeader string
	httpClient *http.Client
}

// NewClient initializes a Jira REST API v3 client.
func NewClient(baseURL, email, apiToken string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = httputil.NewLowMemClient(15 * time.Second)
	}
	creds := base64.StdEncoding.EncodeToString([]byte(email + ":" + apiToken))
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		authHeader: "Basic " + creds,
		httpClient: httpClient,
	}
}

// SearchResult wraps filtered Jira issues and total matches.
type SearchResult struct {
	Total  int            `json:"total"`
	Issues []CompactIssue `json:"issues"`
}

// SearchJQL executes a JQL query requesting only compact fields from Jira.
func (c *Client) SearchJQL(ctx context.Context, jql string, limit int) (SearchResult, error) {
	if limit <= 0 {
		limit = 15
	}
	if limit > 25 {
		limit = 25
	}
	u, err := url.Parse(c.baseURL + "/rest/api/3/search/jql")
	if err != nil {
		return SearchResult{}, fmt.Errorf("parse jira url: %w", err)
	}
	q := u.Query()
	q.Set("jql", jql)
	q.Set("maxResults", strconv.Itoa(limit))
	q.Set("fields", defaultJiraFields)
	u.RawQuery = q.Encode()

	body, err := c.doGet(ctx, u.String())
	if err != nil {
		return SearchResult{}, err
	}

	var raw rawSearchResponse
	if err := json.Unmarshal(body, &raw); err != nil {
		return SearchResult{}, fmt.Errorf("decode jira search response: %w", err)
	}

	issues := make([]CompactIssue, 0, len(raw.Issues))
	for _, iss := range raw.Issues {
		issues = append(issues, toCompactIssue(c.baseURL, iss))
	}
	total := raw.Total
	if total == 0 && len(issues) > 0 {
		total = len(issues)
	}
	return SearchResult{Total: total, Issues: issues}, nil
}

// GetIssueDetail fetches a single Jira issue with description and recent comments.
func (c *Client) GetIssueDetail(ctx context.Context, issueKey string) (CompactIssueDetail, error) {
	u, err := url.Parse(c.baseURL + "/rest/api/3/issue/" + url.PathEscape(issueKey))
	if err != nil {
		return CompactIssueDetail{}, fmt.Errorf("parse jira issue url: %w", err)
	}
	q := u.Query()
	q.Set("fields", defaultJiraFields+",reporter,description,comment")
	u.RawQuery = q.Encode()

	body, err := c.doGet(ctx, u.String())
	if err != nil {
		return CompactIssueDetail{}, err
	}

	var raw rawIssue
	if err := json.Unmarshal(body, &raw); err != nil {
		return CompactIssueDetail{}, fmt.Errorf("decode jira issue detail: %w", err)
	}
	return toCompactIssueDetail(c.baseURL, raw), nil
}

func (c *Client) doGet(ctx context.Context, endpoint string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create jira request: %w", err)
	}
	req.Header.Set("Authorization", c.authHeader)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute jira request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := httputil.ReadBounded(resp.Body, httputil.DefaultMaxBodyBytes)
	if err != nil {
		return nil, fmt.Errorf("read jira response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("jira api error (status %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, nil
}
