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

func TestBitableWikiResolutionAndStudySchedule(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","tenant_access_token":"tok_bitable","expire":7200}`))
		case "/open-apis/wiki/v2/spaces/get_node":
			_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"node":{"obj_type":"bitable","obj_token":"APP_OBJ_123"}}}`))
		case "/open-apis/bitable/v1/apps/APP_OBJ_123/tables":
			_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"items":[{"table_id":"tbld4Hu9QvsgH5J8","name":"Học kỳ IV"}]}}`))
		case "/open-apis/bitable/v1/apps/APP_OBJ_123/tables/tbld4Hu9QvsgH5J8/records":
			// 1764867600000 = 2025-12-05 00:00:00 ICT -> check exact ICT date via 2026-12-05 (1796428800000 = 2026-12-05 07:00 ICT)
			_, _ = w.Write([]byte(`{
				"code": 0,
				"msg": "success",
				"data": {
					"has_more": false,
					"items": [
						{"fields": {"Ngày đào tạo": 1796428800000, "Thứ": "Thứ 7", "Ca đào tạo": "07:00 - 10:00", "Môn học": "IT401", "Cơ sở đào tạo": "CS Thủ Đức", "Giảng đường": ["2E32"], "Tiến độ đào tạo": ["Buổi 05"], "Giảng viên LT": [{"name": "Thầy A"}]}},
						{"fields": {"Ngày đào tạo": 1751216400000, "Thứ": "Thứ 2", "Ca đào tạo": "07:00 - 10:00", "Môn học": "OLD101"}}
					]
				}
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	tm := NewTokenManager(ts.URL, "cli_123", "sec_456", ts.Client())
	client := NewClient(ts.URL, "primary", tm, ts.Client())
	client.ConfigureBitable("WIKI_TOK", "tbld4Hu9QvsgH5J8")

	tables, err := client.ListBitableTables(context.Background(), "")
	if err != nil || len(tables) != 1 || tables[0].TableID != "tbld4Hu9QvsgH5J8" {
		t.Fatalf("unexpected tables: %+v err=%v", tables, err)
	}

	sessions, tblID, err := client.GetStudySchedule(context.Background(), "2026-12-05", "2026-12-05", "", "")
	if err != nil {
		t.Fatalf("GetStudySchedule error: %v", err)
	}
	if tblID != "tbld4Hu9QvsgH5J8" || len(sessions) != 1 || sessions[0].Course != "IT401" || sessions[0].Campus != "CS Thủ Đức" {
		t.Fatalf("unexpected study sessions: %+v (table=%s)", sessions, tblID)
	}
}
