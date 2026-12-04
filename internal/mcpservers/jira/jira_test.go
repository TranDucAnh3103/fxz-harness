package jira

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestADFToText(t *testing.T) {
	raw := json.RawMessage(`{
		"type": "doc",
		"version": 1,
		"content": [
			{"type":"heading","attrs":{"level":2},"content":[{"type":"text","text":"Overview"}]},
			{"type":"paragraph","content":[{"type":"text","text":"Fix timeout on "},{"type":"text","text":"homeserver"}]},
			{"type":"bulletList","content":[
				{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"Step 1"}]}]},
				{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"Step 2"}]}]}
			]}
		]
	}`)

	got := ADFToText(raw)
	if !strings.Contains(got, "## Overview") || !strings.Contains(got, "Fix timeout on homeserver") || !strings.Contains(got, "- Step 1") {
		t.Fatalf("unexpected ADF conversion:\n%s", got)
	}
}

func TestClientSearchAndDetailPreFilter(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/rest/api/3/search/jql":
			if r.URL.Query().Get("fields") == "" {
				t.Fatalf("expected compact fields projection query param")
			}
			_, _ = w.Write([]byte(`{
				"total": 1,
				"issues": [{
					"key": "HA-42",
					"fields": {
						"summary": "Implement MCP filter",
						"updated": "2026-12-04T09:15:30.000+0700",
						"duedate": "2026-12-05",
						"status": {"name": "In Progress"},
						"priority": {"name": "High"},
						"issuetype": {"name": "Task"},
						"assignee": {"displayName": "Stephen"},
						"customfield_10099": "huge unused metadata"
					}
				}]
			}`))
		case r.URL.Path == "/rest/api/3/issue/HA-42":
			longDesc := strings.Repeat("a", 1200)
			_, _ = w.Write([]byte(`{
				"key": "HA-42",
				"fields": {
					"summary": "Implement MCP filter",
					"updated": "2026-12-04T09:15:30.000+0700",
					"status": {"name": "In Progress"},
					"reporter": {"displayName": "Lead"},
					"description": "` + longDesc + `",
					"comment": {
						"comments": [
							{"created": "2026-12-04T08:00:00.000+0700", "author": {"displayName": "A"}, "body": "c1"},
							{"created": "2026-12-04T08:01:00.000+0700", "author": {"displayName": "B"}, "body": "c2"},
							{"created": "2026-12-04T08:02:00.000+0700", "author": {"displayName": "C"}, "body": "c3"},
							{"created": "2026-12-04T08:03:00.000+0700", "author": {"displayName": "D"}, "body": "c4"},
							{"created": "2026-12-04T08:04:00.000+0700", "author": {"displayName": "E"}, "body": "c5"},
							{"created": "2026-12-04T08:05:00.000+0700", "author": {"displayName": "F"}, "body": "c6"}
						]
					}
				}
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	client := NewClient(ts.URL, "dev@example.com", "secret", ts.Client())

	res, err := client.SearchJQL(context.Background(), "assignee = currentUser()", 10)
	if err != nil {
		t.Fatalf("SearchJQL error: %v", err)
	}
	if len(res.Issues) != 1 || res.Issues[0].Key != "HA-42" || res.Issues[0].Updated != "2026-12-04 09:15" {
		t.Fatalf("unexpected compact search result: %+v", res)
	}

	detail, err := client.GetIssueDetail(context.Background(), "HA-42")
	if err != nil {
		t.Fatalf("GetIssueDetail error: %v", err)
	}
	if len(detail.DescriptionMD) > maxDescriptionBytes {
		t.Fatalf("expected description <= %d bytes, got %d", maxDescriptionBytes, len(detail.DescriptionMD))
	}
	if len(detail.RecentComments) != 5 || detail.RecentComments[0].Body != "c2" {
		t.Fatalf("expected last 5 comments starting at c2, got %+v", detail.RecentComments)
	}
}
