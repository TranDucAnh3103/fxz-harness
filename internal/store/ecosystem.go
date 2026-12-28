package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// QuotaAlertState persists notification deduplication and cooldown state for 9Router quota alerts.
type QuotaAlertState struct {
	AlertKey     string
	Tier         string
	RemainingPct float64
	ResetAt      string
	NotifiedAt   time.Time
}

// WatchedPlaylist represents a YouTube playlist watched for automatic WaveLink imports.
type WatchedPlaylist struct {
	PlaylistID       string `json:"playlist_id"`
	AccountID        string `json:"account_id,omitempty"`
	SourcePlaylistID string `json:"source_playlist_id,omitempty"`
	Title            string `json:"title"`
	NotifyChannelID  string `json:"notify_channel_id"`
	Enabled          bool   `json:"enabled"`
	AddedAt          string `json:"added_at"`
}

// ImportedVideo records a YouTube video imported into WaveLink (for deduplication and reporting).
type ImportedVideo struct {
	VideoID         string `json:"video_id"`
	PlaylistID      string `json:"playlist_id"`
	Title           string `json:"title"`
	ChannelTitle    string `json:"channel_title"`
	WaveLinkAudioID int64  `json:"wavelink_audio_id"`
	Status          string `json:"status"` // imported | duplicate | failed
	ErrorMsg        string `json:"error_msg,omitempty"`
	ImportedAt      string `json:"imported_at"`
}

// BootEvent records a server boot / power-recovery event detected by webhook-bridge.
type BootEvent struct {
	ID              int64  `json:"id"`
	BootID          string `json:"boot_id"`
	BootedAt        string `json:"booted_at"`
	UptimeSec       int64  `json:"uptime_sec"`
	ServicesSummary string `json:"services_summary"`
	TunnelsJSON     string `json:"tunnels_json"`
	ErrorsSummary   string `json:"errors_summary,omitempty"`
	Notified        bool   `json:"notified"`
}

// NormalizePlaylistID extracts a clean YouTube playlist ID from a URL or bare ID.
func NormalizePlaylistID(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("playlist_id or playlist URL is required")
	}
	if strings.Contains(s, "://") || strings.Contains(s, "list=") {
		if !strings.Contains(s, "://") {
			s = "https://www.youtube.com/playlist?" + strings.TrimPrefix(s, "?")
		}
		u, err := url.Parse(s)
		if err == nil {
			if id := strings.TrimSpace(u.Query().Get("list")); id != "" {
				s = id
			}
		}
	}
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return "", fmt.Errorf("invalid playlist ID %q", s)
		}
	}
	if len(s) < 2 {
		return "", fmt.Errorf("playlist ID too short")
	}
	return s, nil
}

// WatchPlaylist adds or re-enables a YouTube playlist for automatic monitoring.
func (s *Store) WatchPlaylist(ctx context.Context, playlistIDOrURL, title, notifyChannelID string) (string, error) {
	return s.WatchYouTubePlaylist(ctx, playlistIDOrURL, title, notifyChannelID, "")
}

func (s *Store) WatchYouTubePlaylist(ctx context.Context, playlistIDOrURL, title, notifyChannelID, accountID string) (string, error) {
	sourceID, err := NormalizePlaylistID(playlistIDOrURL)
	if err != nil {
		return "", err
	}
	pid := sourceID
	if sourceID == "LL" && accountID != "" {
		pid, err = NormalizePlaylistID("likes-" + accountID)
		if err != nil {
			return "", err
		}
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO yt_watched_playlists(playlist_id, title, notify_channel_id, enabled, account_id, source_playlist_id)
		VALUES (?, ?, ?, 1, ?, ?)
		ON CONFLICT(playlist_id) DO UPDATE SET
			title = CASE WHEN excluded.title != '' THEN excluded.title ELSE yt_watched_playlists.title END,
			notify_channel_id = CASE WHEN excluded.notify_channel_id != '' THEN excluded.notify_channel_id ELSE yt_watched_playlists.notify_channel_id END,
			enabled = 1,
        account_id = CASE WHEN excluded.account_id != '' THEN excluded.account_id ELSE yt_watched_playlists.account_id END,
        source_playlist_id = excluded.source_playlist_id`,
		pid, strings.TrimSpace(title), strings.TrimSpace(notifyChannelID), accountID, sourceID)
	if err != nil {
		return "", fmt.Errorf("watch playlist %s: %w", pid, err)
	}
	return pid, nil
}

// UnwatchPlaylist removes a YouTube playlist from monitoring along with its chunk tracking state.
func (s *Store) UnwatchPlaylist(ctx context.Context, playlistIDOrURL string) (string, bool, error) {
	pid, err := NormalizePlaylistID(playlistIDOrURL)
	if err != nil {
		return "", false, err
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM yt_watched_playlists WHERE playlist_id = ?`, pid)
	if err != nil {
		return "", false, fmt.Errorf("unwatch playlist %s: %w", pid, err)
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM yt_playlist_chunks WHERE playlist_id = ?`, pid)
	n, err := res.RowsAffected()
	return pid, n > 0, err
}

// ListWatchedPlaylists returns all configured watched playlists.
func (s *Store) ListWatchedPlaylists(ctx context.Context) ([]WatchedPlaylist, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT playlist_id, title, notify_channel_id, enabled, added_at, account_id, source_playlist_id
		FROM yt_watched_playlists
		ORDER BY added_at DESC, playlist_id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list watched playlists: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []WatchedPlaylist
	for rows.Next() {
		var w WatchedPlaylist
		var enabledInt int
		if err := rows.Scan(&w.PlaylistID, &w.Title, &w.NotifyChannelID, &enabledInt, &w.AddedAt, &w.AccountID, &w.SourcePlaylistID); err != nil {
			return nil, fmt.Errorf("scan watched playlist: %w", err)
		}
		w.Enabled = enabledInt != 0
		out = append(out, w)
	}
	return out, rows.Err()
}

// IsVideoImported reports whether videoID has already been processed with a valid WaveLink audio ID.
func (s *Store) IsVideoImported(ctx context.Context, videoID string) (bool, error) {
	var (
		status  string
		audioID int64
	)
	err := s.db.QueryRowContext(ctx, `SELECT status, wavelink_audio_id FROM yt_imported_videos WHERE video_id = ?`, strings.TrimSpace(videoID)).Scan(&status, &audioID)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check video imported %s: %w", videoID, err)
	}
	return (status == "imported" || status == "duplicate") && audioID > 0, nil
}

// RecordImportedVideo records or updates the WaveLink import result for a YouTube video.
func (s *Store) RecordImportedVideo(ctx context.Context, v ImportedVideo) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO yt_imported_videos(video_id, playlist_id, title, channel_title, wavelink_audio_id, status, error_msg)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(video_id) DO UPDATE SET
			playlist_id       = excluded.playlist_id,
			title             = excluded.title,
			channel_title     = excluded.channel_title,
			wavelink_audio_id = excluded.wavelink_audio_id,
			status            = excluded.status,
			error_msg         = excluded.error_msg,
			imported_at       = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')`,
		strings.TrimSpace(v.VideoID), strings.TrimSpace(v.PlaylistID), strings.TrimSpace(v.Title),
		strings.TrimSpace(v.ChannelTitle), v.WaveLinkAudioID, strings.TrimSpace(v.Status), strings.TrimSpace(v.ErrorMsg))
	if err != nil {
		return fmt.Errorf("record imported video %s: %w", v.VideoID, err)
	}
	return nil
}

// ListRecentImportedVideos lists recent YouTube->WaveLink import records.
func (s *Store) ListRecentImportedVideos(ctx context.Context, limit int) ([]ImportedVideo, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT video_id, playlist_id, title, channel_title, wavelink_audio_id, status, error_msg, imported_at
		FROM yt_imported_videos
		ORDER BY imported_at DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("list imported videos: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []ImportedVideo
	for rows.Next() {
		var iv ImportedVideo
		if err := rows.Scan(&iv.VideoID, &iv.PlaylistID, &iv.Title, &iv.ChannelTitle, &iv.WaveLinkAudioID, &iv.Status, &iv.ErrorMsg, &iv.ImportedAt); err != nil {
			return nil, fmt.Errorf("scan imported video: %w", err)
		}
		out = append(out, iv)
	}
	return out, rows.Err()
}

// TryRecordBootEvent inserts a boot_id if unseen; returns inserted=true if this boot_id is new.
func (s *Store) TryRecordBootEvent(ctx context.Context, ev BootEvent) (bool, int64, error) {
	res, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO boot_events(boot_id, booted_at, uptime_sec, services_summary, tunnels_json, errors_summary, notified)
		VALUES (?, ?, ?, ?, ?, ?, 0)`,
		strings.TrimSpace(ev.BootID), strings.TrimSpace(ev.BootedAt), ev.UptimeSec,
		ev.ServicesSummary, ev.TunnelsJSON, ev.ErrorsSummary)
	if err != nil {
		return false, 0, fmt.Errorf("insert boot event %s: %w", ev.BootID, err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return false, 0, nil
	}
	id, _ := res.LastInsertId()
	return true, id, nil
}

// MarkBootEventNotified marks a boot event as announced to Discord.
func (s *Store) MarkBootEventNotified(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE boot_events SET notified = 1 WHERE id = ?`, id)
	return err
}

// ListBootEvents returns recent boot/power-recovery events newest first.
func (s *Store) ListBootEvents(ctx context.Context, limit int) ([]BootEvent, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, boot_id, booted_at, uptime_sec, services_summary, tunnels_json, errors_summary, notified
		FROM boot_events
		ORDER BY id DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("list boot events: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []BootEvent
	for rows.Next() {
		var b BootEvent
		var notifInt int
		if err := rows.Scan(&b.ID, &b.BootID, &b.BootedAt, &b.UptimeSec, &b.ServicesSummary, &b.TunnelsJSON, &b.ErrorsSummary, &notifInt); err != nil {
			return nil, fmt.Errorf("scan boot event: %w", err)
		}
		b.Notified = notifInt != 0
		out = append(out, b)
	}
	return out, rows.Err()
}

// ShouldSendQuotaAlert returns true when alertKey has not yet notified for the same (tier, resetAt), updating state.
func (s *Store) ShouldSendQuotaAlert(ctx context.Context, alertKey, tier, resetAt string, remainingPct float64) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	var prevTier, prevReset string
	err = tx.QueryRowContext(ctx, `SELECT tier, reset_at FROM quota_alert_state WHERE alert_key = ?`, alertKey).Scan(&prevTier, &prevReset)
	if err != nil && err != sql.ErrNoRows {
		return false, err
	}
	if err == nil && prevTier == tier && prevReset == resetAt {
		return false, nil
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO quota_alert_state(alert_key, tier, remaining_pct, reset_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(alert_key) DO UPDATE SET
			tier = excluded.tier,
			remaining_pct = excluded.remaining_pct,
			reset_at = excluded.reset_at,
			notified_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')`,
		alertKey, tier, remainingPct, resetAt)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// ClearQuotaAlert clears a stale alert state when quota recovers above threshold (>50%).
func (s *Store) ClearQuotaAlert(ctx context.Context, alertKey string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM quota_alert_state WHERE alert_key = ?`, alertKey)
	return err
}

// GetQuotaAlertState reads the persisted state and timestamp for alertKey.
func (s *Store) GetQuotaAlertState(ctx context.Context, alertKey string) (QuotaAlertState, bool, error) {
	var (
		st          QuotaAlertState
		notifiedRaw string
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT alert_key, tier, remaining_pct, reset_at, notified_at FROM quota_alert_state WHERE alert_key = ?`,
		alertKey,
	).Scan(&st.AlertKey, &st.Tier, &st.RemainingPct, &st.ResetAt, &notifiedRaw)
	if err == sql.ErrNoRows {
		return QuotaAlertState{}, false, nil
	}
	if err != nil {
		return QuotaAlertState{}, false, err
	}
	if ts, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(notifiedRaw)); parseErr == nil {
		st.NotifiedAt = ts.UTC()
	} else if ts, parseErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(notifiedRaw)); parseErr == nil {
		st.NotifiedAt = ts.UTC()
	}
	return st, true, nil
}

// SaveQuotaAlertState upserts a quota alert state row with an explicit UTC timestamp.
func (s *Store) SaveQuotaAlertState(ctx context.Context, st QuotaAlertState) error {
	notifiedAt := st.NotifiedAt.UTC()
	if notifiedAt.IsZero() {
		notifiedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO quota_alert_state(alert_key, tier, remaining_pct, reset_at, notified_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(alert_key) DO UPDATE SET
			tier = excluded.tier,
			remaining_pct = excluded.remaining_pct,
			reset_at = excluded.reset_at,
			notified_at = excluded.notified_at`,
		st.AlertKey, st.Tier, st.RemainingPct, st.ResetAt, notifiedAt.Format(time.RFC3339))
	return err
}

// TryClaimReleaseAnnouncement ensures a version tag release note is announced at most once.
func (s *Store) TryClaimReleaseAnnouncement(ctx context.Context, version string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO release_announcements(version) VALUES (?)`, strings.TrimSpace(version))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}
