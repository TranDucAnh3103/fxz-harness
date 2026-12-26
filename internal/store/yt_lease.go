package store

import (
	"context"
	"errors"
	"strconv"
	"time"
)

// ErrYouTubeSyncBusy indicates an existing sync holds the shared lease.
var ErrYouTubeSyncBusy = errors.New("đang đồng bộ YouTube")

// ClaimYouTubeSync serializes manual and scheduled imports across processes.
// The lease outlives the scan deadline and recovers after a process crash.
func (s *Store) ClaimYouTubeSync(ctx context.Context) (func(), error) {
	owner := "v2:" + strconv.FormatInt(time.Now().UnixNano(), 10)
	res, err := s.db.ExecContext(ctx, `INSERT INTO kv_state(key,value) VALUES('yt_sync_lease',?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now')
WHERE updated_at < strftime('%Y-%m-%dT%H:%M:%SZ','now',
 CASE WHEN kv_state.value LIKE 'v2:%' THEN '-6 minutes' ELSE '-31 minutes' END)`, owner)
	if err != nil {
		return nil, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, ErrYouTubeSyncBusy
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = s.db.ExecContext(ctx, "DELETE FROM kv_state WHERE key='yt_sync_lease' AND value=?", owner)
	}, nil
}
