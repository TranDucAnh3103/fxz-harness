package jira

import (
	"encoding/json"
	"strings"

	"github.com/tranducanh3103/harness-agent/internal/pkg/textutil"
)

const (
	maxDescriptionBytes = 800
	maxCommentBytes     = 400
	maxCommentsReturned = 5
)

// CompactIssue is the token-efficient representation of a Jira issue returned to the LLM.
type CompactIssue struct {
	Key      string `json:"key"`
	Summary  string `json:"summary"`
	Type     string `json:"type,omitempty"`
	Status   string `json:"status"`
	Priority string `json:"priority,omitempty"`
	Assignee string `json:"assignee,omitempty"`
	DueDate  string `json:"due_date,omitempty"`
	Updated  string `json:"updated"`
	URL      string `json:"url"`
}

// CompactComment is a truncated comment entry.
type CompactComment struct {
	Author  string `json:"author"`
	Created string `json:"created"`
	Body    string `json:"body"`
}

// CompactIssueDetail adds truncated description and recent comments.
type CompactIssueDetail struct {
	CompactIssue
	Reporter       string           `json:"reporter,omitempty"`
	DescriptionMD  string           `json:"description_md,omitempty"`
	RecentComments []CompactComment `json:"recent_comments,omitempty"`
}

type rawSearchResponse struct {
	Total  int        `json:"total"`
	IsLast bool       `json:"isLast"`
	Issues []rawIssue `json:"issues"`
}

type rawIssue struct {
	Key    string `json:"key"`
	Fields struct {
		Summary     string          `json:"summary"`
		Updated     string          `json:"updated"`
		DueDate     string          `json:"duedate"`
		Description json.RawMessage `json:"description"`
		Status      *struct {
			Name string `json:"name"`
		} `json:"status"`
		Priority *struct {
			Name string `json:"name"`
		} `json:"priority"`
		IssueType *struct {
			Name string `json:"name"`
		} `json:"issuetype"`
		Assignee *struct {
			DisplayName string `json:"displayName"`
		} `json:"assignee"`
		Reporter *struct {
			DisplayName string `json:"displayName"`
		} `json:"reporter"`
		Comment *struct {
			Comments []struct {
				Created string          `json:"created"`
				Body    json.RawMessage `json:"body"`
				Author  *struct {
					DisplayName string `json:"displayName"`
				} `json:"author"`
			} `json:"comments"`
		} `json:"comment"`
	} `json:"fields"`
}

func toCompactIssue(baseURL string, raw rawIssue) CompactIssue {
	c := CompactIssue{
		Key:     raw.Key,
		Summary: raw.Fields.Summary,
		DueDate: raw.Fields.DueDate,
		Updated: trimTimestamp(raw.Fields.Updated),
		URL:     strings.TrimRight(baseURL, "/") + "/browse/" + raw.Key,
	}
	if raw.Fields.Status != nil {
		c.Status = raw.Fields.Status.Name
	}
	if raw.Fields.Priority != nil {
		c.Priority = raw.Fields.Priority.Name
	}
	if raw.Fields.IssueType != nil {
		c.Type = raw.Fields.IssueType.Name
	}
	if raw.Fields.Assignee != nil {
		c.Assignee = raw.Fields.Assignee.DisplayName
	}
	return c
}

func toCompactIssueDetail(baseURL string, raw rawIssue) CompactIssueDetail {
	d := CompactIssueDetail{
		CompactIssue:  toCompactIssue(baseURL, raw),
		DescriptionMD: textutil.TruncateUTF8(ADFToText(raw.Fields.Description), maxDescriptionBytes),
	}
	if raw.Fields.Reporter != nil {
		d.Reporter = raw.Fields.Reporter.DisplayName
	}
	if raw.Fields.Comment != nil && len(raw.Fields.Comment.Comments) > 0 {
		all := raw.Fields.Comment.Comments
		start := 0
		if len(all) > maxCommentsReturned {
			start = len(all) - maxCommentsReturned
		}
		for _, cm := range all[start:] {
			author := "unknown"
			if cm.Author != nil && cm.Author.DisplayName != "" {
				author = cm.Author.DisplayName
			}
			d.RecentComments = append(d.RecentComments, CompactComment{
				Author:  author,
				Created: trimTimestamp(cm.Created),
				Body:    textutil.TruncateUTF8(ADFToText(cm.Body), maxCommentBytes),
			})
		}
	}
	return d
}

func trimTimestamp(ts string) string {
	if len(ts) >= 16 {
		return strings.ReplaceAll(ts[:16], "T", " ")
	}
	return ts
}

type adfNode struct {
	Type    string    `json:"type"`
	Text    string    `json:"text"`
	Content []adfNode `json:"content"`
	Attrs   struct {
		Level int    `json:"level"`
		URL   string `json:"url"`
	} `json:"attrs"`
}

// ADFToText converts Atlassian Document Format JSON (or a plain JSON string) into compact plain text.
func ADFToText(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var plain string
	if err := json.Unmarshal(raw, &plain); err == nil {
		return strings.TrimSpace(plain)
	}
	var root adfNode
	if err := json.Unmarshal(raw, &root); err != nil {
		return ""
	}
	var b strings.Builder
	renderADF(&b, root)
	return strings.TrimSpace(b.String())
}

func renderADF(b *strings.Builder, n adfNode) {
	switch n.Type {
	case "text":
		b.WriteString(n.Text)
		return
	case "hardBreak":
		b.WriteByte('\n')
		return
	case "heading":
		if n.Attrs.Level > 0 && n.Attrs.Level <= 6 {
			b.WriteString(strings.Repeat("#", n.Attrs.Level))
			b.WriteByte(' ')
		}
	case "listItem":
		b.WriteString("- ")
	case "codeBlock":
		b.WriteString("```\n")
	case "mention":
		b.WriteString("@user")
		return
	case "inlineCard":
		if n.Attrs.URL != "" {
			b.WriteString(n.Attrs.URL)
		}
		return
	}

	for _, child := range n.Content {
		renderADF(b, child)
	}

	switch n.Type {
	case "paragraph", "heading", "listItem":
		b.WriteByte('\n')
	case "codeBlock":
		if !strings.HasSuffix(b.String(), "\n") {
			b.WriteByte('\n')
		}
		b.WriteString("```\n")
	}
}
