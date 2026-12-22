package mcpeco

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
)

func (c *YouTubeClient) TrySingleLike(ctx context.Context, channel, id string) (string, error) {
	if c.account == nil || !regexp.MustCompile("^[A-Za-z0-9_-]{11}$").MatchString(id) {
		return "", fmt.Errorf("Chỉ dùng tài khoản /yt-watch và một ID video.")
	}
	owner, err := c.MyChannel(ctx)
	if err != nil || owner.ID != channel {
		return "", fmt.Errorf("Không xác nhận được kênh YouTube.")
	}
	token, ok, err := c.fetchAccessToken(ctx)
	if err != nil || !ok || token == "" {
		return "", fmt.Errorf("Không lấy được quyền truy cập.")
	}
	call := func(method, path string, out any) error {
		req, err := http.NewRequestWithContext(ctx, method, youtubeAPIBaseURL+path, nil)
		if err != nil {
			return fmt.Errorf("URL không hợp lệ")
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := c.http.Do(req)
		if err != nil {
			return fmt.Errorf("Không nhận được phản hồi YouTube. Hãy kiểm tra trực tiếp trước khi thử lại.")
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("YouTube HTTP %d", resp.StatusCode)
		}
		if out != nil {
			return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
		}
		return nil
	}
	read := func() (string, error) {
		var p struct {
			Items []struct{ VideoID, Rating string }
		}
		if err := call("GET", "/videos/getRating?id="+id, &p); err != nil {
			return "", err
		}
		if len(p.Items) != 1 || p.Items[0].VideoID != id {
			return "", fmt.Errorf("Không xác nhận được ID.")
		}
		return p.Items[0].Rating, nil
	}
	before, err := read()
	if err != nil {
		return "", err
	}
	if before != "none" {
		return "Giữ nguyên trạng thái " + before + ". Không gửi yêu cầu ghi.", nil
	}
	if err := call("POST", "/videos/rate?rating=like&id="+url.QueryEscape(id), nil); err != nil {
		return "", err
	}
	after, err := read()
	if err != nil {
		return "", fmt.Errorf("YouTube đã nhận yêu cầu. Chưa đọc lại được trạng thái.")
	}
	var list struct{ Items []struct{ ID string } }
	status := "chưa kiểm tra được"
	if call("GET", "/playlistItems?part=id&playlistId=LL&videoId="+id, &list) == nil {
		status = "chưa tìm thấy"
		if len(list.Items) > 0 {
			status = "đã tìm thấy"
		}
	}
	return fmt.Sprintf("YouTube đã nhận yêu cầu. Trạng thái trước: none, sau: %s. Danh sách Video đã thích: %s.", after, status), nil
}
