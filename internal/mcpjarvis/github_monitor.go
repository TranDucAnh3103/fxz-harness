package mcpjarvis

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// --- GitHub Extended Client ---

type GitHubExtClient struct {
	token string
	http  *http.Client
}

func NewGitHubExtClient() *GitHubExtClient {
	return &GitHubExtClient{
		token: strings.TrimSpace(os.Getenv("GITHUB_TOKEN")),
		http:  &http.Client{Timeout: 20 * time.Second},
	}
}

func normalizeRepo(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "https://github.com/")
	s = strings.TrimPrefix(s, "http://github.com/")
	s = strings.TrimSuffix(s, ".git")
	s = strings.Trim(s, "/")
	parts := strings.Split(s, "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", fmt.Errorf("repo %q không hợp lệ (cần dạng owner/repo)", raw)
	}
	return parts[0] + "/" + parts[1], nil
}

func (g *GitHubExtClient) doAPI(ctx context.Context, method, path string, body any) ([]byte, error) {
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://api.github.com"+path, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "FXZ-JARVIS/0.5")
	if g.token != "" {
		req.Header.Set("Authorization", "Bearer "+g.token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("github %s %s HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return raw, nil
}

func (g *GitHubExtClient) ListIssues(ctx context.Context, repo, state string, limit int) ([]map[string]any, error) {
	r, err := normalizeRepo(repo)
	if err != nil {
		return nil, err
	}
	if state == "" {
		state = "open"
	}
	if limit <= 0 || limit > 25 {
		limit = 10
	}
	raw, err := g.doAPI(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/issues?state=%s&per_page=%d", r, url.QueryEscape(state), limit), nil)
	if err != nil {
		return nil, err
	}
	var items []map[string]any
	_ = json.Unmarshal(raw, &items)
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		if it["pull_request"] != nil {
			continue
		}
		out = append(out, map[string]any{
			"number":     it["number"],
			"title":      it["title"],
			"state":      it["state"],
			"url":        it["html_url"],
			"updated_at": it["updated_at"],
		})
	}
	return out, nil
}

func (g *GitHubExtClient) CreateIssue(ctx context.Context, repo, title, body string, labels []string) (map[string]any, error) {
	r, err := normalizeRepo(repo)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(title) == "" {
		return nil, errors.New("title là bắt buộc")
	}
	payload := map[string]any{"title": title, "body": body}
	if len(labels) > 0 {
		payload["labels"] = labels
	}
	raw, err := g.doAPI(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/issues", r), payload)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return map[string]any{"number": out["number"], "url": out["html_url"], "title": out["title"]}, nil
}

func (g *GitHubExtClient) CommentIssueOrPR(ctx context.Context, repo string, number int, body string) (map[string]any, error) {
	r, err := normalizeRepo(repo)
	if err != nil {
		return nil, err
	}
	if number <= 0 || strings.TrimSpace(body) == "" {
		return nil, errors.New("number và body là bắt buộc")
	}
	raw, err := g.doAPI(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/issues/%d/comments", r, number), map[string]string{"body": body})
	if err != nil {
		return nil, err
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return map[string]any{"id": out["id"], "url": out["html_url"]}, nil
}

func (g *GitHubExtClient) WorkflowRuns(ctx context.Context, repo string, limit int) ([]map[string]any, error) {
	r, err := normalizeRepo(repo)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 15 {
		limit = 6
	}
	raw, err := g.doAPI(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/actions/runs?per_page=%d", r, limit), nil)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Runs []map[string]any `json:"workflow_runs"`
	}
	_ = json.Unmarshal(raw, &payload)
	out := make([]map[string]any, 0, len(payload.Runs))
	for _, run := range payload.Runs {
		out = append(out, map[string]any{
			"id":         run["id"],
			"name":       run["name"],
			"branch":     run["head_branch"],
			"status":     run["status"],
			"conclusion": run["conclusion"],
			"created_at": run["created_at"],
			"url":        run["html_url"],
		})
	}
	return out, nil
}

func (g *GitHubExtClient) ReadFile(ctx context.Context, repo, filePath, ref string) (map[string]any, error) {
	r, err := normalizeRepo(repo)
	if err != nil {
		return nil, err
	}
	filePath = strings.TrimLeft(strings.TrimSpace(filePath), "/")
	if filePath == "" {
		return nil, errors.New("path là bắt buộc")
	}
	parts := strings.Split(filePath, "/")
	escapedParts := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return nil, errors.New("path không được chứa '..'")
		}
		escapedParts = append(escapedParts, url.PathEscape(seg))
	}
	if len(escapedParts) == 0 {
		return nil, errors.New("path không hợp lệ")
	}
	apiPath := fmt.Sprintf("/repos/%s/contents/%s", r, strings.Join(escapedParts, "/"))
	if strings.TrimSpace(ref) != "" {
		apiPath += "?ref=" + url.QueryEscape(strings.TrimSpace(ref))
	}
	raw, err := g.doAPI(ctx, http.MethodGet, apiPath, nil)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Name     string `json:"name"`
		Path     string `json:"path"`
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
		HTMLURL  string `json:"html_url"`
	}
	_ = json.Unmarshal(raw, &payload)
	content := payload.Content
	if payload.Encoding == "base64" {
		if dec, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(payload.Content, "\n", "")); err == nil {
			content = string(dec)
		}
	}
	return map[string]any{
		"repo":    r,
		"path":    payload.Path,
		"url":     payload.HTMLURL,
		"content": trimToChars(content, 8000),
	}, nil
}

// --- Web/API Monitor & RSS Reader ---

func CheckEndpoints(ctx context.Context, urls []string) []map[string]any {
	if len(urls) > 15 {
		urls = urls[:15]
	}
	results := make([]map[string]any, len(urls))
	hc := &http.Client{Timeout: 10 * time.Second}
	var wg sync.WaitGroup
	for i, u := range urls {
		wg.Add(1)
		go func(idx int, target string) {
			defer wg.Done()
			target = strings.TrimSpace(target)
			start := time.Now()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
			if err != nil {
				results[idx] = map[string]any{"url": target, "ok": false, "error": err.Error()}
				return
			}
			req.Header.Set("User-Agent", "FXZ-JARVIS-Monitor/0.5")
			resp, err := hc.Do(req)
			ms := time.Since(start).Milliseconds()
			if err != nil {
				results[idx] = map[string]any{"url": target, "ok": false, "latency_ms": ms, "error": err.Error()}
				return
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			results[idx] = map[string]any{
				"url":        target,
				"ok":         resp.StatusCode >= 200 && resp.StatusCode < 400,
				"status":     resp.StatusCode,
				"latency_ms": ms,
			}
		}(i, u)
	}
	wg.Wait()
	return results
}

func ReadRSSFeed(ctx context.Context, feedURL string, limit int) (map[string]any, error) {
	feedURL = strings.TrimSpace(feedURL)
	if feedURL == "" {
		return nil, errors.New("url RSS/Atom là bắt buộc")
	}
	if err := validatePublicHTTPURL(feedURL); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 20 {
		limit = 8
	}
	hc := newPublicSafeHTTPClient(15 * time.Second)
	rawStr, err := fetchURLText(ctx, hc, feedURL, "application/rss+xml,application/atom+xml,application/xml,text/xml")
	if err != nil {
		return nil, err
	}
	raw := []byte(rawStr)

	// Try RSS 2.0 first.
	var rss struct {
		Channel struct {
			Title string `xml:"title"`
			Items []struct {
				Title   string `xml:"title"`
				Link    string `xml:"link"`
				PubDate string `xml:"pubDate"`
				Desc    string `xml:"description"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	if xml.Unmarshal(raw, &rss) == nil && len(rss.Channel.Items) > 0 {
		items := make([]map[string]any, 0, limit)
		for i, it := range rss.Channel.Items {
			if i >= limit {
				break
			}
			items = append(items, map[string]any{
				"title":     strings.TrimSpace(it.Title),
				"link":      strings.TrimSpace(it.Link),
				"published": strings.TrimSpace(it.PubDate),
				"summary":   trimToChars(stripHTML(it.Desc), 240),
			})
		}
		return map[string]any{"feed_title": rss.Channel.Title, "count": len(items), "items": items}, nil
	}

	// Try Atom feed.
	var atom struct {
		Title   string `xml:"title"`
		Entries []struct {
			Title   string `xml:"title"`
			Updated string `xml:"updated"`
			Summary string `xml:"summary"`
			Link    struct {
				Href string `xml:"href,attr"`
			} `xml:"link"`
		} `xml:"entry"`
	}
	if xml.Unmarshal(raw, &atom) == nil && len(atom.Entries) > 0 {
		items := make([]map[string]any, 0, limit)
		for i, it := range atom.Entries {
			if i >= limit {
				break
			}
			items = append(items, map[string]any{
				"title":     strings.TrimSpace(it.Title),
				"link":      strings.TrimSpace(it.Link.Href),
				"published": strings.TrimSpace(it.Updated),
				"summary":   trimToChars(stripHTML(it.Summary), 240),
			})
		}
		return map[string]any{"feed_title": atom.Title, "count": len(items), "items": items}, nil
	}
	return nil, errors.New("không phân tích được định dạng RSS/Atom từ URL này")
}
