package webhook

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpeco"
	"github.com/tranducanh3103/harness-agent/internal/pkg/textutil"
	"github.com/tranducanh3103/harness-agent/internal/store"
)

// StartYouTubeWatcher periodically polls watched YouTube playlists and auto-imports new videos into WaveLink.
func (s *Server) StartYouTubeWatcher(ctx context.Context, interval time.Duration, defaultChannelID string) {
	if s.store == nil || s.vault == nil || s.notifier == nil {
		return
	}
	if interval <= 0 {
		interval = 300 * time.Second
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		select {
		case <-ctx.Done():
			return
		case <-s.stopFlusher:
			return
		case <-time.After(30 * time.Second):
		}
		s.pollYouTubeOnce(ctx, defaultChannelID)

		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.stopFlusher:
				return
			case <-ticker.C:
				s.pollYouTubeOnce(ctx, defaultChannelID)
			}
		}
	}()
}

func (s *Server) pollYouTubeOnce(ctx context.Context, defaultChannelID string) {
	pollCtx, cancel := context.WithTimeout(ctx, 180*time.Second)
	defer cancel()

	yt := mcpeco.NewYouTubeClient(s.vault)
	wl := mcpeco.NewWaveLinkClient(s.vault)
	report, err := mcpeco.SyncYouTubePlaylistsDetailed(pollCtx, s.store, yt, wl, "", 10)
	if err != nil {
		s.logger.Warn("youtube watcher poll failed", "error", err, "partial_results", len(report.Results))
	}
	if len(report.PlaylistErrors) > 0 {
		s.logger.Warn("youtube watcher playlist fetch errors", "errors", report.PlaylistErrors)
	}
	results := report.Results
	if len(results) == 0 {
		return
	}

	pls, _ := s.store.ListWatchedPlaylists(pollCtx)
	chanByPlaylist := make(map[string]string, len(pls))
	for _, p := range pls {
		chanByPlaylist[p.PlaylistID] = p.NotifyChannelID
	}

	// Group imported items by target channel
	byChannel := make(map[string][]mcpeco.SyncResult)
	for _, r := range results {
		ch := strings.TrimSpace(chanByPlaylist[r.PlaylistID])
		if ch == "" {
			ch = strings.TrimSpace(defaultChannelID)
		}
		if ch == "" {
			continue
		}
		byChannel[ch] = append(byChannel[ch], r)
	}

	prefs := s.store.GetOutputStylePrefs(pollCtx)
	for chID, items := range byChannel {
		msg := formatYouTubeSyncMessage(items, prefs)
		if err := s.notifier.SendToChannel(pollCtx, chID, msg); err != nil {
			s.logger.Warn("youtube watcher notify failed", "channel_id", chID, "error", err)
		}
	}
}

func formatYouTubeSyncMessage(items []mcpeco.SyncResult, prefs store.OutputStylePrefs) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("**[FXZ harness] Auto-Import YouTube -> WaveLink (%d video)**\n", len(items)))
	if prefs.NoTables {
		for _, it := range items {
			stLabel := "[OK]"
			if it.Status == "duplicate" {
				stLabel = "[SKIP]"
			} else if it.Status == "failed" {
				stLabel = "[ERR]"
			}
			cat := strings.TrimSpace(it.CategoryName)
			if cat == "" {
				cat = "-"
			}
			tagStr := strings.Join(it.Tags, ", ")
			if tagStr == "" {
				tagStr = "-"
			}
			title := strings.TrimSpace(it.Title)
			if title == "" {
				title = it.VideoID
			}
			line := fmt.Sprintf("- `%s` **%s** — Thể loại: `%s` | Thẻ: `%s`", stLabel, title, cat, tagStr)
			if it.Status == "failed" && strings.TrimSpace(it.Error) != "" {
				line += fmt.Sprintf(" | Lỗi: `%s`", trimRunes(it.Error, 120))
			} else if strings.TrimSpace(it.WebURL) != "" {
				line += fmt.Sprintf(" | %s", it.WebURL)
			}
			sb.WriteString(line + "\n")
		}
	} else {
		sb.WriteString("```text\n")
		sb.WriteString("Trạng thái | Thể loại       | Thẻ (Auto-Tag)             | Tiêu đề\n")
		sb.WriteString("-----------+----------------+----------------------------+--------------------------------\n")
		for _, it := range items {
			stLabel := "[OK]"
			if it.Status == "duplicate" {
				stLabel = "[SKIP]"
			} else if it.Status == "failed" {
				stLabel = "[ERR]"
			}
			cat := it.CategoryName
			if cat == "" {
				cat = "-"
			}
			tagStr := strings.Join(it.Tags, ", ")
			if tagStr == "" {
				tagStr = "-"
			}
			sb.WriteString(fmt.Sprintf("%-10s | %-14s | %-26s | %s\n",
				stLabel, trimRunes(cat, 14), trimRunes(tagStr, 26), trimRunes(it.Title, 32)))
		}
		sb.WriteString("```\n")
	}
	sb.WriteString(fmt.Sprintf("Nghe trực tiếp tại WaveLink: %s", mcpeco.WaveLinkFrontendURL))
	return textutil.LimitDiscordLinkEmbeds(sb.String(), 1)
}

func trimRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	if max <= 3 {
		return string(r[:max])
	}
	return string(r[:max-3]) + "..."
}
