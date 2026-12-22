package store

import (
	"context"
	"fmt"
	"time"
)

// ClaimYouTubeSync serializes manual and scheduled imports across processes.
// The lease outlives the scan deadline and recovers after a process crash.
func (s *Store) ClaimYouTubeSync(ctx context.Context) (func(), error) {
	owner := time.Now().UnixNano()
	res, err := s.db.ExecContext(ctx, `INSERT INTO kv_state(key,value) VALUES('yt_sync_lease',?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now')
WHERE updated_at < strftime('%Y-%m-%dT%H:%M:%SZ','now','-31 minutes')`, owner)
	if err != nil {
		return nil, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, fmt.Errorf("đang đồng bộ YouTube, bỏ qua lượt chạy đồng thời")
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = s.db.ExecContext(ctx, "DELETE FROM kv_state WHERE key='yt_sync_lease' AND value=?", owner)
	}, nil
}
