package store

import (
	"context"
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
	if _, e = b.ClaimYouTubeSync(ctx); e == nil {
		t.Fatal("overlapping import allowed")
	}
	release()
	done, e := b.ClaimYouTubeSync(ctx)
	if e != nil {
		t.Fatal(e)
	}
	done()
}
