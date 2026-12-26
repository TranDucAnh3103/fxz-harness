package webhook

import (
	"context"
	"errors"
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
	if errors.Is(err, store.ErrYouTubeSyncBusy) {
		return
	}
	if err != nil {
		s.logger.Warn("youtube watcher poll failed", "error", err, "partial_results", len(report.Results))
	}
	if len(report.CoverageWarnings) > 0 {
		s.logger.Warn("youtube playlist coverage", "warnings", report.CoverageWarnings)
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

	for chID, items := range byChannel {
		embed := buildYouTubeSyncEmbed(items)
		if err := s.notifier.SendEmbedToChannel(pollCtx, chID, embed); err != nil {
			s.logger.Warn("youtube watcher notify failed", "channel_id", chID, "error", err)
		}
	}
}

func buildYouTubeSyncEmbed(items []mcpeco.SyncResult) DiscordEmbed {
	var desc strings.Builder
	var importedCnt, dupCnt, failedCnt int
	for _, it := range items {
		title := strings.TrimSpace(it.Title)
		if title == "" {
			title = it.VideoID
		}
		switch it.Status {
		case "duplicate":
			dupCnt++
			desc.WriteString(fmt.Sprintf("• **%s** — Đã có sẵn\n", title))
		case "failed":
			failedCnt++
			errTxt := strings.TrimSpace(it.Error)
			if errTxt == "" {
				errTxt = "Không rõ nguyên nhân"
			}
			desc.WriteString(fmt.Sprintf("• **%s** — Lỗi: `%s`\n", title, trimRunes(errTxt, 100)))
		default:
			importedCnt++
			var meta []string
			if cat := strings.TrimSpace(it.CategoryName); cat != "" && cat != "-" {
				meta = append(meta, cat)
			}
			if len(it.Tags) > 0 {
				meta = append(meta, strings.Join(it.Tags, ", "))
			}
			metaStr := "Đã nhập"
			if len(meta) > 0 {
				metaStr = "Đã nhập · " + strings.Join(meta, " · ")
			}
			if u := strings.TrimSpace(it.WebURL); u != "" {
				desc.WriteString(fmt.Sprintf("• [%s](%s) — %s\n", title, u, metaStr))
			} else {
				desc.WriteString(fmt.Sprintf("• **%s** — %s\n", title, metaStr))
			}
		}
	}
	desc.WriteString(fmt.Sprintf("\n[Mở trình phát WaveLink](%s)", mcpeco.WaveLinkFrontendURL))

	var preview string
	if len(items) == 1 {
		itemTitle := strings.TrimSpace(items[0].Title)
		if itemTitle == "" {
			itemTitle = items[0].VideoID
		}
		switch items[0].Status {
		case "duplicate":
			preview = fmt.Sprintf("🎵 WaveLink đã có sẵn: %s", itemTitle)
		case "failed":
			preview = fmt.Sprintf("⚠️ Lỗi nhập WaveLink: %s", itemTitle)
		default:
			preview = fmt.Sprintf("🎵 WaveLink đã nhập: %s", itemTitle)
		}
	} else {
		var stats []string
		if importedCnt > 0 {
			stats = append(stats, fmt.Sprintf("%d nhập", importedCnt))
		}
		if failedCnt > 0 {
			stats = append(stats, fmt.Sprintf("%d lỗi", failedCnt))
		}
		if dupCnt > 0 {
			stats = append(stats, fmt.Sprintf("%d trùng", dupCnt))
		}
		if len(stats) > 0 {
			preview = fmt.Sprintf("🎵 Đồng bộ WaveLink: %d video (%s)", len(items), strings.Join(stats, ", "))
		} else {
			preview = fmt.Sprintf("🎵 Đồng bộ WaveLink: %d video", len(items))
		}
	}

	return DiscordEmbed{
		Title:               fmt.Sprintf("🎵 Đồng bộ YouTube → WaveLink (%d video)", len(items)),
		Description:         strings.TrimSpace(desc.String()),
		Color:               embedColorPurple,
		NotificationPreview: preview,
		Components: []DiscordActionRow{
			makeActionRow(
				makeLinkButton("Mở WaveLink", mcpeco.WaveLinkFrontendURL),
				makeCustomButton("Đồng bộ lại", "ui:go:yt-sync", discordButtonPrimary),
				makeCustomButton("Quản lý nguồn theo dõi", "ui:go:yt-list", discordButtonSecondary),
			),
		},
	}
}

func formatYouTubeSyncMessage(items []mcpeco.SyncResult, _ store.OutputStylePrefs) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("🎵 **Đồng bộ YouTube → WaveLink** (%d video)\n", len(items)))
	for _, it := range items {
		title := strings.TrimSpace(it.Title)
		if title == "" {
			title = it.VideoID
		}
		switch it.Status {
		case "duplicate":
			sb.WriteString(fmt.Sprintf("> - **%s** — Đã có sẵn (bỏ qua)\n", title))
		case "failed":
			errTxt := strings.TrimSpace(it.Error)
			if errTxt == "" {
				errTxt = "Không rõ nguyên nhân"
			}
			sb.WriteString(fmt.Sprintf("> - **%s** — Lỗi: `%s`\n", title, trimRunes(errTxt, 120)))
		default:
			var meta []string
			if cat := strings.TrimSpace(it.CategoryName); cat != "" && cat != "-" {
				meta = append(meta, cat)
			}
			if len(it.Tags) > 0 {
				meta = append(meta, strings.Join(it.Tags, ", "))
			}
			metaStr := "Đã nhập"
			if len(meta) > 0 {
				metaStr = "Đã nhập · " + strings.Join(meta, " · ")
			}
			if u := strings.TrimSpace(it.WebURL); u != "" {
				sb.WriteString(fmt.Sprintf("> - **%s** — %s · %s\n", title, metaStr, u))
			} else {
				sb.WriteString(fmt.Sprintf("> - **%s** — %s\n", title, metaStr))
			}
		}
	}
	sb.WriteString(fmt.Sprintf("\nNghe tại: %s", mcpeco.WaveLinkFrontendURL))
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
