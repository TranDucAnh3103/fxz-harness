package mcpjarvis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/pkg/httputil"
)

var (
	ddgResultRe   = regexp.MustCompile(`(?s)<a[^>]*class="result__a"[^>]*href="([^"]+)"[^>]*>(.*?)</a>`)
	ddgSnippetRe  = regexp.MustCompile(`(?s)<a[^>]*class="result__snippet"[^>]*>(.*?)</a>|<div[^>]*class="result__snippet"[^>]*>(.*?)</div>`)
	scriptStyleRe = regexp.MustCompile(`(?is)<(script|style|noscript|svg|header|footer|nav)[^>]*>.*?</(script|style|noscript|svg|header|footer|nav)>`)
	htmlTagRe     = regexp.MustCompile(`(?s)<[^>]+>`)
	preCodeRe     = regexp.MustCompile(`(?is)<pre[^>]*>\s*(?:<code[^>]*>)?(.*?)(?:</code>)?\s*</pre>`)
	inlineCodeRe  = regexp.MustCompile(`(?is)<code[^>]*>(.*?)</code>`)
	anchorRe      = regexp.MustCompile(`(?is)<a[^>]*href\s*=\s*["']([^"']+)["'][^>]*>(.*?)</a>`)
	headingRe     = regexp.MustCompile(`(?is)<h([1-4])[^>]*>(.*?)</h[1-4]>`)
	listItemRe    = regexp.MustCompile(`(?is)<li[^>]*>(.*?)</li>`)
	blockBreakRe  = regexp.MustCompile(`(?is)<br\s*/?>|</(?:p|div|section|article|tr|blockquote)>`)
	multiBlankRe  = regexp.MustCompile(`\n{3,}`)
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
	hc := httputil.NewLowMemClient(15 * time.Second)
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

func newPublicSafeHTTPClient(timeout time.Duration) *http.Client {
	hc := httputil.NewLowMemClient(timeout)
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("stopped after 5 redirects")
		}
		return validatePublicHTTPURL(req.URL.String())
	}
	return hc
}

func WebFetch(ctx context.Context, rawURL string, maxChars int) (map[string]any, error) {
	return webFetchWithClient(ctx, rawURL, maxChars, newPublicSafeHTTPClient(20*time.Second), true, true)
}

func webFetchWithClient(ctx context.Context, rawURL string, maxChars int, hc *http.Client, useJina, enforcePublicURL bool) (map[string]any, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, errors.New("url là bắt buộc")
	}
	if !strings.Contains(rawURL, "://") {
		rawURL = "https://" + rawURL
	}
	if enforcePublicURL {
		if err := validatePublicHTTPURL(rawURL); err != nil {
			return nil, err
		}
	}
	if maxChars <= 0 || maxChars > 16000 {
		maxChars = 6000
	}
	if hc == nil {
		hc = httputil.NewLowMemClient(20 * time.Second)
	}

	// Try Jina Reader first for clean markdown extraction (handles JS/docs nicely, 0 cost).
	if useJina {
		if md, err := fetchURLText(ctx, hc, "https://r.jina.ai/"+rawURL, "text/plain"); err == nil && len(strings.TrimSpace(md)) > 80 {
			return map[string]any{
				"url":     rawURL,
				"source":  "jina-reader",
				"content": trimToChars(md, maxChars),
			}, nil
		}
	}

	// Fallback: direct HTTP fetch + lightweight HTML-to-Markdown conversion.
	txt, err := fetchURLText(ctx, hc, rawURL, "text/html,application/json,text/plain")
	if err != nil {
		return nil, err
	}
	clean := txt
	if !json.Valid([]byte(txt)) {
		clean = htmlToMarkdown(txt)
	}
	return map[string]any{
		"url":     rawURL,
		"source":  "direct-http",
		"content": trimToChars(clean, maxChars),
	}, nil
}

// validatePublicHTTPURL rejects non-HTTP(S) schemes, localhost, internal domains, loopback, link-local/metadata, and private IPs.
func validatePublicHTTPURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("invalid url: %w", err)
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("unsupported scheme %q (only http/https allowed)", scheme)
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return errors.New("url host is required")
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return fmt.Errorf("blocked internal host %q", host)
	}
	if ip := net.ParseIP(host); ip != nil {
		if isBlockedIP(ip) {
			return fmt.Errorf("blocked private/loopback IP %s", ip.String())
		}
		return nil
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		return fmt.Errorf("dns lookup failed for %q: %w", host, err)
	}
	for _, ip := range ips {
		if isBlockedIP(ip) {
			return fmt.Errorf("blocked host %q resolving to private/loopback IP %s", host, ip.String())
		}
	}
	return nil
}

func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	// Extra check for CGNAT 100.64.0.0/10 (Tailscale/CGNAT) and cloud metadata 169.254.169.254.
	if ip4 := ip.To4(); ip4 != nil {
		if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
			return true
		}
	}
	return false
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

// htmlToMarkdown converts common HTML structural elements (headings, lists, links,
// inline code, and fenced pre/code blocks) into readable Markdown without extra deps.
func htmlToMarkdown(raw string) string {
	s := scriptStyleRe.ReplaceAllString(raw, "\n")

	// Extract <pre><code> blocks first so inner tags and indentation stay intact.
	var codeBlocks []string
	s = preCodeRe.ReplaceAllStringFunc(s, func(match string) string {
		sub := preCodeRe.FindStringSubmatch(match)
		inner := ""
		if len(sub) > 1 {
			inner = htmlTagRe.ReplaceAllString(sub[1], "")
			inner = html.UnescapeString(inner)
			inner = strings.Trim(inner, "\r\n")
		}
		idx := len(codeBlocks)
		codeBlocks = append(codeBlocks, "\n```\n"+inner+"\n```\n")
		return fmt.Sprintf("\n@@FXZCODEBLOCK_%d@@\n", idx)
	})

	s = headingRe.ReplaceAllStringFunc(s, func(match string) string {
		sub := headingRe.FindStringSubmatch(match)
		if len(sub) < 3 {
			return "\n"
		}
		level := 1
		switch sub[1] {
		case "2":
			level = 2
		case "3":
			level = 3
		case "4":
			level = 4
		}
		text := stripHTML(sub[2])
		if text == "" {
			return ""
		}
		return "\n" + strings.Repeat("#", level) + " " + text + "\n"
	})

	s = anchorRe.ReplaceAllStringFunc(s, func(match string) string {
		sub := anchorRe.FindStringSubmatch(match)
		if len(sub) < 3 {
			return match
		}
		href := strings.TrimSpace(html.UnescapeString(sub[1]))
		label := stripHTML(sub[2])
		if label == "" {
			return href
		}
		if strings.HasPrefix(href, "http://") || strings.HasPrefix(href, "https://") {
			return fmt.Sprintf("[%s](%s)", label, href)
		}
		return label
	})

	s = inlineCodeRe.ReplaceAllStringFunc(s, func(match string) string {
		sub := inlineCodeRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		inner := stripHTML(sub[1])
		if inner == "" {
			return ""
		}
		return "`" + inner + "`"
	})

	s = listItemRe.ReplaceAllStringFunc(s, func(match string) string {
		sub := listItemRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return "\n"
		}
		item := stripHTMLPreserveMarkdown(sub[1])
		if item == "" {
			return ""
		}
		return "\n- " + item + "\n"
	})

	s = blockBreakRe.ReplaceAllString(s, "\n")
	s = htmlTagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)

	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		norm := strings.Join(strings.Fields(line), " ")
		cleaned = append(cleaned, norm)
	}
	out := strings.Join(cleaned, "\n")
	for i, blk := range codeBlocks {
		out = strings.ReplaceAll(out, fmt.Sprintf("@@FXZCODEBLOCK_%d@@", i), blk)
	}
	out = multiBlankRe.ReplaceAllString(out, "\n\n")
	return strings.TrimSpace(out)
}

func stripHTMLPreserveMarkdown(s string) string {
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
