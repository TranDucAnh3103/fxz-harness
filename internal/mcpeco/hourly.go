package mcpeco

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/store"
)

type hourlyState struct {
	Last        int64 `json:"last_hour"`
	Empty       int   `json:"empty"`
	RestThrough int64 `json:"rest_through"`
}

func hourlySync(ctx context.Context, st *store.Store, now time.Time, run func() (SyncReport, error)) (string, error) {
	const key = "wavelink_hourly_v1"
	if now.In(time.FixedZone("ICT", 7*3600)).Hour() < 6 {
		return `{"skipped":"night"}`, nil
	}
	hour := now.Unix() / 3600
	raw, err := st.GetKV(ctx, key)
	if err != nil {
		return "", err
	}
	var state hourlyState
	if raw != "" {
		if err = json.Unmarshal([]byte(raw), &state); err != nil {
			return "", err
		}
	}
	if hour <= state.Last || hour <= state.RestThrough {
		return `{"skipped":"rest_or_already_run"}`, nil
	}
	state.Last = hour
	save := func() error { b, _ := json.Marshal(state); return st.SetKV(ctx, key, string(b)) }
	if err = save(); err != nil {
		return "", err
	}
	r, err := run()
	if errors.Is(err, store.ErrYouTubeSyncBusy) {
		state.Empty = 0
		if saveErr := save(); saveErr != nil {
			return "", saveErr
		}
		return `{"skipped":"busy","status":"busy"}`, nil
	}
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return "", err
	}
	if r.Status(err) != "completed" || r.ImportedCount > 0 {
		state.Empty = 0
	} else {
		state.Empty++
		if state.Empty >= 3 {
			state.Empty = 0
			state.RestThrough = hour + 2
		}
	}
	if saveErr := save(); saveErr != nil {
		return "", saveErr
	}
	return marshalJSON(map[string]any{"status": r.Status(err), "playlists_scanned": r.PlaylistsScanned, "imported_count": r.ImportedCount, "pending_remaining": r.PendingRemaining, "failed_count": r.FailedCount, "playlist_errors": r.PlaylistErrors, "coverage_warnings": r.CoverageWarnings, "results": r.Results})
}
