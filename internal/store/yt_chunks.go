package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// DefaultYTChunkCapacity defines how many videos fill a tracked playlist chunk before it can be sealed and skipped.
const DefaultYTChunkCapacity = 10

// PlaylistChunk tracks a fixed-size batch (default 10 videos) inside a watched YouTube playlist.
// Skip is only enabled once the chunk is completely filled (video_count >= capacity) AND every video is synced/skipped.
type PlaylistChunk struct {
	PlaylistID  string `json:"playlist_id"`
	ChunkIndex  int    `json:"chunk_index"`
	Capacity    int    `json:"capacity"`
	VideoCount  int    `json:"video_count"`
	SyncedCount int    `json:"synced_count"`
	Skip        bool   `json:"skip"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

// PlaylistChunkItem represents one video slot inside a PlaylistChunk.
type PlaylistChunkItem struct {
	PlaylistID      string `json:"playlist_id"`
	ChunkIndex      int    `json:"chunk_index"`
	SlotIndex       int    `json:"slot_index"`
	VideoID         string `json:"video_id"`
	Title           string `json:"title"`
	ChannelTitle    string `json:"channel_title"`
	URL             string `json:"url"`
	Status          string `json:"status"` // pending | imported | duplicate | failed
	WaveLinkAudioID int64  `json:"wavelink_audio_id"`
	AddedAt         string `json:"added_at"`
	UpdatedAt       string `json:"updated_at"`
}

// AssignVideosToPlaylistChunks appends unseen videos from items into existing open chunks (< capacity)
// or allocates new chunks when all existing chunks are full.
func (s *Store) AssignVideosToPlaylistChunks(ctx context.Context, playlistID string, items []PlaylistChunkItem, capacity int) (int, error) {
	pid, err := NormalizePlaylistID(playlistID)
	if err != nil {
		return 0, err
	}
	if capacity <= 0 {
		capacity = DefaultYTChunkCapacity
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin chunk assign tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	known := make(map[string]bool)
	kRows, err := tx.QueryContext(ctx, `SELECT video_id FROM yt_playlist_chunk_items WHERE playlist_id = ?`, pid)
	if err != nil {
		return 0, fmt.Errorf("query existing chunk items: %w", err)
	}
	for kRows.Next() {
		var vid string
		if err := kRows.Scan(&vid); err != nil {
			_ = kRows.Close()
			return 0, err
		}
		known[vid] = true
	}
	if err := kRows.Err(); err != nil {
		_ = kRows.Close()
		return 0, err
	}
	_ = kRows.Close()

	// Filter new unseen items while deduplicating within items itself.
	var toAssign []PlaylistChunkItem
	for _, it := range items {
		vid := strings.TrimSpace(it.VideoID)
		if vid == "" || known[vid] {
			continue
		}
		known[vid] = true
		it.VideoID = vid
		toAssign = append(toAssign, it)
	}
	if len(toAssign) == 0 {
		return 0, nil
	}

	type openChunk struct {
		chunkIndex int
		capacity   int
		videoCount int
		nextSlot   int
	}
	var open []openChunk
	var maxChunkIdx int

	cRows, err := tx.QueryContext(ctx, `
		SELECT c.chunk_index, c.capacity, c.video_count, COALESCE(MAX(i.slot_index), -1) + 1
		FROM yt_playlist_chunks c
		LEFT JOIN yt_playlist_chunk_items i
		  ON i.playlist_id = c.playlist_id AND i.chunk_index = c.chunk_index
		WHERE c.playlist_id = ?
		GROUP BY c.chunk_index, c.capacity, c.video_count
		ORDER BY c.chunk_index ASC`, pid)
	if err != nil {
		return 0, fmt.Errorf("query playlist chunks: %w", err)
	}
	for cRows.Next() {
		var idx, capVal, vcnt, nslot int
		if err := cRows.Scan(&idx, &capVal, &vcnt, &nslot); err != nil {
			_ = cRows.Close()
			return 0, err
		}
		if idx > maxChunkIdx {
			maxChunkIdx = idx
		}
		if capVal <= 0 {
			capVal = capacity
		}
		if vcnt < capVal {
			open = append(open, openChunk{
				chunkIndex: idx,
				capacity:   capVal,
				videoCount: vcnt,
				nextSlot:   nslot,
			})
		}
	}
	if err := cRows.Err(); err != nil {
		_ = cRows.Close()
		return 0, err
	}
	_ = cRows.Close()

	openCursor := 0
	dirtyChunks := make(map[int]bool)
	assigned := 0

	for _, it := range toAssign {
		for openCursor < len(open) && open[openCursor].videoCount >= open[openCursor].capacity {
			openCursor++
		}
		var targetIdx, slotIdx int
		if openCursor < len(open) {
			targetIdx = open[openCursor].chunkIndex
			slotIdx = open[openCursor].nextSlot
			open[openCursor].nextSlot++
			open[openCursor].videoCount++
		} else {
			maxChunkIdx++
			targetIdx = maxChunkIdx
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO yt_playlist_chunks(playlist_id, chunk_index, capacity, video_count, synced_count, skip)
				VALUES (?, ?, ?, 0, 0, 0)`, pid, targetIdx, capacity); err != nil {
				return 0, fmt.Errorf("create chunk %d: %w", targetIdx, err)
			}
			open = append(open, openChunk{
				chunkIndex: targetIdx,
				capacity:   capacity,
				videoCount: 1,
				nextSlot:   1,
			})
			openCursor = len(open) - 1
			slotIdx = 0
		}

		videoURL := strings.TrimSpace(it.URL)
		if videoURL == "" {
			videoURL = "https://www.youtube.com/watch?v=" + it.VideoID
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO yt_playlist_chunk_items(playlist_id, chunk_index, slot_index, video_id, title, channel_title, url, status, wavelink_audio_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', 0)`,
			pid, targetIdx, slotIdx, it.VideoID, strings.TrimSpace(it.Title), strings.TrimSpace(it.ChannelTitle), videoURL); err != nil {
			return 0, fmt.Errorf("insert chunk item %s: %w", it.VideoID, err)
		}
		dirtyChunks[targetIdx] = true
		assigned++
	}

	for chunkIdx := range dirtyChunks {
		if _, err := recomputeChunkTx(ctx, tx, pid, chunkIdx); err != nil {
			return 0, err
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit chunk assign tx: %w", err)
	}
	return assigned, nil
}

// ListPlaylistChunks returns chunks for playlistID ordered by chunk_index ASC.
// If onlyActive is true, sealed chunks (skip=1) are omitted.
func (s *Store) ListPlaylistChunks(ctx context.Context, playlistID string, onlyActive bool) ([]PlaylistChunk, error) {
	pid, err := NormalizePlaylistID(playlistID)
	if err != nil {
		return nil, err
	}
	q := `SELECT playlist_id, chunk_index, capacity, video_count, synced_count, skip, created_at, updated_at
		FROM yt_playlist_chunks
		WHERE playlist_id = ?`
	if onlyActive {
		q += ` AND skip = 0`
	}
	q += ` ORDER BY chunk_index ASC`

	rows, err := s.db.QueryContext(ctx, q, pid)
	if err != nil {
		return nil, fmt.Errorf("list playlist chunks: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []PlaylistChunk
	for rows.Next() {
		var c PlaylistChunk
		var skipInt int
		if err := rows.Scan(&c.PlaylistID, &c.ChunkIndex, &c.Capacity, &c.VideoCount, &c.SyncedCount, &skipInt, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan playlist chunk: %w", err)
		}
		c.Skip = skipInt != 0
		out = append(out, c)
	}
	return out, rows.Err()
}

// ListPlaylistChunkItems returns items belonging to a specific chunk ordered by slot_index ASC.
func (s *Store) ListPlaylistChunkItems(ctx context.Context, playlistID string, chunkIndex int) ([]PlaylistChunkItem, error) {
	pid, err := NormalizePlaylistID(playlistID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT playlist_id, chunk_index, slot_index, video_id, title, channel_title, url, status, wavelink_audio_id, added_at, updated_at
		FROM yt_playlist_chunk_items
		WHERE playlist_id = ? AND chunk_index = ?
		ORDER BY slot_index ASC`, pid, chunkIndex)
	if err != nil {
		return nil, fmt.Errorf("list chunk items: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []PlaylistChunkItem
	for rows.Next() {
		var it PlaylistChunkItem
		if err := rows.Scan(&it.PlaylistID, &it.ChunkIndex, &it.SlotIndex, &it.VideoID, &it.Title, &it.ChannelTitle, &it.URL, &it.Status, &it.WaveLinkAudioID, &it.AddedAt, &it.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan chunk item: %w", err)
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// UpdatePlaylistChunkItemStatus updates the sync status and WaveLink audio ID of an item inside a chunk.
func (s *Store) UpdatePlaylistChunkItemStatus(ctx context.Context, playlistID, videoID, status string, audioID int64) error {
	pid, err := NormalizePlaylistID(playlistID)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		UPDATE yt_playlist_chunk_items
		SET status = ?, wavelink_audio_id = ?, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
		WHERE playlist_id = ? AND video_id = ?`,
		strings.TrimSpace(status), audioID, pid, strings.TrimSpace(videoID))
	if err != nil {
		return fmt.Errorf("update chunk item status %s: %w", videoID, err)
	}
	return nil
}

// RecomputePlaylistChunkState refreshes video_count, synced_count, and skip for chunkIndex.
// Rule: skip is set to true ONLY when video_count >= capacity (full 10 videos) AND synced_count >= capacity.
func (s *Store) RecomputePlaylistChunkState(ctx context.Context, playlistID string, chunkIndex int) (PlaylistChunk, error) {
	pid, err := NormalizePlaylistID(playlistID)
	if err != nil {
		return PlaylistChunk{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return PlaylistChunk{}, err
	}
	defer func() { _ = tx.Rollback() }()

	c, err := recomputeChunkTx(ctx, tx, pid, chunkIndex)
	if err != nil {
		return PlaylistChunk{}, err
	}
	if err := tx.Commit(); err != nil {
		return PlaylistChunk{}, err
	}
	return c, nil
}

func recomputeChunkTx(ctx context.Context, tx *sql.Tx, playlistID string, chunkIndex int) (PlaylistChunk, error) {
	var capacity, skipInt int
	var createdAt, updatedAt string
	err := tx.QueryRowContext(ctx, `
		SELECT capacity, skip, created_at, updated_at
		FROM yt_playlist_chunks
		WHERE playlist_id = ? AND chunk_index = ?`, playlistID, chunkIndex).Scan(&capacity, &skipInt, &createdAt, &updatedAt)
	if err != nil {
		return PlaylistChunk{}, fmt.Errorf("load chunk %s#%d: %w", playlistID, chunkIndex, err)
	}
	if capacity <= 0 {
		capacity = DefaultYTChunkCapacity
	}

	var videoCount, syncedCount int
	if err := tx.QueryRowContext(ctx, `
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN status IN ('imported', 'duplicate') THEN 1 ELSE 0 END), 0)
		FROM yt_playlist_chunk_items
		WHERE playlist_id = ? AND chunk_index = ?`, playlistID, chunkIndex).Scan(&videoCount, &syncedCount); err != nil {
		return PlaylistChunk{}, fmt.Errorf("count chunk items %s#%d: %w", playlistID, chunkIndex, err)
	}

	shouldSkip := 0
	if videoCount >= capacity && syncedCount >= capacity {
		shouldSkip = 1
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE yt_playlist_chunks
		SET video_count = ?, synced_count = ?, skip = ?, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
		WHERE playlist_id = ? AND chunk_index = ?`,
		videoCount, syncedCount, shouldSkip, playlistID, chunkIndex); err != nil {
		return PlaylistChunk{}, fmt.Errorf("update chunk %s#%d: %w", playlistID, chunkIndex, err)
	}

	return PlaylistChunk{
		PlaylistID:  playlistID,
		ChunkIndex:  chunkIndex,
		Capacity:    capacity,
		VideoCount:  videoCount,
		SyncedCount: syncedCount,
		Skip:        shouldSkip != 0,
		CreatedAt:   createdAt,
		UpdatedAt:   updatedAt,
	}, nil
}

// ResetPlaylistChunkSkips resets skip=0 across all chunks of playlistID for an explicit force rescan.
func (s *Store) ResetPlaylistChunkSkips(ctx context.Context, playlistID string) error {
	pid, err := NormalizePlaylistID(playlistID)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		UPDATE yt_playlist_chunks
		SET skip = 0, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
		WHERE playlist_id = ?`, pid)
	return err
}
