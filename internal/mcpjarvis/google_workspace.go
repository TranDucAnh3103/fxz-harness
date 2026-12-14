package mcpjarvis

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/pkg/httputil"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

type GoogleWorkspaceClient struct {
	vault *vault.Vault
	http  *http.Client

	tokMu     sync.Mutex
	cachedTok string
	tokExpiry time.Time
}

func NewGoogleWorkspaceClient(v *vault.Vault) *GoogleWorkspaceClient {
	return &GoogleWorkspaceClient{
		vault: v,
		http:  httputil.NewLowMemClient(20 * time.Second),
	}
}

func (g *GoogleWorkspaceClient) invalidateToken() {
	g.tokMu.Lock()
	g.cachedTok = ""
	g.tokExpiry = time.Time{}
	g.tokMu.Unlock()
}

func (g *GoogleWorkspaceClient) accessToken(ctx context.Context) (string, error) {
	if g.vault == nil {
		return "", errors.New("vault chưa khởi tạo")
	}
	g.tokMu.Lock()
	if g.cachedTok != "" && time.Now().Add(2*time.Minute).Before(g.tokExpiry) {
		tok := g.cachedTok
		g.tokMu.Unlock()
		return tok, nil
	}
	g.tokMu.Unlock()

	cfg, err := g.vault.GetGoogleWorkspaceOAuth()
	if err != nil || cfg.RefreshToken == "" || cfg.ClientID == "" || cfg.ClientSecret == "" {
		return "", errors.New("chưa kết nối Gmail, Google Calendar & YouTube — hãy chạy lệnh `/google-connect` trên Discord để cấp quyền OAuth 2.0")
	}
	form := url.Values{}
	form.Set("client_id", cfg.ClientID)
	form.Set("client_secret", cfg.ClientSecret)
	form.Set("refresh_token", cfg.RefreshToken)
	form.Set("grant_type", "refresh_token")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://oauth2.googleapis.com/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := g.http.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(raw))
		if strings.Contains(strings.ToLower(msg), "invalid_grant") {
			return "", errors.New("refresh token Google đã hết hạn hoặc bị thu hồi (invalid_grant) — hãy chạy /google-connect trên Discord để cấp lại")
		}
		return "", fmt.Errorf("google oauth refresh HTTP %d: %s", resp.StatusCode, msg)
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.AccessToken == "" {
		return "", errors.New("không nhận được google access_token")
	}
	ttl := time.Duration(out.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = 50 * time.Minute
	}
	g.tokMu.Lock()
	g.cachedTok = out.AccessToken
	g.tokExpiry = time.Now().Add(ttl)
	g.tokMu.Unlock()
	return out.AccessToken, nil
}

func (g *GoogleWorkspaceClient) doAPI(ctx context.Context, method, fullURL string, body any) ([]byte, error) {
	var bodyBytes []byte
	if body != nil {
		bodyBytes, _ = json.Marshal(body)
	}
	attempt := func() ([]byte, int, error) {
		tok, err := g.accessToken(ctx)
		if err != nil {
			return nil, 0, err
		}
		var rdr io.Reader
		if bodyBytes != nil {
			rdr = bytes.NewReader(bodyBytes)
		}
		req, err := http.NewRequestWithContext(ctx, method, fullURL, rdr)
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		if bodyBytes != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := g.http.Do(req)
		if err != nil {
			return nil, 0, err
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
		return raw, resp.StatusCode, nil
	}

	raw, status, err := attempt()
	if err != nil {
		return nil, err
	}
	if status == http.StatusUnauthorized {
		g.invalidateToken()
		raw, status, err = attempt()
		if err != nil {
			return nil, err
		}
	}
	if status >= 300 {
		return nil, fmt.Errorf("google api %s HTTP %d: %s", method, status, strings.TrimSpace(string(raw)))
	}
	return raw, nil
}

// --- Gmail ---

func (g *GoogleWorkspaceClient) GmailSearch(ctx context.Context, query string, maxResults int) ([]map[string]any, error) {
	if maxResults <= 0 || maxResults > 15 {
		maxResults = 8
	}
	q := url.Values{}
	q.Set("maxResults", fmt.Sprintf("%d", maxResults))
	if strings.TrimSpace(query) != "" {
		q.Set("q", strings.TrimSpace(query))
	}
	raw, err := g.doAPI(ctx, http.MethodGet, "https://gmail.googleapis.com/gmail/v1/users/me/messages?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	var list struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(raw, &list)
	if len(list.Messages) == 0 {
		return []map[string]any{}, nil
	}

	// Fetch message metadata concurrently (bounded to 4 workers) reusing the cached OAuth token.
	items := make([]map[string]any, len(list.Messages))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	var errMu sync.Mutex
	var firstErr error
	for idx, m := range list.Messages {
		wg.Add(1)
		go func(i int, msgID string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			metaRaw, err := g.doAPI(ctx, http.MethodGet,
				"https://gmail.googleapis.com/gmail/v1/users/me/messages/"+url.PathEscape(msgID)+"?format=metadata&metadataHeaders=Subject&metadataHeaders=From&metadataHeaders=Date",
				nil)
			if err != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
				return
			}
			var msg struct {
				ID      string `json:"id"`
				Snippet string `json:"snippet"`
				Payload struct {
					Headers []struct {
						Name  string `json:"name"`
						Value string `json:"value"`
					} `json:"headers"`
				} `json:"payload"`
			}
			_ = json.Unmarshal(metaRaw, &msg)
			item := map[string]any{
				"id":      msg.ID,
				"snippet": msg.Snippet,
			}
			for _, h := range msg.Payload.Headers {
				switch strings.ToLower(h.Name) {
				case "subject":
					item["subject"] = h.Value
				case "from":
					item["from"] = h.Value
				case "date":
					item["date"] = h.Value
				}
			}
			items[i] = item
		}(idx, m.ID)
	}
	wg.Wait()

	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		if it != nil {
			out = append(out, it)
		}
	}
	if len(out) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}

func (g *GoogleWorkspaceClient) GmailRead(ctx context.Context, messageID string) (map[string]any, error) {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return nil, errors.New("message_id là bắt buộc")
	}
	raw, err := g.doAPI(ctx, http.MethodGet, "https://gmail.googleapis.com/gmail/v1/users/me/messages/"+url.PathEscape(messageID)+"?format=full", nil)
	if err != nil {
		return nil, err
	}
	var msg map[string]any
	if err := json.Unmarshal(raw, &msg); err != nil {
		return nil, err
	}
	payload, _ := msg["payload"].(map[string]any)
	headers := make(map[string]string)
	if hdrs, ok := payload["headers"].([]any); ok {
		for _, it := range hdrs {
			if hm, ok := it.(map[string]any); ok {
				n, _ := hm["name"].(string)
				v, _ := hm["value"].(string)
				switch strings.ToLower(n) {
				case "subject", "from", "to", "date":
					headers[strings.ToLower(n)] = v
				}
			}
		}
	}
	bodyText := extractGmailBody(payload)
	return map[string]any{
		"id":      messageID,
		"subject": headers["subject"],
		"from":    headers["from"],
		"to":      headers["to"],
		"date":    headers["date"],
		"snippet": msg["snippet"],
		"body":    trimToChars(bodyText, 5000),
	}, nil
}

func (g *GoogleWorkspaceClient) GmailSend(ctx context.Context, to, subject, body string, draftOnly bool) (map[string]any, error) {
	to = strings.TrimSpace(to)
	subject = strings.TrimSpace(subject)
	if to == "" || subject == "" {
		return nil, errors.New("to và subject là bắt buộc")
	}
	if strings.ContainsAny(to, "\r\n") || strings.ContainsAny(subject, "\r\n") {
		return nil, errors.New("to và subject không được chứa ký tự xuống dòng")
	}
	mimeMsg := fmt.Sprintf("To: %s\r\nSubject: =?UTF-8?B?%s?=\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=\"UTF-8\"\r\n\r\n%s",
		to, base64.StdEncoding.EncodeToString([]byte(subject)), body)
	encoded := base64.RawURLEncoding.EncodeToString([]byte(mimeMsg))

	var (
		raw []byte
		err error
	)
	if draftOnly {
		raw, err = g.doAPI(ctx, http.MethodPost, "https://gmail.googleapis.com/gmail/v1/users/me/drafts", map[string]any{
			"message": map[string]string{"raw": encoded},
		})
	} else {
		raw, err = g.doAPI(ctx, http.MethodPost, "https://gmail.googleapis.com/gmail/v1/users/me/messages/send", map[string]string{
			"raw": encoded,
		})
	}
	if err != nil {
		return nil, err
	}
	out := make(map[string]any)
	_ = json.Unmarshal(raw, &out)
	out["draft_only"] = draftOnly
	return out, nil
}

func extractGmailBody(part map[string]any) string {
	if part == nil {
		return ""
	}
	mimeType, _ := part["mimeType"].(string)
	if body, ok := part["body"].(map[string]any); ok {
		if data, ok := body["data"].(string); ok && data != "" {
			if b, err := base64.RawURLEncoding.DecodeString(data); err == nil {
				s := string(b)
				if strings.Contains(strings.ToLower(mimeType), "html") {
					return stripHTML(s)
				}
				return s
			}
		}
	}
	if parts, ok := part["parts"].([]any); ok {
		var htmlFallback string
		for _, it := range parts {
			pm, ok := it.(map[string]any)
			if !ok {
				continue
			}
			mt, _ := pm["mimeType"].(string)
			txt := extractGmailBody(pm)
			if strings.HasPrefix(strings.ToLower(mt), "text/plain") && strings.TrimSpace(txt) != "" {
				return txt
			}
			if htmlFallback == "" && strings.TrimSpace(txt) != "" {
				htmlFallback = txt
			}
		}
		return htmlFallback
	}
	return ""
}

// --- Google Calendar ---

func (g *GoogleWorkspaceClient) CalendarListEvents(ctx context.Context, days int, query string) ([]map[string]any, error) {
	if days <= 0 || days > 30 {
		days = 7
	}
	now := time.Now()
	end := now.Add(time.Duration(days) * 24 * time.Hour)
	q := url.Values{}
	q.Set("timeMin", now.Format(time.RFC3339))
	q.Set("timeMax", end.Format(time.RFC3339))
	q.Set("singleEvents", "true")
	q.Set("orderBy", "startTime")
	q.Set("maxResults", "20")
	if strings.TrimSpace(query) != "" {
		q.Set("q", strings.TrimSpace(query))
	}
	raw, err := g.doAPI(ctx, http.MethodGet, "https://www.googleapis.com/calendar/v3/calendars/primary/events?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Items []struct {
			ID          string `json:"id"`
			Summary     string `json:"summary"`
			Description string `json:"description"`
			Location    string `json:"location"`
			HtmlLink    string `json:"htmlLink"`
			Start       struct {
				DateTime string `json:"dateTime"`
				Date     string `json:"date"`
			} `json:"start"`
			End struct {
				DateTime string `json:"dateTime"`
				Date     string `json:"date"`
			} `json:"end"`
		} `json:"items"`
	}
	_ = json.Unmarshal(raw, &payload)
	out := make([]map[string]any, 0, len(payload.Items))
	for _, ev := range payload.Items {
		start := ev.Start.DateTime
		if start == "" {
			start = ev.Start.Date
		}
		endStr := ev.End.DateTime
		if endStr == "" {
			endStr = ev.End.Date
		}
		out = append(out, map[string]any{
			"id":          ev.ID,
			"summary":     ev.Summary,
			"start":       start,
			"end":         endStr,
			"location":    ev.Location,
			"description": trimToChars(ev.Description, 300),
			"link":        ev.HtmlLink,
		})
	}
	return out, nil
}

func (g *GoogleWorkspaceClient) CalendarCreateEvent(ctx context.Context, summary, startRFC3339, endRFC3339, description, location string) (map[string]any, error) {
	summary = strings.TrimSpace(summary)
	if summary == "" || strings.TrimSpace(startRFC3339) == "" {
		return nil, errors.New("summary và start_time (RFC3339, vd: 2026-12-07T09:00:00+07:00) là bắt buộc")
	}
	if strings.TrimSpace(endRFC3339) == "" {
		if st, err := time.Parse(time.RFC3339, startRFC3339); err == nil {
			endRFC3339 = st.Add(1 * time.Hour).Format(time.RFC3339)
		} else {
			return nil, fmt.Errorf("start_time không đúng chuẩn RFC3339: %w", err)
		}
	}
	ev := map[string]any{
		"summary":     summary,
		"description": description,
		"location":    location,
		"start":       map[string]string{"dateTime": startRFC3339, "timeZone": "Asia/Ho_Chi_Minh"},
		"end":         map[string]string{"dateTime": endRFC3339, "timeZone": "Asia/Ho_Chi_Minh"},
	}
	raw, err := g.doAPI(ctx, http.MethodPost, "https://www.googleapis.com/calendar/v3/calendars/primary/events", ev)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out, nil
}
