package mcpeco

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

type YouTubeChannel struct {
	ID              string
	Title           string
	LikesPlaylistID string
}

func (c *YouTubeClient) MyChannel(ctx context.Context) (YouTubeChannel, error) {
	tok, _, err := c.fetchAccessToken(ctx)
	if err != nil {
		return YouTubeChannel{}, err
	}
	return FetchYouTubeChannel(ctx, c.http, tok)
}

func FetchYouTubeChannel(ctx context.Context, client *http.Client, token string) (YouTubeChannel, error) {
	if token == "" {
		return YouTubeChannel{}, fmt.Errorf("chưa kết nối tài khoản YouTube")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, youtubeAPIBaseURL+"/channels?part=snippet,contentDetails&mine=true", nil)
	if err != nil {
		return YouTubeChannel{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return YouTubeChannel{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return YouTubeChannel{}, fmt.Errorf("không đọc được kênh YouTube (HTTP %d)", resp.StatusCode)
	}
	var result struct {
		Items []struct {
			ID             string
			Snippet        struct{ Title string }
			ContentDetails struct{ RelatedPlaylists struct{ Likes string } }
		}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return YouTubeChannel{}, err
	}
	if len(result.Items) != 1 || result.Items[0].ID == "" {
		return YouTubeChannel{}, fmt.Errorf("hãy chọn một kênh YouTube khi cấp quyền Google")
	}
	item := result.Items[0]
	return YouTubeChannel{ID: item.ID, Title: item.Snippet.Title, LikesPlaylistID: item.ContentDetails.RelatedPlaylists.Likes}, nil
}
