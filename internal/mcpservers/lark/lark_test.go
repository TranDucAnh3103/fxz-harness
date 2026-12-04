package lark

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestTokenCachingAndScheduleFiltering(t *testing.T) {
	var authCalls atomic.Int32

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			authCalls.Add(1)
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","tenant_access_token":"tok_abc","expire":7200}`))
		case "/open-apis/calendar/v4/calendars/primary/events":
			if r.Header.Get("Authorization") != "Bearer tok_abc" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{
				"code": 0,
				"msg": "success",
				"data": {
					"items": [
						{
							"event_id": "ev1",
							"summary": "Daily Standup",
							"status": "confirmed",
							"start_time": {"timestamp": "1764815400"},
							"end_time": {"timestamp": "1764817200"},
							"location": {"name": "Online"},
							"vchat": {"meeting_url": "https://vc.larksuite.com/j/123"}
						},
						{
							"event_id": "ev2",
							"summary": "Cancelled Sync",
							"status": "cancelled",
							"start_time": {"timestamp": "1764815400"},
							"end_time": {"timestamp": "1764817200"}
						}
					]
				}
			}`))
		case "/open-apis/task/v2/tasks":
			_, _ = w.Write([]byte(`{
				"code": 0,
				"msg": "success",
				"data": {
					"items": [{
						"guid": "t1",
						"summary": "Review PR #42",
						"completed_at": "0",
						"due": {"timestamp": "1764846000000"}
					}]
				}
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	tm := NewTokenManager(ts.URL, "cli_123", "sec_456", ts.Client())
	client := NewClient(ts.URL, "primary", tm, ts.Client())

	events, err := client.GetSchedule(context.Background(), "2026-12-04", "2026-12-04")
	if err != nil {
		t.Fatalf("GetSchedule error: %v", err)
	}
	if len(events) != 1 || events[0].EventID != "ev1" || events[0].MeetingURL == "" {
		t.Fatalf("unexpected filtered events: %+v", events)
	}

	tasks, err := client.ListTasks(context.Background(), false, 10)
	if err != nil {
		t.Fatalf("ListTasks error: %v", err)
	}
	if len(tasks) != 1 || tasks[0].TaskID != "t1" || tasks[0].IsCompleted {
		t.Fatalf("unexpected tasks: %+v", tasks)
	}

	if got := authCalls.Load(); got != 1 {
		t.Fatalf("expected cached token (1 auth call), got %d", got)
	}
}
