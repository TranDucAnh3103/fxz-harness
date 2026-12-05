package lark

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/pkg/textutil"
)

// BitableTable summarizes one table inside a Lark Bitable app.
type BitableTable struct {
	TableID string `json:"table_id"`
	Name    string `json:"name"`
}

// StudySession represents a normalized study schedule row from Lark Bitable.
type StudySession struct {
	Date       string `json:"date"`
	Weekday    string `json:"weekday,omitempty"`
	Session    string `json:"session,omitempty"`
	Course     string `json:"course"`
	Campus     string `json:"campus,omitempty"`
	Room       string `json:"room,omitempty"`
	Progress   string `json:"progress,omitempty"`
	LecturerLT string `json:"lecturer_lt,omitempty"`
	LecturerTH string `json:"lecturer_th,omitempty"`
	OnlineLink string `json:"online_link,omitempty"`
	Note       string `json:"note,omitempty"`
}

// ResolveWikiAppToken resolves a Lark Wiki node token into the underlying Bitable app_token (cached).
func (c *Client) ResolveWikiAppToken(ctx context.Context, wikiToken string) (string, error) {
	tok := strings.TrimSpace(wikiToken)
	if tok == "" {
		tok = c.wikiToken
	}
	if tok == "" {
		return "", errors.New("LARK_WIKI_TOKEN is not configured")
	}

	c.appTokMu.Lock()
	if cached, ok := c.appTokCache[tok]; ok && cached != "" {
		c.appTokMu.Unlock()
		return cached, nil
	}
	c.appTokMu.Unlock()

	endpoint := fmt.Sprintf("%s/open-apis/wiki/v2/spaces/get_node?token=%s", c.baseURL, url.QueryEscape(tok))
	body, err := c.doGet(ctx, endpoint)
	if err != nil {
		return "", err
	}

	var raw struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Node struct {
				ObjType  string `json:"obj_type"`
				ObjToken string `json:"obj_token"`
			} `json:"node"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return "", fmt.Errorf("decode lark wiki node: %w", err)
	}
	if raw.Code != 0 {
		return "", fmt.Errorf("lark wiki error (code=%d): %s", raw.Code, raw.Msg)
	}
	if raw.Data.Node.ObjToken == "" {
		return "", errors.New("lark wiki node missing obj_token")
	}

	c.appTokMu.Lock()
	c.appTokCache[tok] = raw.Data.Node.ObjToken
	c.appTokMu.Unlock()
	return raw.Data.Node.ObjToken, nil
}

// ListBitableTables lists all tables inside the configured Wiki Bitable app.
func (c *Client) ListBitableTables(ctx context.Context, wikiToken string) ([]BitableTable, error) {
	appToken, err := c.ResolveWikiAppToken(ctx, wikiToken)
	if err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("%s/open-apis/bitable/v1/apps/%s/tables?page_size=50", c.baseURL, url.PathEscape(appToken))
	body, err := c.doGet(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	var raw struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Items []struct {
				TableID string `json:"table_id"`
				Name    string `json:"name"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("decode lark bitable tables: %w", err)
	}
	if raw.Code != 0 {
		return nil, fmt.Errorf("lark bitable tables error (code=%d): %s", raw.Code, raw.Msg)
	}
	out := make([]BitableTable, 0, len(raw.Data.Items))
	for _, it := range raw.Data.Items {
		out = append(out, BitableTable{TableID: it.TableID, Name: it.Name})
	}
	return out, nil
}

// GetStudySchedule dynamically reads Lark Bitable records (independent of &view=) and filters by date range [startDate, endDate] ICT.
func (c *Client) GetStudySchedule(ctx context.Context, startDate, endDate, tableID, tableName string) ([]StudySession, string, error) {
	startT, err := time.ParseInLocation("2006-01-02", startDate, c.loc)
	if err != nil {
		return nil, "", fmt.Errorf("invalid start_date (expected YYYY-MM-DD): %w", err)
	}
	endT, err := time.ParseInLocation("2006-01-02", endDate, c.loc)
	if err != nil {
		return nil, "", fmt.Errorf("invalid end_date (expected YYYY-MM-DD): %w", err)
	}
	if endT.Before(startT) {
		return nil, "", fmt.Errorf("end_date %s precedes start_date %s", endDate, startDate)
	}
	if endT.Sub(startT) > 31*24*time.Hour {
		return nil, "", fmt.Errorf("date range cannot exceed 31 days")
	}

	appToken, err := c.ResolveWikiAppToken(ctx, "")
	if err != nil {
		return nil, "", err
	}

	targetTable := strings.TrimSpace(tableID)
	if targetTable == "" && strings.TrimSpace(tableName) != "" {
		tables, err := c.ListBitableTables(ctx, "")
		if err != nil {
			return nil, "", err
		}
		needle := strings.ToLower(strings.TrimSpace(tableName))
		for _, tb := range tables {
			if strings.Contains(strings.ToLower(tb.Name), needle) {
				targetTable = tb.TableID
				break
			}
		}
	}
	if targetTable == "" {
		targetTable = c.defaultTableID
	}
	if targetTable == "" {
		tables, err := c.ListBitableTables(ctx, "")
		if err != nil {
			return nil, "", err
		}
		if len(tables) == 0 {
			return nil, "", errors.New("no bitable tables found")
		}
		targetTable = tables[0].TableID
	}

	var sessions []StudySession
	pageToken := ""
	for page := 0; page < 10; page++ {
		u, err := url.Parse(fmt.Sprintf("%s/open-apis/bitable/v1/apps/%s/tables/%s/records",
			c.baseURL, url.PathEscape(appToken), url.PathEscape(targetTable)))
		if err != nil {
			return nil, "", err
		}
		q := u.Query()
		q.Set("page_size", "500")
		if pageToken != "" {
			q.Set("page_token", pageToken)
		}
		u.RawQuery = q.Encode()

		body, err := c.doGet(ctx, u.String())
		if err != nil {
			return nil, "", err
		}
		var raw struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
			Data struct {
				HasMore   bool   `json:"has_more"`
				PageToken string `json:"page_token"`
				Items     []struct {
					Fields map[string]any `json:"fields"`
				} `json:"items"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &raw); err != nil {
			return nil, "", fmt.Errorf("decode bitable records: %w", err)
		}
		if raw.Code != 0 {
			return nil, "", fmt.Errorf("lark bitable records error (code=%d): %s", raw.Code, raw.Msg)
		}

		for _, it := range raw.Data.Items {
			sess, ok := c.parseBitableStudyRow(it.Fields, startDate, endDate)
			if ok {
				sessions = append(sessions, sess)
			}
		}

		if !raw.Data.HasMore || raw.Data.PageToken == "" {
			break
		}
		pageToken = raw.Data.PageToken
	}

	sort.Slice(sessions, func(i, j int) bool {
		if sessions[i].Date != sessions[j].Date {
			return sessions[i].Date < sessions[j].Date
		}
		return sessions[i].Session < sessions[j].Session
	})
	return sessions, targetTable, nil
}

func (c *Client) parseBitableStudyRow(fields map[string]any, startDate, endDate string) (StudySession, bool) {
	dateStr := c.extractDateField(fields, "Ngày đào tạo")
	if dateStr == "" || dateStr < startDate || dateStr > endDate {
		return StudySession{}, false
	}

	return StudySession{
		Date:       dateStr,
		Weekday:    extractStringField(fields, "Thứ"),
		Session:    extractStringField(fields, "Ca đào tạo"),
		Course:     textutil.TruncateUTF8(extractStringField(fields, "Môn học"), 80),
		Campus:     extractStringField(fields, "Cơ sở đào tạo"),
		Room:       extractStringField(fields, "Giảng đường"),
		Progress:   extractStringField(fields, "Tiến độ đào tạo"),
		LecturerLT: extractPeopleField(fields, "Giảng viên LT"),
		LecturerTH: extractPeopleField(fields, "Giảng viên TH"),
		OnlineLink: extractLinkField(fields, "Link học online"),
		Note:       textutil.TruncateUTF8(extractStringField(fields, "Ghi chú"), 120),
	}, true
}

func (c *Client) extractDateField(fields map[string]any, key string) string {
	v, ok := fields[key]
	if !ok || v == nil {
		return ""
	}
	switch val := v.(type) {
	case float64:
		ms := int64(val)
		if ms <= 0 {
			return ""
		}
		if ms < 1e11 {
			return time.Unix(ms, 0).In(c.loc).Format("2006-01-02")
		}
		return time.UnixMilli(ms).In(c.loc).Format("2006-01-02")
	case string:
		if ms, err := strconv.ParseInt(strings.TrimSpace(val), 10, 64); err == nil && ms > 0 {
			return time.UnixMilli(ms).In(c.loc).Format("2006-01-02")
		}
		if len(val) >= 10 {
			return val[:10]
		}
	}
	return ""
}

func extractStringField(fields map[string]any, key string) string {
	v, ok := fields[key]
	if !ok || v == nil {
		return ""
	}
	switch val := v.(type) {
	case string:
		return strings.TrimSpace(val)
	case []any:
		parts := make([]string, 0, len(val))
		for _, item := range val {
			switch s := item.(type) {
			case string:
				if strings.TrimSpace(s) != "" {
					parts = append(parts, strings.TrimSpace(s))
				}
			case map[string]any:
				if txt, ok := s["text"].(string); ok && strings.TrimSpace(txt) != "" {
					parts = append(parts, strings.TrimSpace(txt))
				}
			}
		}
		return strings.Join(parts, ", ")
	case map[string]any:
		if txt, ok := val["text"].(string); ok {
			return strings.TrimSpace(txt)
		}
	}
	return ""
}

func extractPeopleField(fields map[string]any, key string) string {
	v, ok := fields[key]
	if !ok || v == nil {
		return ""
	}
	arr, ok := v.([]any)
	if !ok {
		return ""
	}
	names := make([]string, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if name, ok := m["name"].(string); ok && strings.TrimSpace(name) != "" {
			names = append(names, strings.TrimSpace(name))
		}
	}
	return strings.Join(names, ", ")
}

func extractLinkField(fields map[string]any, key string) string {
	v, ok := fields[key]
	if !ok || v == nil {
		return ""
	}
	switch val := v.(type) {
	case string:
		return strings.TrimSpace(val)
	case map[string]any:
		if link, ok := val["link"].(string); ok {
			return strings.TrimSpace(link)
		}
		if txt, ok := val["text"].(string); ok {
			return strings.TrimSpace(txt)
		}
	}
	return ""
}
