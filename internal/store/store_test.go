package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestStoreWebhookDeduplication(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "test-agent.db")

	st, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open sqlite failed: %v", err)
	}
	defer func() { _ = st.Close() }()

	if err := st.Ping(ctx); err != nil {
		t.Fatalf("Ping failed: %v", err)
	}

	claimed, err := st.TryClaimWebhook(ctx, "github", "deliv-1", "github:owner/repo:pr:42:sha:abc", "pull_request.opened", "owner/repo", 42)
	if err != nil || !claimed {
		t.Fatalf("expected first claim true, got claimed=%v err=%v", claimed, err)
	}

	// Same delivery_id retry must be deduplicated.
	claimedRetry, err := st.TryClaimWebhook(ctx, "github", "deliv-1", "github:owner/repo:pr:42:sha:abc", "pull_request.opened", "owner/repo", 42)
	if err != nil || claimedRetry {
		t.Fatalf("expected retry claim false, got claimed=%v err=%v", claimedRetry, err)
	}

	// Different delivery_id but same PR+SHA within 10-minute window must be deduplicated.
	claimedWindow, err := st.TryClaimWebhook(ctx, "github", "deliv-2", "github:owner/repo:pr:42:sha:abc", "pull_request.review_requested", "owner/repo", 42)
	if err != nil || claimedWindow {
		t.Fatalf("expected window dedup false, got claimed=%v err=%v", claimedWindow, err)
	}

	if err := st.UpdateWebhookStatus(ctx, "github", "deliv-1", "completed", ""); err != nil {
		t.Fatalf("UpdateWebhookStatus failed: %v", err)
	}

	// Backdate deliv-1 to 11 minutes ago (ISO-8601 T...Z format): dedup window must expire.
	if _, err := st.db.ExecContext(ctx, `
		UPDATE webhook_events
		SET received_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now', '-11 minutes')
		WHERE delivery_id = 'deliv-1'`); err != nil {
		t.Fatalf("backdate received_at failed: %v", err)
	}
	claimedAfterWindow, err := st.TryClaimWebhook(ctx, "github", "deliv-3", "github:owner/repo:pr:42:sha:abc", "pull_request.review_requested", "owner/repo", 42)
	if err != nil || !claimedAfterWindow {
		t.Fatalf("expected claim true after 10m window expired, got claimed=%v err=%v", claimedAfterWindow, err)
	}

	// RecoverStuckWebhooks must transition queued deliv-3 to failed so restart does not lock it.
	recovered, err := st.RecoverStuckWebhooks(ctx)
	if err != nil || recovered != 1 {
		t.Fatalf("expected 1 recovered webhook, got %d err=%v", recovered, err)
	}
	claimedAfterRecover, err := st.TryClaimWebhook(ctx, "github", "deliv-4", "github:owner/repo:pr:42:sha:abc", "pull_request.opened", "owner/repo", 42)
	if err != nil || !claimedAfterRecover {
		t.Fatalf("expected claim true after stuck recovery, got claimed=%v err=%v", claimedAfterRecover, err)
	}
}

func TestStoreOutboxLifecycle(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "test-outbox.db"))
	if err != nil {
		t.Fatalf("Open sqlite failed: %v", err)
	}
	defer func() { _ = st.Close() }()

	id1, err := st.EnqueueOutbox(ctx, "chan-1", "msg 1", "github:repo#1")
	if err != nil || id1 <= 0 {
		t.Fatalf("EnqueueOutbox 1 failed: id=%d err=%v", id1, err)
	}
	id2, err := st.EnqueueOutbox(ctx, "chan-1", "msg 2", "github:repo#2")
	if err != nil || id2 <= 0 {
		t.Fatalf("EnqueueOutbox 2 failed: id=%d err=%v", id2, err)
	}

	due, err := st.ClaimDueOutbox(ctx, 10)
	if err != nil || len(due) != 2 {
		t.Fatalf("expected 2 due outbox items, got %d err=%v", len(due), err)
	}

	if err := st.MarkOutboxSent(ctx, id1); err != nil {
		t.Fatalf("MarkOutboxSent failed: %v", err)
	}
	if err := st.MarkOutboxRetryOrDead(ctx, id2, "discord 429", 60*time.Second); err != nil {
		t.Fatalf("MarkOutboxRetryOrDead failed: %v", err)
	}

	// id2 should now be scheduled in the future, so ClaimDueOutbox returns 0.
	dueAfter, err := st.ClaimDueOutbox(ctx, 10)
	if err != nil || len(dueAfter) != 0 {
		t.Fatalf("expected 0 due outbox items after backoff, got %d err=%v", len(dueAfter), err)
	}

	// Exhaust attempts up to max_attempts (5) -> status becomes 'dead'.
	for i := 0; i < 4; i++ {
		if err := st.MarkOutboxRetryOrDead(ctx, id2, "still failing", time.Second); err != nil {
			t.Fatalf("MarkOutboxRetryOrDead loop %d failed: %v", i, err)
		}
	}
	var status string
	if err := st.db.QueryRowContext(ctx, `SELECT status FROM notification_outbox WHERE id = ?`, id2).Scan(&status); err != nil {
		t.Fatalf("query status failed: %v", err)
	}
	if status != "dead" {
		t.Fatalf("expected status 'dead' after 5 failures, got %q", status)
	}
}

func TestStoreWatchPRCapAndNotes(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "test-state.db"))
	if err != nil {
		t.Fatalf("Open sqlite failed: %v", err)
	}
	defer func() { _ = st.Close() }()

	repo, err := st.WatchRepo(ctx, "https://github.com/TranDucAnh3103/fxz-harness.git")
	if err != nil || repo != "TranDucAnh3103/fxz-harness" {
		t.Fatalf("WatchRepo failed: repo=%q err=%v", repo, err)
	}
	repos, err := st.ListWatchedRepos(ctx)
	if err != nil || len(repos) != 1 {
		t.Fatalf("ListWatchedRepos failed: %+v err=%v", repos, err)
	}

	if _, err := st.WatchPR(ctx, "TranDucAnh3103/fxz-harness", 7); err != nil {
		t.Fatalf("WatchPR failed: %v", err)
	}
	if err := st.SetPRDailyLimit(ctx, 5); err != nil {
		t.Fatalf("SetPRDailyLimit failed: %v", err)
	}

	// 5 reviews allowed, 6th denied with notifyCap=true, 7th denied with notifyCap=false.
	for i := 1; i <= 5; i++ {
		allowed, count, notifyCap, err := st.CheckAndIncrementPRDailyReview(ctx, repo, 7, "2026-12-05", 5)
		if err != nil || !allowed || count != i || notifyCap {
			t.Fatalf("review %d expected allowed=true count=%d notifyCap=false, got allowed=%v count=%d notifyCap=%v err=%v",
				i, i, allowed, count, notifyCap, err)
		}
	}
	allowed6, count6, notifyCap6, err := st.CheckAndIncrementPRDailyReview(ctx, repo, 7, "2026-12-05", 5)
	if err != nil || allowed6 || count6 != 5 || !notifyCap6 {
		t.Fatalf("6th review expected allowed=false notifyCap=true, got allowed=%v count=%d notifyCap=%v err=%v",
			allowed6, count6, notifyCap6, err)
	}
	allowed7, _, notifyCap7, err := st.CheckAndIncrementPRDailyReview(ctx, repo, 7, "2026-12-05", 5)
	if err != nil || allowed7 || notifyCap7 {
		t.Fatalf("7th review expected allowed=false notifyCap=false, got allowed=%v notifyCap=%v err=%v",
			allowed7, notifyCap7, err)
	}

	if _, err := st.SaveNote(ctx, "study", "Lịch thi", "Thi môn IT201 tuần 12"); err != nil {
		t.Fatalf("SaveNote failed: %v", err)
	}
	notes, err := st.SearchNotes(ctx, "IT201")
	if err != nil || len(notes) != 1 || notes[0].Title != "Lịch thi" {
		t.Fatalf("SearchNotes failed: %+v err=%v", notes, err)
	}
}
