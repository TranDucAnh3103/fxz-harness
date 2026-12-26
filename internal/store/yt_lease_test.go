package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestYouTubeSyncLease(t *testing.T) {
	ctx := context.Background()
	p := filepath.Join(t.TempDir(), "sync.db")
	a, e := Open(ctx, p)
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	b, e := Open(ctx, p)
	if e != nil {
		t.Fatal(e)
	}
	defer b.Close()
	release, e := a.ClaimYouTubeSync(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = b.ClaimYouTubeSync(ctx); !errors.Is(e, ErrYouTubeSyncBusy) {
		t.Fatalf("expected busy lease: %v", e)
	}
	release()
	done, e := b.ClaimYouTubeSync(ctx)
	if e != nil {
		t.Fatal(e)
	}
	done()

	for _, owner := range []string{"1234", "v2:1234"} {
		_, e := a.db.ExecContext(ctx, `INSERT INTO kv_state(key,value,updated_at)
VALUES('yt_sync_lease',?,strftime('%Y-%m-%dT%H:%M:%SZ','now','-7 minutes'))
ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, owner)
		if e != nil {
			t.Fatal(e)
		}
		done, e := b.ClaimYouTubeSync(ctx)
		if owner == "1234" {
			if !errors.Is(e, ErrYouTubeSyncBusy) {
				t.Fatalf("legacy lease may have a 30 minute runner, got %v", e)
			}
			continue
		}
		if e != nil {
			t.Fatalf("new lease should recover after the batch deadline: %v", e)
		}
		done()
	}
}
