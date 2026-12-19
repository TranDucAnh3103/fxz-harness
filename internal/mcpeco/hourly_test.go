package mcpeco

import (
	"context"
	"github.com/tranducanh3103/harness-agent/internal/store"
	"path/filepath"
	"testing"
	"time"
)

func TestHourlySyncPolicy(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "cron.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, x := range []struct {
		hour           int
		want           bool
		added, pending int
	}{
		{5, false, 0, 0}, {6, true, 0, 0}, {6, false, 0, 0}, {7, true, 0, 0}, {8, true, 0, 0}, {9, false, 0, 0}, {10, false, 0, 0}, {11, true, 0, 0}, {12, true, 1, 0}, {13, true, 0, 0}, {14, true, 0, 0}, {15, true, 0, 1}, {16, true, 0, 0}, {21, true, 1, 0}, {22, true, 0, 0}, {23, true, 0, 0}, {24, false, 0, 0}, {29, false, 0, 0}, {30, true, 0, 0},
	} {
		called := false
		_, err = hourlySync(ctx, st, time.Date(2026, 12, 19, x.hour, 0, 0, 0, time.FixedZone("ICT", 25200)), func() (SyncReport, error) {
			called = true
			return SyncReport{PlaylistsScanned: 2, ImportedCount: x.added, PendingRemaining: x.pending}, nil
		})
		if err != nil || called != x.want {
			t.Fatalf("hour %d called %v err %v", x.hour, called, err)
		}
	}
}
