package mcpeco

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/tranducanh3103/harness-agent/internal/store"
)

func mergeLikes(primary, extra []YouTubeVideoItem) []YouTubeVideoItem {
	seen := make(map[string]bool, len(primary))
	for _, it := range primary {
		seen[it.VideoID] = true
	}
	for _, it := range extra {
		if it.VideoID != "" && !seen[it.VideoID] {
			primary = append(primary, it)
			seen[it.VideoID] = true
		}
	}
	return primary
}

// A historical chunk is only a source of candidates. Never import an old
// video without a current, positive rating from the watched channel.
func (c *YouTubeClient) recoverRatedLikes(ctx context.Context, st *store.Store, key string, r *PlaylistFetchResult) error {
	chunks, err := st.ListPlaylistChunks(ctx, key, false)
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, it := range r.Items {
		known[it.VideoID] = true
	}
	var candidates []YouTubeVideoItem
	for _, ch := range chunks {
		rows, err := st.ListPlaylistChunkItems(ctx, key, ch.ChunkIndex)
		if err != nil {
			return err
		}
		for _, row := range rows {
			id := row.VideoID
			if known[id] || len(id) != 11 || strings.ContainsAny(id, ",&?#") {
				continue
			}
			known[id] = true
			candidates = append(candidates, YouTubeVideoItem{VideoID: id, Title: row.Title, ChannelTitle: row.ChannelTitle, URL: "https://www.youtube.com/watch?v=" + id})
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	token, ok, err := c.fetchAccessToken(ctx)
	if err != nil || !ok {
		return fmt.Errorf("OAuth unavailable")
	}
	var verified []YouTubeVideoItem
	for len(candidates) > 0 {
		batch := candidates[:min(50, len(candidates))]
		candidates = candidates[len(batch):]
		var ids []string
		for _, it := range batch {
			ids = append(ids, it.VideoID)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, youtubeAPIBaseURL+"/videos/getRating?id="+url.QueryEscape(strings.Join(ids, ",")), nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := c.http.Do(req)
		if err != nil {
			return fmt.Errorf("getRating unavailable")
		}
		var payload struct {
			Items []struct{ VideoID, Rating string }
		}
		err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&payload)
		res.Body.Close()
		if res.StatusCode != 200 || err != nil {
			return fmt.Errorf("getRating HTTP %d", res.StatusCode)
		}
		ratings := map[string]string{}
		for _, it := range payload.Items {
			ratings[it.VideoID] = it.Rating
		}
		for _, it := range batch {
			if ratings[it.VideoID] == "like" {
				verified = append(verified, it)
			}
		}
	}
	if len(verified) > 0 {
		r.Items = mergeLikes(r.Items, verified)
		r.Source += "+getRating"
		r.Rows = len(r.Items)
		r.Truncated = r.Rows != *r.Expected
	}
	return nil
}
