package webhook

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpservers/gitsys"
)

// StartPRWatcher polls watched_repos and watched_prs periodically for new PRs or new head commits.
func (s *Server) StartPRWatcher(ctx context.Context, interval time.Duration) {
	if s.store == nil || s.gitClient == nil {
		return
	}
	if interval <= 0 {
		interval = 180 * time.Second
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		// Initial delay lets startup settle cleanly.
		select {
		case <-ctx.Done():
			return
		case <-s.stopFlusher:
			return
		case <-time.After(15 * time.Second):
		}
		s.pollWatchedPRsOnce(ctx)

		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.stopFlusher:
				return
			case <-ticker.C:
				s.pollWatchedPRsOnce(ctx)
			}
		}
	}()
}

func (s *Server) pollWatchedPRsOnce(ctx context.Context) {
	pollCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	repos, err := s.store.ListWatchedRepos(pollCtx)
	if err != nil {
		s.logger.Warn("pr watcher list repos failed", "error", err)
		return
	}
	explicitPRs, err := s.store.ListWatchedPRs(pollCtx)
	if err != nil {
		s.logger.Warn("pr watcher list prs failed", "error", err)
		return
	}
	if len(repos) == 0 && len(explicitPRs) == 0 {
		return
	}

	limit, err := s.store.GetPRDailyLimit(pollCtx)
	if err != nil {
		limit = 5
	}

	type targetPR struct {
		repo string
		pr   gitsys.OpenPR
	}
	seenBatch := make(map[string]struct{})
	var targets []targetPR

	for _, r := range repos {
		prs, err := s.gitClient.ListOpenPRs(pollCtx, r.Repo)
		if err != nil {
			s.logger.Warn("pr watcher list open prs failed", "repo", r.Repo, "error", err)
			continue
		}
		for _, pr := range prs {
			if pr.Draft || pr.HeadSHA == "" {
				continue
			}
			k := fmt.Sprintf("%s#%d", r.Repo, pr.Number)
			if _, ok := seenBatch[k]; !ok {
				seenBatch[k] = struct{}{}
				targets = append(targets, targetPR{repo: r.Repo, pr: pr})
			}
		}
	}

	for _, wp := range explicitPRs {
		k := fmt.Sprintf("%s#%d", wp.Repo, wp.PRNumber)
		if _, ok := seenBatch[k]; ok {
			continue
		}
		pr, state, err := s.gitClient.GetGitHubPRHead(pollCtx, wp.Repo, wp.PRNumber)
		if err != nil {
			s.logger.Warn("pr watcher fetch explicit pr failed", "repo", wp.Repo, "pr", wp.PRNumber, "error", err)
			continue
		}
		if state != "open" || pr.HeadSHA == "" {
			continue
		}
		seenBatch[k] = struct{}{}
		targets = append(targets, targetPR{repo: wp.Repo, pr: pr})
	}

	loc, err := time.LoadLocation("Asia/Ho_Chi_Minh")
	if err != nil {
		loc = time.FixedZone("ICT", 7*3600)
	}
	todayICT := time.Now().In(loc).Format("2006-01-02")

	for _, t := range targets {
		s.evaluateWatchedPR(pollCtx, t.repo, t.pr, todayICT, limit)
	}
}

func (s *Server) evaluateWatchedPR(ctx context.Context, repo string, pr gitsys.OpenPR, todayICT string, limit int) {
	lastSHA, err := s.store.GetPRSeenSHA(ctx, repo, pr.Number)
	if err != nil {
		s.logger.Warn("pr watcher get seen sha failed", "repo", repo, "pr", pr.Number, "error", err)
		return
	}
	if lastSHA == pr.HeadSHA {
		return
	}

	eventKind := "PR mới"
	if lastSHA != "" {
		eventKind = "Commit mới"
	}

	allowed, count, notifyCap, err := s.store.CheckAndIncrementPRDailyReview(ctx, repo, pr.Number, todayICT, limit)
	if err != nil {
		s.logger.Warn("pr watcher daily cap check failed", "repo", repo, "pr", pr.Number, "error", err)
		return
	}

	if !allowed {
		_ = s.store.SetPRSeenSHA(ctx, repo, pr.Number, pr.HeadSHA)
		if notifyCap && s.notifier != nil {
			capMsg := fmt.Sprintf("⏸️ **Tạm dừng thông báo PR #%d** — `%s`\n> Đã đạt giới hạn **%d/%d** lượt hôm nay (%s). Tiếp tục theo dõi âm thầm tới hết ngày.\n%s",
				pr.Number, repo, limit, limit, todayICT, pr.URL)
			shortRepo := shortRepoName(repo)
			capEmbed := DiscordEmbed{
				Title:               fmt.Sprintf("⏸️ Tạm dừng thông báo PR #%d · %s", pr.Number, repo),
				URL:                 strings.TrimSpace(pr.URL),
				Description:         fmt.Sprintf("Đã đạt giới hạn **%d/%d** lượt thông báo hôm nay (%s).\nHệ thống tiếp tục theo dõi âm thầm tới hết ngày.", limit, limit, todayICT),
				Color:               embedColorAmber,
				NotificationPreview: fmt.Sprintf("⏸️ Tạm dừng thông báo PR #%d (%s) · đạt %d/%d hôm nay", pr.Number, shortRepo, limit, limit),
			}
			s.sendEmbedOrOutbox(ctx, capEmbed, capMsg, fmt.Sprintf("github:%s#%d", repo, pr.Number))
		}
		return
	}

	headBranch := pr.HeadBranch
	baseBranch := pr.BaseBranch
	var changedFiles, additions, deletions int
	if s.gitClient != nil {
		meta, err := s.gitClient.GetPRMetadata(ctx, "github", repo, pr.Number)
		if err != nil {
			s.logger.Warn("pr watcher fetch metadata failed", "repo", repo, "pr", pr.Number, "error", err)
		} else {
			if headBranch == "" {
				headBranch = meta.HeadBranch
			}
			if baseBranch == "" {
				baseBranch = meta.BaseBranch
			}
			changedFiles = meta.ChangedFiles
			additions = meta.Additions
			deletions = meta.Deletions
		}
	}

	msg := formatPRNotification(
		eventKind, repo, pr.Number, pr.Title, pr.Author,
		headBranch, baseBranch, pr.HeadSHA, pr.URL,
		changedFiles, additions, deletions, count, limit,
	)
	embed := buildPRNotificationEmbed(
		eventKind, repo, pr.Number, pr.Title, pr.Author,
		headBranch, baseBranch, pr.HeadSHA, pr.URL,
		changedFiles, additions, deletions, count, limit,
	)

	s.sendEmbedOrOutbox(ctx, embed, msg, fmt.Sprintf("github:%s#%d", repo, pr.Number))
	_ = s.store.SetPRSeenSHA(ctx, repo, pr.Number, pr.HeadSHA)
}

func buildPRNotificationEmbed(
	eventKind, repo string, prNum int,
	title, author, headBranch, baseBranch, headSHA, url string,
	changedFiles, additions, deletions, dailyCount, dailyLimit int,
) DiscordEmbed {
	titleStr := fmt.Sprintf("🔀 %s PR #%d · %s", eventKind, prNum, repo)
	var desc strings.Builder
	desc.WriteString(fmt.Sprintf("**%s**\n", strings.TrimSpace(title)))

	var meta []string
	if strings.TrimSpace(author) != "" {
		meta = append(meta, "`"+strings.TrimSpace(author)+"`")
	}
	if headBranch != "" && baseBranch != "" {
		meta = append(meta, fmt.Sprintf("`%s → %s`", headBranch, baseBranch))
	} else if headBranch != "" {
		meta = append(meta, "`"+headBranch+"`")
	} else if baseBranch != "" {
		meta = append(meta, "đích `"+baseBranch+"`")
	}
	if shortSHA := strings.TrimSpace(headSHA); shortSHA != "" {
		if len(shortSHA) > 7 {
			shortSHA = shortSHA[:7]
		}
		meta = append(meta, "`"+shortSHA+"`")
	}
	if len(meta) > 0 {
		desc.WriteString("-# " + strings.Join(meta, " · "))
	}

	var fields []DiscordEmbedField
	if changedFiles > 0 || additions > 0 || deletions > 0 {
		fields = append(fields, DiscordEmbedField{
			Name:   "Thay đổi",
			Value:  fmt.Sprintf("**%d tệp** (`+%d` / `-%d`)", changedFiles, additions, deletions),
			Inline: true,
		})
	}
	var footer *DiscordEmbedFooter
	if dailyLimit > 0 {
		footer = &DiscordEmbedFooter{Text: fmt.Sprintf("Lượt %d/%d hôm nay", dailyCount, dailyLimit)}
	}
	shortRepo := shortRepoName(repo)
	preview := fmt.Sprintf("🔀 %s #%d (%s): %s", eventKind, prNum, shortRepo, strings.TrimSpace(title))
	if a := strings.TrimSpace(author); a != "" {
		preview += " · " + a
	}
	var prBtns []DiscordButton
	if strings.TrimSpace(url) != "" {
		prBtns = append(prBtns, makeLinkButton("Mở trên GitHub", strings.TrimSpace(url)))
	}
	prBtns = append(prBtns, makeCustomButton("Danh sách theo dõi", "ui:go:list-watch", discordButtonSecondary))
	return DiscordEmbed{
		Title:               titleStr,
		URL:                 strings.TrimSpace(url),
		Description:         strings.TrimSpace(desc.String()),
		Color:               embedColorIndigo,
		Fields:              fields,
		Footer:              footer,
		NotificationPreview: preview,
		Components:          []DiscordActionRow{makeActionRow(prBtns...)},
	}
}

func shortRepoName(repo string) string {
	r := strings.TrimSpace(repo)
	if idx := strings.LastIndex(r, "/"); idx >= 0 && idx+1 < len(r) {
		return r[idx+1:]
	}
	return r
}

func (s *Server) sendEmbedOrOutbox(ctx context.Context, embed DiscordEmbed, fallbackMsg, sourceRef string) {
	if s.notifier == nil {
		return
	}
	if err := s.notifier.SendEmbedAlert(ctx, embed); err != nil {
		s.failedCount.Add(1)
		s.logger.Warn("pr watcher discord push failed; queuing in outbox", "source", sourceRef, "error", err)
		if s.store != nil {
			_, _ = s.store.EnqueueOutbox(ctx, "default", fallbackMsg, sourceRef)
		}
	}
}

func formatPRNotification(
	eventKind, repo string, prNum int,
	title, author, headBranch, baseBranch, headSHA, url string,
	changedFiles, additions, deletions, dailyCount, dailyLimit int,
) string {
	var b strings.Builder
	if dailyLimit > 0 {
		fmt.Fprintf(&b, "🔀 **%s PR #%d** — `%s` (lượt %d/%d hôm nay)\n",
			eventKind, prNum, repo, dailyCount, dailyLimit)
	} else {
		fmt.Fprintf(&b, "🔀 **%s PR #%d** — `%s`\n",
			eventKind, prNum, repo)
	}
	fmt.Fprintf(&b, "> **Tiêu đề:** %s\n", strings.TrimSpace(title))
	var meta []string
	if strings.TrimSpace(author) != "" {
		meta = append(meta, "Tác giả: `"+strings.TrimSpace(author)+"`")
	}
	if headBranch != "" && baseBranch != "" {
		meta = append(meta, fmt.Sprintf("`%s → %s`", headBranch, baseBranch))
	} else if headBranch != "" {
		meta = append(meta, "`"+headBranch+"`")
	} else if baseBranch != "" {
		meta = append(meta, "đích `"+baseBranch+"`")
	}
	if shortSHA := strings.TrimSpace(headSHA); shortSHA != "" {
		if len(shortSHA) > 7 {
			shortSHA = shortSHA[:7]
		}
		meta = append(meta, "commit `"+shortSHA+"`")
	}
	if len(meta) > 0 {
		fmt.Fprintf(&b, "> %s\n", strings.Join(meta, " · "))
	}
	if changedFiles > 0 || additions > 0 || deletions > 0 {
		fmt.Fprintf(&b, "> Thay đổi: **%d tệp** (`+%d` / `-%d`)\n", changedFiles, additions, deletions)
	}
	if strings.TrimSpace(url) != "" {
		fmt.Fprintf(&b, "%s", strings.TrimSpace(url))
	}
	return strings.TrimRight(b.String(), "\n")
}

func mapPRActionLabel(action string) string {
	a := strings.ToLower(strings.TrimSpace(action))
	switch {
	case strings.HasSuffix(a, ".opened"), strings.HasSuffix(a, ".open"):
		return "PR mới"
	case strings.HasSuffix(a, ".synchronize"), strings.HasSuffix(a, ".update"):
		return "Commit mới"
	case strings.HasSuffix(a, ".reopened"), strings.HasSuffix(a, ".reopen"):
		return "PR mở lại"
	case strings.HasSuffix(a, ".ready_for_review"):
		return "Sẵn sàng kiểm tra"
	case strings.HasSuffix(a, ".review_requested"):
		return "Cập nhật PR"
	case a == "":
		return "Cập nhật"
	default:
		return action
	}
}

func (s *Server) sendOrOutbox(ctx context.Context, msg, sourceRef string) {
	if s.notifier == nil {
		return
	}
	if err := s.notifier.SendAlert(ctx, msg); err != nil {
		s.failedCount.Add(1)
		s.logger.Warn("pr watcher discord push failed; queuing in outbox", "source", sourceRef, "error", err)
		if s.store != nil {
			_, _ = s.store.EnqueueOutbox(ctx, "default", msg, sourceRef)
		}
	}
}
