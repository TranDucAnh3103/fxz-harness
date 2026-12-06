package mcpjarvis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	ddgResultRe   = regexp.MustCompile(`(?s)<a[^>]*class="result__a"[^>]*href="([^"]+)"[^>]*>(.*?)</a>`)
	ddgSnippetRe  = regexp.MustCompile(`(?s)<a[^>]*class="result__snippet"[^>]*>(.*?)</a>|<div[^>]*class="result__snippet"[^>]*>(.*?)</div>`)
	scriptStyleRe = regexp.MustCompile(`(?is)<(script|style|noscript|svg|header|footer|nav)[^>]*>.*?</(script|style|noscript|svg|header|footer|nav)>`)
	htmlTagRe     = regexp.MustCompile(`(?s)<[^>]+>`)
)

type SearchHit struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet,omitempty"`
}

func WebSearch(ctx context.Context, query string, maxResults int) ([]SearchHit, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("query là bắt buộc")
	}
	if maxResults <= 0 || maxResults > 10 {
		maxResults = 6
	}
	endpoint := "https://html.duckduckgo.com/html/?q=" + url.QueryEscape(query)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36")
	req.Header.Set("Accept-Language", "vi-VN,vi;q=0.9,en;q=0.8")
	hc := &http.Client{Timeout: 15 * time.Second}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("duckduckgo search failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("duckduckgo HTTP %d", resp.StatusCode)
	}
	body := string(raw)
	links := ddgResultRe.FindAllStringSubmatch(body, maxResults+2)
	snippets := ddgSnippetRe.FindAllStringSubmatch(body, maxResults+2)

	hits := make([]SearchHit, 0, maxResults)
	for i, m := range links {
		if len(hits) >= maxResults {
			break
		}
		href := cleanDDGLink(html.UnescapeString(strings.TrimSpace(m[1])))
		title := stripHTML(m[2])
		if href == "" || title == "" {
			continue
		}
		var snip string
		if i < len(snippets) {
			if snippets[i][1] != "" {
				snip = stripHTML(snippets[i][1])
			} else {
				snip = stripHTML(snippets[i][2])
			}
		}
		hits = append(hits, SearchHit{Title: title, URL: href, Snippet: snip})
	}
	return hits, nil
}

func WebFetch(ctx context.Context, rawURL string, maxChars int) (map[string]any, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, errors.New("url là bắt buộc")
	}
	if !strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://") {
		rawURL = "https://" + rawURL
	}
	if maxChars <= 0 || maxChars > 16000 {
		maxChars = 6000
	}

	hc := &http.Client{Timeout: 20 * time.Second}

	// Try Jina Reader first for clean markdown extraction (handles JS/docs nicely, 0 cost).
	if md, err := fetchURLText(ctx, hc, "https://r.jina.ai/"+rawURL, "text/plain"); err == nil && len(strings.TrimSpace(md)) > 80 {
		return map[string]any{
			"url":     rawURL,
			"source":  "jina-reader",
			"content": trimToChars(md, maxChars),
		}, nil
	}

	// Fallback: direct HTTP fetch + lightweight HTML stripping.
	txt, err := fetchURLText(ctx, hc, rawURL, "text/html,application/json,text/plain")
	if err != nil {
		return nil, err
	}
	clean := stripHTML(txt)
	if json.Valid([]byte(txt)) {
		clean = txt
	}
	return map[string]any{
		"url":     rawURL,
		"source":  "direct-http",
		"content": trimToChars(clean, maxChars),
	}, nil
}

func fetchURLText(ctx context.Context, hc *http.Client, targetURL, accept string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "FXZ-JARVIS/0.5 (Homeserver Assistant)")
	req.Header.Set("Accept", accept)
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d from %s", resp.StatusCode, targetURL)
	}
	return string(raw), nil
}

func cleanDDGLink(href string) string {
	if strings.HasPrefix(href, "//") {
		href = "https:" + href
	}
	if u, err := url.Parse(href); err == nil {
		if uddg := u.Query().Get("uddg"); uddg != "" {
			return uddg
		}
	}
	return href
}

func stripHTML(s string) string {
	s = scriptStyleRe.ReplaceAllString(s, " ")
	s = htmlTagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return strings.Join(strings.Fields(s), " ")
}

func trimToChars(s string, maxChars int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxChars {
		return string(r)
	}
	return string(r[:maxChars]) + "\n...[truncated]"
}
