package mcpeco

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/pkg/httputil"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

const ytRedirectURI = "http://localhost"

var (
	youtubeOAuthTokenURL = "https://oauth2.googleapis.com/token"
	youtubeAPIBaseURL    = "https://www.googleapis.com/youtube/v3"
	youtubeAtomBaseURL   = "https://www.youtube.com/feeds/videos.xml"
)

// PlaylistFetchResult summarizes fetched items and source diagnostics for a YouTube playlist.
type PlaylistFetchResult struct {
	Expected           *int
	Rows               int
	Title              string             `json:"title"`
	Items              []YouTubeVideoItem `json:"items"`
	Source             string             `json:"source"` // "oauth" | "atom_feed"
	OAuthError         string             `json:"oauth_error,omitempty"`
	SkippedUnavailable int                `json:"skipped_unavailable"`
	Truncated          bool               `json:"truncated"`
}

// YouTubeVideoItem represents a video entry discovered from a public Atom feed or Data API v3 playlist.
type YouTubeVideoItem struct {
	VideoID      string `json:"video_id"`
	Title        string `json:"title"`
	ChannelTitle string `json:"channel_title"`
	PublishedAt  string `json:"published_at"`
	URL          string `json:"url"`
}

// YouTubePlaylistInfo represents one of the authenticated user's YouTube playlists.
type YouTubePlaylistInfo struct {
	PlaylistID string `json:"playlist_id"`
	Title      string `json:"title"`
	Privacy    string `json:"privacy"`
	ItemCount  int    `json:"item_count"`
}

// YouTubeClient handles both unauthenticated Atom feed polling and Google OAuth 2.0 Data API v3.
type YouTubeClient struct {
	vault   *vault.Vault
	account *vault.YouTubeOAuth
	http    *http.Client

	tokMu     sync.Mutex
	cachedTok string
	tokExpiry time.Time
}

// NewYouTubeClient constructs a YouTube client backed by Vault.
func NewYouTubeClient(v *vault.Vault) *YouTubeClient {
	return &YouTubeClient{
		vault: v,
		http:  httputil.NewLowMemClient(20 * time.Second),
	}
}

// WithAccount gives the account its own access-token cache.
func (c *YouTubeClient) WithAccount(auth *vault.YouTubeOAuth) *YouTubeClient {
	return &YouTubeClient{vault: c.vault, http: c.http, account: auth}
}

// BuildOAuthConsentURL builds the Google OAuth 2.0 URL for read-only YouTube access.
func BuildOAuthConsentURL(clientID string) string {
	v := url.Values{}
	v.Set("client_id", strings.TrimSpace(clientID))
	v.Set("redirect_uri", ytRedirectURI)
	v.Set("response_type", "code")
	v.Set("scope", "https://www.googleapis.com/auth/youtube.readonly")
	v.Set("access_type", "offline")
	v.Set("prompt", "consent")
	return "https://accounts.google.com/o/oauth2/v2/auth?" + v.Encode()
}

// ExtractOAuthCode accepts either a raw authorization code or the full http://localhost/?code=... redirect URL.
func ExtractOAuthCode(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("authorization code is required")
	}
	if strings.Contains(s, "://") || strings.Contains(s, "code=") {
		if !strings.Contains(s, "://") {
			s = "http://localhost/?" + strings.TrimPrefix(s, "?")
		}
		u, err := url.Parse(s)
		if err != nil {
			return "", fmt.Errorf("invalid oauth redirect URL: %w", err)
		}
		if errMsg := u.Query().Get("error"); errMsg != "" {
			return "", fmt.Errorf("google oauth error: %s", errMsg)
		}
		code := strings.TrimSpace(u.Query().Get("code"))
		if code == "" {
			return "", errors.New("missing ?code= parameter in redirect URL")
		}
		return code, nil
	}
	return s, nil
}

// ExchangeAuthCode exchanges a one-time OAuth code for a refresh token, verifies the YouTube channel, and saves to Vault.
func (c *YouTubeClient) ExchangeAuthCode(ctx context.Context, rawCodeOrURL string) (string, error) {
	ytCfg, err := c.vault.GetYouTubeOAuth()
	if err != nil || ytCfg.ClientID == "" || ytCfg.ClientSecret == "" {
		return "", errors.New("chưa cấu hình Google OAuth Client ID/Secret")
	}
	code, err := ExtractOAuthCode(rawCodeOrURL)
	if err != nil {
		return "", err
	}

	form := url.Values{}
	form.Set("code", code)
	form.Set("client_id", ytCfg.ClientID)
	form.Set("client_secret", ytCfg.ClientSecret)
	form.Set("redirect_uri", ytRedirectURI)
	form.Set("grant_type", "authorization_code")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, youtubeOAuthTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("google token exchange HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var tokResp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.Unmarshal(raw, &tokResp); err != nil {
		return "", err
	}
	if tokResp.RefreshToken == "" {
		return "", errors.New("google không trả về refresh_token (hãy thu hồi quyền cũ trong Google Account rồi cấp lại với prompt=consent)")
	}

	label := "YouTube Account"
	if tokResp.AccessToken != "" {
		if chTitle, err := c.fetchMyChannelTitle(ctx, tokResp.AccessToken); err == nil && chTitle != "" {
			label = chTitle
		}
	}
	if err := c.vault.SetYouTubeRefreshToken(tokResp.RefreshToken, label); err != nil {
		return "", err
	}
	c.tokMu.Lock()
	c.cachedTok = ""
	c.tokExpiry = time.Time{}
	c.tokMu.Unlock()
	return label, nil
}

func (c *YouTubeClient) fetchAccessToken(ctx context.Context) (string, bool, error) {
	c.tokMu.Lock()
	if c.cachedTok != "" && time.Now().Add(2*time.Minute).Before(c.tokExpiry) {
		tok := c.cachedTok
		c.tokMu.Unlock()
		return tok, true, nil
	}
	c.tokMu.Unlock()

	ytCfg := c.account
	if ytCfg == nil && c.vault != nil {
		ytCfg, _ = c.vault.GetYouTubeOAuth()
	}
	if ytCfg == nil || ytCfg.RefreshToken == "" || ytCfg.ClientID == "" || ytCfg.ClientSecret == "" {
		return "", false, nil
	}
	form := url.Values{}
	form.Set("client_id", ytCfg.ClientID)
	form.Set("client_secret", ytCfg.ClientSecret)
	form.Set("refresh_token", ytCfg.RefreshToken)
	form.Set("grant_type", "refresh_token")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, youtubeOAuthTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", true, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", true, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(raw))
		if strings.Contains(strings.ToLower(msg), "invalid_grant") {
			return "", true, errors.New("refresh token Google đã hết hạn hoặc bị thu hồi (invalid_grant) — hãy kết nối lại tài khoản trên Discord")
		}
		return "", true, fmt.Errorf("youtube oauth refresh HTTP %d: %s", resp.StatusCode, msg)
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.AccessToken == "" {
		return "", true, errors.New("empty youtube access token")
	}
	ttl := time.Duration(out.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = 50 * time.Minute
	}
	c.tokMu.Lock()
	c.cachedTok = out.AccessToken
	c.tokExpiry = time.Now().Add(ttl)
	c.tokMu.Unlock()
	return out.AccessToken, true, nil
}

func (c *YouTubeClient) invalidateAccessToken() {
	c.tokMu.Lock()
	c.cachedTok = ""
	c.tokExpiry = time.Time{}
	c.tokMu.Unlock()
}

func (c *YouTubeClient) fetchMyChannelTitle(ctx context.Context, accessToken string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, youtubeAPIBaseURL+"/channels?part=snippet&mine=true", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("youtube channels HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var data struct {
		Items []struct {
			Snippet struct {
				Title string `json:"title"`
			} `json:"snippet"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return "", err
	}
	if len(data.Items) > 0 {
		return data.Items[0].Snippet.Title, nil
	}
	return "", nil
}

// ListMyPlaylists lists all public, unlisted, and private playlists on the connected YouTube account.
func (c *YouTubeClient) ListMyPlaylists(ctx context.Context, limit int) ([]YouTubePlaylistInfo, error) {
	items, _, err := c.ListMyPlaylistsPage(ctx, limit, "")
	return items, err
}

func (c *YouTubeClient) ListMyPlaylistsPage(ctx context.Context, limit int, pageToken string) ([]YouTubePlaylistInfo, string, error) {
	if limit <= 0 || limit > 50 {
		limit = 25
	}
	var raw []byte
	for attempt := 0; attempt < 2; attempt++ {
		tok, configured, err := c.fetchAccessToken(ctx)
		if err != nil {
			return nil, "", err
		}
		if !configured || tok == "" {
			return nil, "", errors.New("chưa kết nối tài khoản Google/YouTube (hãy dùng /google-connect để xác thực OAuth 2.0)")
		}
		u := fmt.Sprintf("%s/playlists?part=snippet,contentDetails,status&mine=true&maxResults=%d", youtubeAPIBaseURL, limit)
		if pageToken != "" {
			u += "&pageToken=" + url.QueryEscape(pageToken)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, "", err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, "", err
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized {
			c.invalidateAccessToken()
			if attempt == 0 {
				continue
			}
		}
		if resp.StatusCode >= 300 {
			return nil, "", fmt.Errorf("youtube list playlists HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
		}
		raw = b
		break
	}
	var payload struct {
		NextPageToken string `json:"nextPageToken"`
		Items         []struct {
			ID      string `json:"id"`
			Snippet struct {
				Title string `json:"title"`
			} `json:"snippet"`
			Status struct {
				PrivacyStatus string `json:"privacyStatus"`
			} `json:"status"`
			ContentDetails struct {
				ItemCount int `json:"itemCount"`
			} `json:"contentDetails"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, "", err
	}
	out := make([]YouTubePlaylistInfo, 0, len(payload.Items))
	for _, it := range payload.Items {
		out = append(out, YouTubePlaylistInfo{
			PlaylistID: it.ID,
			Title:      it.Snippet.Title,
			Privacy:    it.Status.PrivacyStatus,
			ItemCount:  it.ContentDetails.ItemCount,
		})
	}
	return out, payload.NextPageToken, nil
}

// FetchPlaylistItems fetches videos in playlistID using OAuth Data API v3 when connected (supporting private playlists),
// otherwise falling back to zero-quota public YouTube Atom feed.
func (c *YouTubeClient) FetchPlaylistItems(ctx context.Context, playlistID string, limit int) (string, []YouTubeVideoItem, error) {
	res, err := c.FetchPlaylistItemsDetailed(ctx, playlistID, limit)
	if err != nil {
		return "", nil, err
	}
	return res.Title, res.Items, nil
}

// FetchPlaylistItemsDetailed fetches paginated playlist items (nonpositive limit follows all pages) via OAuth Data API v3
// with explicit Atom feed fallback diagnostics when OAuth fails or is unconfigured.
func (c *YouTubeClient) FetchPlaylistItemsDetailed(ctx context.Context, playlistID string, limit int) (PlaylistFetchResult, error) {
	var oauthErr string
	if c.vault != nil || c.account != nil {
		for attempt := 0; attempt < 2; attempt++ {
			tok, configured, err := c.fetchAccessToken(ctx)
			if configured && err != nil {
				oauthErr = err.Error()
				break
			}
			if !configured || tok == "" {
				break
			}
			rows := 0
			items, skipped, truncated, apiErr := c.fetchPlaylistItemsOAuth(ctx, tok, playlistID, limit, &rows, false)
			if apiErr == nil {
				expected := c.playlistCount(ctx, tok, playlistID)
				source := "oauth"
				if playlistID == "LL" && expected != nil && len(items) < *expected && limit <= 0 {
					var n int
					if liked, missing, cut, err := c.fetchPlaylistItemsOAuth(ctx, tok, playlistID, limit, &n, true); err == nil {
						merged := mergeLikes(items, liked)
						if len(merged) > len(items) {
							source = "oauth+myRating"
							if len(merged) == len(liked) {
								source = "oauth_myRating"
								skipped, truncated, rows = missing, cut, n
							} else {
								rows = len(merged)
								skipped = 0
								truncated = truncated || cut
							}
							items = merged
						}
					}
				}
				if playlistID == "LL" && expected != nil && len(items) != *expected {
					truncated = true
				}
				return PlaylistFetchResult{
					Expected: expected, Rows: rows,
					Items:              items,
					Source:             source,
					SkippedUnavailable: skipped,
					Truncated:          truncated,
				}, nil
			}
			oauthErr = apiErr.Error()
			if errors.Is(apiErr, errYouTubeUnauthorized) && attempt == 0 {
				c.invalidateAccessToken()
				continue
			}
			break
		}
	}
	if c.account != nil {
		if oauthErr == "" {
			oauthErr = "chưa có quyền đọc YouTube"
		}
		return PlaylistFetchResult{}, fmt.Errorf("không đọc được playlist của tài khoản đã chọn: %s", oauthErr)
	}
	feedURL := youtubeAtomBaseURL + "?playlist_id=" + url.QueryEscape(strings.TrimSpace(playlistID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return PlaylistFetchResult{}, err
	}
	req.Header.Set("User-Agent", "FXZ-Harness/0.4.0")
	resp, err := c.http.Do(req)
	if err != nil {
		if oauthErr != "" {
			return PlaylistFetchResult{}, fmt.Errorf("youtube oauth (%s) and atom feed (%w) failed", oauthErr, err)
		}
		return PlaylistFetchResult{}, fmt.Errorf("fetch youtube atom feed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if resp.StatusCode >= 300 {
		if oauthErr != "" {
			return PlaylistFetchResult{}, fmt.Errorf("youtube oauth failed (%s) and atom feed HTTP %d", oauthErr, resp.StatusCode)
		}
		return PlaylistFetchResult{}, fmt.Errorf("youtube playlist feed HTTP %d (nếu là playlist riêng tư cần kết nối /google-connect)", resp.StatusCode)
	}
	title, items, err := ParseYouTubeAtomFeed(raw)
	if err != nil {
		return PlaylistFetchResult{}, err
	}
	truncated := false
	if limit > 0 && len(items) > limit {
		items = items[:limit]
		truncated = true
	}
	return PlaylistFetchResult{
		Title:      title,
		Items:      items,
		Source:     "atom_feed",
		OAuthError: oauthErr,
		Truncated:  truncated,
	}, nil
}

var errYouTubeUnauthorized = errors.New("youtube oauth unauthorized")

func (c *YouTubeClient) fetchPlaylistItemsOAuth(ctx context.Context, accessToken, playlistID string, limit int, rows *int, ratings bool) ([]YouTubeVideoItem, int, bool, error) {
	tokens := make(map[string]bool)
	out := make([]YouTubeVideoItem, 0, 50)
	seen := make(map[string]bool)
	pageToken := ""
	skippedUnavailable := 0
	truncated := false

	for limit <= 0 || len(out) < limit {
		pageSize := 50
		if rem := limit - len(out); limit > 0 && rem < pageSize {
			pageSize = rem
		}
		u := fmt.Sprintf("%s/playlistItems?part=snippet,contentDetails&playlistId=%s&maxResults=%d",
			youtubeAPIBaseURL, url.QueryEscape(strings.TrimSpace(playlistID)), pageSize)
		if ratings {
			u = fmt.Sprintf("%s/videos?part=snippet&myRating=like&maxResults=%d", youtubeAPIBaseURL, pageSize)
		}
		if pageToken != "" {
			u += "&pageToken=" + url.QueryEscape(pageToken)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, skippedUnavailable, false, err
		}
		req.Header.Set("Authorization", "Bearer "+accessToken)
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, skippedUnavailable, false, err
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized {
			return nil, skippedUnavailable, false, fmt.Errorf("%w: HTTP 401: %s", errYouTubeUnauthorized, strings.TrimSpace(string(raw)))
		}
		if resp.StatusCode >= 300 {
			return nil, skippedUnavailable, false, fmt.Errorf("youtube playlistItems HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
		}
		var payload struct {
			NextPageToken string `json:"nextPageToken"`
			Items         []struct {
				ID      string
				Snippet struct {
					Title                  string `json:"title"`
					PublishedAt            string `json:"publishedAt"`
					VideoOwnerChannelTitle string `json:"videoOwnerChannelTitle"`
					ChannelTitle           string `json:"channelTitle"`
					ResourceID             struct {
						VideoID string `json:"videoId"`
					} `json:"resourceId"`
				} `json:"snippet"`
				ContentDetails struct {
					VideoID string `json:"videoId"`
				} `json:"contentDetails"`
			} `json:"items"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			return nil, skippedUnavailable, false, err
		}
		for _, it := range payload.Items {
			*rows++
			vid := strings.TrimSpace(it.ContentDetails.VideoID)
			if ratings {
				vid = it.ID
			}
			if vid == "" {
				vid = strings.TrimSpace(it.Snippet.ResourceID.VideoID)
			}
			if vid == "" || it.Snippet.Title == "Deleted video" || it.Snippet.Title == "Private video" {
				skippedUnavailable++
				continue
			}
			if seen[vid] {
				continue
			}
			seen[vid] = true
			ch := it.Snippet.VideoOwnerChannelTitle
			if ch == "" {
				ch = it.Snippet.ChannelTitle
			}
			out = append(out, YouTubeVideoItem{
				VideoID:      vid,
				Title:        it.Snippet.Title,
				ChannelTitle: ch,
				PublishedAt:  it.Snippet.PublishedAt,
				URL:          "https://www.youtube.com/watch?v=" + vid,
			})
			if limit > 0 && len(out) >= limit {
				break
			}
		}
		if payload.NextPageToken == "" {
			pageToken = ""
			break
		}
		pageToken = payload.NextPageToken
		if tokens[pageToken] {
			return out, skippedUnavailable, true, nil
		}
		tokens[pageToken] = true
	}
	if pageToken != "" {
		truncated = true
	}
	return out, skippedUnavailable, truncated, nil
}

// ParseYouTubeAtomFeed parses YouTube's public playlist Atom XML feed.
func ParseYouTubeAtomFeed(raw []byte) (string, []YouTubeVideoItem, error) {
	var feed struct {
		Title   string `xml:"title"`
		Entries []struct {
			VideoID   string `xml:"http://www.youtube.com/xml/schemas/2015 videoId"`
			Title     string `xml:"title"`
			Published string `xml:"published"`
			Author    struct {
				Name string `xml:"name"`
			} `xml:"author"`
		} `xml:"entry"`
	}
	if err := xml.Unmarshal(raw, &feed); err != nil {
		return "", nil, fmt.Errorf("parse youtube atom xml: %w", err)
	}
	items := make([]YouTubeVideoItem, 0, len(feed.Entries))
	for _, e := range feed.Entries {
		if e.VideoID == "" {
			continue
		}
		items = append(items, YouTubeVideoItem{
			VideoID:      strings.TrimSpace(e.VideoID),
			Title:        strings.TrimSpace(e.Title),
			ChannelTitle: strings.TrimSpace(e.Author.Name),
			PublishedAt:  strings.TrimSpace(e.Published),
			URL:          "https://www.youtube.com/watch?v=" + strings.TrimSpace(e.VideoID),
		})
	}
	return strings.TrimSpace(feed.Title), items, nil
}

func (c *YouTubeClient) playlistCount(ctx context.Context, tok, id string) *int {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, youtubeAPIBaseURL+"/playlists?part=contentDetails&id="+url.QueryEscape(id), nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	var p struct {
		Items []struct{ ContentDetails struct{ ItemCount *int } }
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&p) != nil || len(p.Items) != 1 {
		return nil
	}
	return p.Items[0].ContentDetails.ItemCount
}
func (r PlaylistFetchResult) coverageWarning() string {
	if r.Expected != nil && *r.Expected != r.Rows {
		return fmt.Sprintf("YouTube trả %d/%d mục, %d video duy nhất khả dụng. Chưa xác nhận quét đủ, không kết luận đã đồng bộ hết.", r.Rows, *r.Expected, len(r.Items))
	}
	if r.Truncated || r.Expected == nil {
		return fmt.Sprintf("Đọc %d video, chưa xác minh đủ danh sách YouTube.", len(r.Items))
	}
	return ""
}
