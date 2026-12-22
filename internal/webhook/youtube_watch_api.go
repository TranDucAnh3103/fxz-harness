package webhook

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/tranducanh3103/harness-agent/internal/mcpeco"
	"github.com/tranducanh3103/harness-agent/internal/store"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

const (
	youtubeWatchScope           = "https://www.googleapis.com/auth/youtube.force-ssl"
	defaultYouTubeAccount       = "default"
	defaultYouTubeAccountPrefix = "default-"
)

func isDefaultYouTubeAccount(id string) bool {
	return id == defaultYouTubeAccount || strings.HasPrefix(id, defaultYouTubeAccountPrefix)
}

func validateDefaultYouTubeChannel(accountID, channelID string) error {
	if expected, bound := strings.CutPrefix(accountID, defaultYouTubeAccountPrefix); bound && expected != channelID {
		return fmt.Errorf("tài khoản Google mặc định đã đổi. Hãy chọn lại nguồn trong /yt-watch")
	}
	return nil
}

func (s *Server) handleYouTubeWatch(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action    string `json:"action"`
		AccountID string `json:"account_id"`
		Playlist  string `json:"playlist"`
		Title     string `json:"title"`
		PageToken string `json:"page_token"`
		GuildID   string `json:"guild_id"`
		ChannelID string `json:"channel_id"`
	}
	if s.vault == nil || s.store == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "YouTube watcher chưa được cấu hình")
		return
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "yêu cầu YouTube không hợp lệ")
		return
	}
	ctx := r.Context()
	switch in.Action {
	case "accounts":
		accounts, err := s.vault.ListYouTubeAccounts()
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		if auth, _ := s.vault.GetYouTubeOAuth(); auth != nil && auth.RefreshToken != "" {
			label := "Tài khoản Google mặc định"
			if auth.AccountLabel != "" {
				label += " · " + auth.AccountLabel
			}
			accounts = append([]vault.YouTubeAccountSummary{{ID: defaultYouTubeAccount, Label: label}}, accounts...)
		}
		writeJSONOK(w, map[string]any{"accounts": accounts})
	case "connect":
		loginURL, err := s.startYouTubeConnect(in.GuildID, in.ChannelID)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSONOK(w, map[string]any{"login_url": loginURL})
	case "playlists", "watch":
		yt, auth, err := s.youTubeWatchClient(in.AccountID)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		if in.Action == "playlists" {
			channel, err := yt.MyChannel(ctx)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, err.Error())
				return
			}
			if err := validateDefaultYouTubeChannel(in.AccountID, channel.ID); err != nil {
				writeJSONError(w, http.StatusBadRequest, err.Error())
				return
			}
			accountID := in.AccountID
			if isDefaultYouTubeAccount(accountID) {
				accountID = defaultYouTubeAccountPrefix + channel.ID
			}
			playlists, next, err := yt.ListMyPlaylistsPage(ctx, 23, in.PageToken)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSONOK(w, map[string]any{"playlists": playlists, "account_id": accountID, "channel": channel.Title, "likes": channel.LikesPlaylistID != "", "next_page_token": next})
			return
		}
		channelID := strings.TrimSpace(in.ChannelID)
		if channelID == "" {
			channelID = os.Getenv("DISCORD_WAVELINK_CHANNEL_ID")
		}
		pid, title, err := s.watchYouTubeSource(ctx, yt, auth, in.AccountID, in.Playlist, in.Title, channelID)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSONOK(w, map[string]any{"watch_id": pid, "title": title, "notify_channel_id": channelID})
	default:
		writeJSONError(w, http.StatusBadRequest, "thao tác YouTube không hợp lệ")
	}
}

func (s *Server) youTubeWatchClient(id string) (*mcpeco.YouTubeClient, *vault.YouTubeOAuth, error) {
	yt := mcpeco.NewYouTubeClient(s.vault)
	if id == "" {
		return yt, nil, nil
	}
	var auth *vault.YouTubeOAuth
	var err error
	if isDefaultYouTubeAccount(id) {
		auth, err = s.vault.GetYouTubeOAuth()
	} else {
		auth, err = s.vault.GetYouTubeAccount(id)
	}
	if err != nil {
		return nil, nil, err
	}
	if auth == nil || auth.RefreshToken == "" {
		return nil, nil, fmt.Errorf("chưa kết nối tài khoản YouTube")
	}
	return yt.WithAccount(auth), auth, nil
}

func (s *Server) watchYouTubeSource(ctx context.Context, yt *mcpeco.YouTubeClient, auth *vault.YouTubeOAuth, accountID, playlist, title, channelID string) (string, string, error) {
	likes := playlist == "liked-videos"
	if !likes {
		var err error
		playlist, err = store.NormalizePlaylistID(playlist)
		if err != nil {
			return "", "", err
		}
		likes = playlist == "LL"
	}
	if likes && auth == nil {
		return "", "", fmt.Errorf("chọn tài khoản trong /yt-watch để theo dõi Video đã thích")
	}
	resolvedID := accountID
	if auth != nil && (likes || isDefaultYouTubeAccount(accountID)) {
		channel, err := yt.MyChannel(ctx)
		if err != nil {
			return "", "", err
		}
		if err := validateDefaultYouTubeChannel(accountID, channel.ID); err != nil {
			return "", "", err
		}
		if likes {
			if channel.LikesPlaylistID == "" {
				return "", "", fmt.Errorf("kênh này không có danh sách Video đã thích")
			}
			playlist = channel.LikesPlaylistID
			title = "Video đã thích · " + channel.Title
		}
		if isDefaultYouTubeAccount(accountID) {
			resolvedID = channel.ID
			auth.AccountLabel = channel.Title
		}
	}
	if title == "" {
		title = playlist
	}
	if auth != nil {
		if _, _, err := yt.FetchPlaylistItems(ctx, playlist, 1); err != nil {
			return "", "", err
		}
		if isDefaultYouTubeAccount(accountID) {
			if err := s.vault.SaveYouTubeAccount(resolvedID, *auth); err != nil {
				return "", "", err
			}
		}
	} else if title == playlist {
		if feedTitle, _, err := yt.FetchPlaylistItems(ctx, playlist, 1); err == nil && feedTitle != "" {
			title = feedTitle
		}
	}
	key, err := s.store.WatchYouTubePlaylist(ctx, playlist, title, channelID, resolvedID)
	return key, title, err
}

func (s *Server) startYouTubeConnect(guildID, channelID string) (string, error) {
	if s.linkPortal == nil {
		return "", fmt.Errorf("cổng đăng nhập Google chưa được cấu hình")
	}
	cfg, _ := s.vault.GetGoogleWorkspaceOAuth()
	var auth vault.YouTubeOAuth
	if cfg != nil {
		auth.ClientID, auth.ClientSecret = cfg.ClientID, cfg.ClientSecret
	}
	if auth.ClientID == "" || auth.ClientSecret == "" {
		auth.ClientID, auth.ClientSecret, _, _, _ = loadDefaultGoogleClientJSON()
	}
	if auth.ClientID == "" || auth.ClientSecret == "" {
		return "", fmt.Errorf("hãy kết nối tài khoản Google trước khi thêm kênh YouTube")
	}
	_, portalURL, _, _, err := s.linkPortal.createGoogleOAuthSession(auth.ClientID, guildID, channelID, "", false, true, &auth)
	return portalURL, err
}

func (lp *LinkPortal) renderYouTubeConnect(w http.ResponseWriter, entry *pendingGoogleOAuth) {
	if entry.Completed {
		renderGooglePortalHTML(w, http.StatusOK, "Đã liên kết YouTube", fmt.Sprintf(
			"<p>Kênh <strong>%s</strong> đã sẵn sàng. Bạn có thể quay lại Discord và mở mục <strong>Theo dõi YouTube</strong> để chọn nguồn theo dõi.</p>", html.EscapeString(entry.Email)))
		return
	}
	manual := ""
	if !isDomainRedirectURI(entry.RedirectURI) {
		manual = fmt.Sprintf(`<form method="post" action="/oauth/google/manual">
<input type="hidden" name="sid" value="%s">
<label for="callback_url">URL đầy đủ sau khi đăng nhập Google</label>
<input id="callback_url" name="callback_url" type="url" required>
<button type="submit">Hoàn tất kết nối</button></form>`, html.EscapeString(entry.SessionID))
	}
	renderGooglePortalHTML(w, http.StatusOK, "Thêm tài khoản YouTube", fmt.Sprintf(
		`<p>Chọn tài khoản và kênh YouTube muốn theo dõi. FXZ yêu cầu quyền đọc và ghi YouTube. Đồng bộ tự động chỉ đọc. Sau khi cấp quyền, bạn có thể chủ động thử thích một video.</p>
<p><a class="btn primary" href="/oauth/google/go?sid=%s">Đăng nhập Google</a></p>%s`, html.EscapeString(entry.SessionID), manual))
}

func (lp *LinkPortal) completeYouTubeConnect(w http.ResponseWriter, r *http.Request, entry *pendingGoogleOAuth, code string) {
	lp.mu.Lock()
	current := lp.googleOAuths[entry.SessionID]
	if current == nil || current.Completed || current.Exchanging {
		lp.mu.Unlock()
		http.Redirect(w, r, "/oauth/google?sid="+url.QueryEscape(entry.SessionID), http.StatusFound)
		return
	}
	current.Exchanging = true
	lp.mu.Unlock()
	defer func() {
		lp.mu.Lock()
		current.Exchanging = false
		lp.mu.Unlock()
	}()
	s := lp.server
	auth := *entry.YouTubeAuth
	ctx := r.Context()
	hc := s.googleHTTPClient()
	token, err := exchangeGoogleOAuthCode(ctx, hc, auth.ClientID, auth.ClientSecret, entry.RedirectURI, code)
	if err == nil && strings.TrimSpace(token.RefreshToken) == "" {
		err = fmt.Errorf("Google chưa trả quyền truy cập ngoại tuyến. Hãy đăng nhập lại và chấp thuận quyền đọc và ghi YouTube")
	}
	if err == nil {
		granted := false
		for _, scope := range strings.Fields(token.Scope) {
			if scope == youtubeWatchScope {
				granted = true
				break
			}
		}
		if !granted {
			err = fmt.Errorf("chưa cấp quyền đọc và ghi YouTube")
		}
	}
	if err == nil {
		var channel mcpeco.YouTubeChannel
		channel, err = mcpeco.FetchYouTubeChannel(ctx, hc, token.AccessToken)
		if err == nil {
			auth.RefreshToken, auth.AccountLabel = token.RefreshToken, channel.Title
			if auth.AccountLabel == "" {
				auth.AccountLabel = channel.ID
			}
			err = s.vault.SaveYouTubeAccount(channel.ID, auth)
			if err == nil {
				lp.mu.Lock()
				current.WatchChannel = channel.ID
				lp.mu.Unlock()
			}
		}
	}
	if err != nil {
		renderGooglePortalHTML(w, http.StatusBadRequest, "Chưa liên kết được YouTube", fmt.Sprintf(
			`<p>%s</p><p><a href="/oauth/google?sid=%s">Thử lại</a></p>`, html.EscapeString(err.Error()), html.EscapeString(entry.SessionID)))
		return
	}
	lp.markGoogleOAuthDone(entry.SessionID, googleExchangeResult{Email: auth.AccountLabel}, "Đã kết nối YouTube")
	lp.renderWatchTrial(w, entry.SessionID, auth.AccountLabel)
}
