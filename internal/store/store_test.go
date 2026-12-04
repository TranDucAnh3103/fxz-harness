package store

import (
	"context"
	"path/filepath"
	"testing"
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
}
