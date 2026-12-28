package mcpeco

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpproto"
	"github.com/tranducanh3103/harness-agent/internal/pkg/httputil"
	"github.com/tranducanh3103/harness-agent/internal/pkg/textutil"
)

const discordMaxAttachmentBytes = int64(50 * 1024 * 1024)

var discordSnowflakeRe = regexp.MustCompile(`^[0-9]{15,22}$`)

type discordRESTClient struct {
	token   string
	baseURL string
	guildID string
	http    *http.Client
}

type discordMsgAttachment struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type"`
	URL         string `json:"url"`
}

type discordMsgEmbed struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	URL         string `json:"url"`
}

type discordMsg struct {
	ID        string `json:"id"`
	ChannelID string `json:"channel_id"`
	Timestamp string `json:"timestamp"`
	Content   string `json:"content"`
	Author    struct {
		ID       string `json:"id"`
		Username string `json:"username"`
	} `json:"author"`
	Attachments      []discordMsgAttachment `json:"attachments"`
	Embeds           []discordMsgEmbed      `json:"embeds"`
	MessageReference *struct {
		MessageID string `json:"message_id"`
		ChannelID string `json:"channel_id"`
	} `json:"message_reference"`
}

func newDiscordRESTClient() *discordRESTClient {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("DISCORD_API_BASE")), "/")
	if base == "" {
		base = "https://discord.com/api/v10"
	}
	return &discordRESTClient{
		token:   strings.TrimSpace(os.Getenv("DISCORD_BOT_TOKEN")),
		baseURL: base,
		guildID: strings.TrimSpace(os.Getenv("DISCORD_GUILD_ID")),
		http:    httputil.NewLowMemClient(60 * time.Second),
	}
}

func (d *discordRESTClient) doGetJSON(ctx context.Context, path string, dst any) error {
	if d.token == "" {
		return errors.New("DISCORD_BOT_TOKEN chưa được cấu hình cho fxz-mcp")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.baseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bot "+d.token)
	req.Header.Set("Accept", "application/json")
	resp, err := d.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("discord API HTTP %d: %s", resp.StatusCode, strings.TrimSpace(textutil.TruncateUTF8(string(raw), 240)))
	}
	return json.Unmarshal(raw, dst)
}

func (d *discordRESTClient) ensureAllowedChannel(ctx context.Context, channelID string) error {
	channelID = strings.TrimSpace(channelID)
	if !discordSnowflakeRe.MatchString(channelID) {
		return fmt.Errorf("channel_id không hợp lệ: %q", channelID)
	}
	// Fast path: matches known configured env channel IDs.
	for _, envKey := range []string{
		"DISCORD_CLOUDREVE_CHANNEL_ID",
		"DISCORD_WAVELINK_CHANNEL_ID",
		"DISCORD_MEMOSTACK_CHANNEL_ID",
		"DISCORD_NODEPILOT_CHANNEL_ID",
		"DISCORD_NOTIFY_CHANNEL_ID",
		"DISCORD_ANNOUNCE_CHANNEL_ID",
		"DISCORD_BOOT_CHANNEL_ID",
	} {
		if strings.TrimSpace(os.Getenv(envKey)) == channelID {
			return nil
		}
	}
	if d.guildID == "" {
		return nil
	}
	var ch struct {
		ID      string `json:"id"`
		GuildID string `json:"guild_id"`
	}
	if err := d.doGetJSON(ctx, "/channels/"+channelID, &ch); err != nil {
		return fmt.Errorf("không thể kiểm tra kênh Discord: %w", err)
	}
	if ch.GuildID != "" && ch.GuildID != d.guildID {
		return errors.New("từ chối truy cập kênh nằm ngoài server Discord được cấu hình")
	}
	return nil
}

func compactDiscordMsg(m discordMsg, includeFullText bool) map[string]any {
	content := m.Content
	if !includeFullText {
		content = textutil.TruncateUTF8(content, 600)
	}
	atts := make([]map[string]any, 0, len(m.Attachments))
	for i, a := range m.Attachments {
		atts = append(atts, map[string]any{
			"index":        i,
			"id":           a.ID,
			"filename":     a.Filename,
			"size":         a.Size,
			"content_type": a.ContentType,
		})
	}
	out := map[string]any{
		"id":          m.ID,
		"channel_id":  m.ChannelID,
		"author":      m.Author.Username,
		"timestamp":   m.Timestamp,
		"content":     content,
		"attachments": atts,
	}
	if len(m.Embeds) > 0 {
		embeds := make([]map[string]any, 0, len(m.Embeds))
		for _, e := range m.Embeds {
			embeds = append(embeds, map[string]any{
				"title":       textutil.TruncateUTF8(e.Title, 160),
				"description": textutil.TruncateUTF8(e.Description, 400),
				"url":         e.URL,
			})
		}
		out["embeds"] = embeds
	}
	if m.MessageReference != nil && m.MessageReference.MessageID != "" {
		out["reply_to_message_id"] = m.MessageReference.MessageID
		if m.MessageReference.ChannelID != "" {
			out["reply_to_channel_id"] = m.MessageReference.ChannelID
		}
	}
	return out
}

func formatDiscordMessageMarkdown(m discordMsg) string {
	var b strings.Builder
	b.WriteString("# Tin nhắn Discord\n\n")
	fmt.Fprintf(&b, "- **Tác giả:** %s\n", m.Author.Username)
	fmt.Fprintf(&b, "- **Thời gian:** %s\n", m.Timestamp)
	fmt.Fprintf(&b, "- **Message ID:** `%s`\n", m.ID)
	fmt.Fprintf(&b, "- **Channel ID:** `%s`\n\n", m.ChannelID)
	if strings.TrimSpace(m.Content) != "" {
		b.WriteString("## Nội dung\n\n")
		b.WriteString(strings.TrimSpace(m.Content))
		b.WriteString("\n\n")
	}
	if len(m.Embeds) > 0 {
		b.WriteString("## Embeds\n\n")
		for _, e := range m.Embeds {
			if e.Title != "" {
				fmt.Fprintf(&b, "### %s\n", e.Title)
			}
			if e.Description != "" {
				b.WriteString(e.Description + "\n")
			}
			if e.URL != "" {
				fmt.Fprintf(&b, "Link: %s\n", e.URL)
			}
			b.WriteString("\n")
		}
	}
	if len(m.Attachments) > 0 {
		b.WriteString("## Tệp đính kèm\n\n")
		for _, a := range m.Attachments {
			fmt.Fprintf(&b, "- `%s` (%d bytes, %s)\n", a.Filename, a.Size, a.ContentType)
		}
	}
	return b.String()
}

func defaultDiscordStagingDir() string {
	if envDir := strings.TrimSpace(os.Getenv("FXZ_CLOUDREVE_SHARED_STAGE_DIR")); envDir != "" {
		return envDir
	}
	if st, err := os.Stat("/opt/harness-agent/data"); err == nil && st.IsDir() {
		return "/opt/harness-agent/data/media/cloudreve-staging"
	}
	return filepath.Join(os.TempDir(), "fxz-staging")
}

func sanitizeDiscordFilename(name string) string {
	base := filepath.Base(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/"))
	base = strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|' {
			return '_'
		}
		return r
	}, base)
	if base == "" || base == "." || base == ".." {
		return "file.bin"
	}
	return base
}

func registerDiscordHistoryTools(srv *mcpproto.Server, cr *CloudreveClient) {
	dc := newDiscordRESTClient()

	srv.Register(mcpproto.Tool{
		Name:        "discord_list_messages",
		Description: "List recent messages (text, embeds, attachment metadata for images/PDFs/docs/videos/files) from a Discord channel so Harness can inspect or re-fetch older messages/files.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"channel_id"},
			"properties": map[string]any{
				"channel_id": map[string]any{"type": "string", "description": "Discord channel snowflake ID."},
				"limit":      map[string]any{"type": "integer", "description": "1-30 messages (default 10)."},
				"before":     map[string]any{"type": "string", "description": "Optional message ID to paginate backwards."},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				ChannelID string `json:"channel_id"`
				Limit     int    `json:"limit"`
				Before    string `json:"before"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if err := dc.ensureAllowedChannel(ctx, in.ChannelID); err != nil {
				return "", err
			}
			if in.Limit <= 0 {
				in.Limit = 10
			}
			if in.Limit > 30 {
				in.Limit = 30
			}
			q := url.Values{}
			q.Set("limit", strconv.Itoa(in.Limit))
			if before := strings.TrimSpace(in.Before); before != "" {
				if !discordSnowflakeRe.MatchString(before) {
					return "", fmt.Errorf("before message ID không hợp lệ: %q", before)
				}
				q.Set("before", before)
			}
			var msgs []discordMsg
			if err := dc.doGetJSON(ctx, "/channels/"+strings.TrimSpace(in.ChannelID)+"/messages?"+q.Encode(), &msgs); err != nil {
				return "", err
			}
			items := make([]map[string]any, 0, len(msgs))
			for _, m := range msgs {
				items = append(items, compactDiscordMsg(m, false))
			}
			return marshalJSON(map[string]any{
				"channel_id": in.ChannelID,
				"count":      len(items),
				"messages":   items,
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "discord_get_message",
		Description: "Fetch one specific Discord message (full text, embeds, attachment metadata, reply reference) by channel_id and message_id.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"channel_id", "message_id"},
			"properties": map[string]any{
				"channel_id": map[string]any{"type": "string"},
				"message_id": map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				ChannelID string `json:"channel_id"`
				MessageID string `json:"message_id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if err := dc.ensureAllowedChannel(ctx, in.ChannelID); err != nil {
				return "", err
			}
			if !discordSnowflakeRe.MatchString(strings.TrimSpace(in.MessageID)) {
				return "", fmt.Errorf("message_id không hợp lệ: %q", in.MessageID)
			}
			var msg discordMsg
			if err := dc.doGetJSON(ctx, "/channels/"+strings.TrimSpace(in.ChannelID)+"/messages/"+strings.TrimSpace(in.MessageID), &msg); err != nil {
				return "", err
			}
			return marshalJSON(compactDiscordMsg(msg, true))
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "discord_fetch_attachment_to_cloudreve",
		Description: "Re-fetch a Discord message's fresh attachment (image, PDF, doc, zip, video, audio, etc.) OR save its text/embed content as Markdown directly into Cloudreve.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"channel_id", "message_id"},
			"properties": map[string]any{
				"channel_id":       map[string]any{"type": "string"},
				"message_id":       map[string]any{"type": "string"},
				"attachment_index": map[string]any{"type": "integer", "description": "0-based attachment index (default 0)."},
				"dst_dir":          map[string]any{"type": "string", "description": "Cloudreve destination folder (default '/')."},
				"filename":         map[string]any{"type": "string", "description": "Optional override filename."},
				"save_text_as_md":  map[string]any{"type": "boolean", "description": "Set true to archive message text/embeds as a .md file."},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				ChannelID       string `json:"channel_id"`
				MessageID       string `json:"message_id"`
				AttachmentIndex int    `json:"attachment_index"`
				DstDir          string `json:"dst_dir"`
				Filename        string `json:"filename"`
				SaveTextAsMD    bool   `json:"save_text_as_md"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if err := dc.ensureAllowedChannel(ctx, in.ChannelID); err != nil {
				return "", err
			}
			if !discordSnowflakeRe.MatchString(strings.TrimSpace(in.MessageID)) {
				return "", fmt.Errorf("message_id không hợp lệ: %q", in.MessageID)
			}
			dstDir := strings.TrimSpace(in.DstDir)
			if dstDir == "" {
				dstDir = "/"
			}
			var msg discordMsg
			if err := dc.doGetJSON(ctx, "/channels/"+strings.TrimSpace(in.ChannelID)+"/messages/"+strings.TrimSpace(in.MessageID), &msg); err != nil {
				return "", err
			}

			stageDir := defaultDiscordStagingDir()
			if err := os.MkdirAll(stageDir, 0o700); err != nil {
				return "", fmt.Errorf("tạo thư mục staging thất bại: %w", err)
			}

			if in.SaveTextAsMD || len(msg.Attachments) == 0 {
				if strings.TrimSpace(msg.Content) == "" && len(msg.Embeds) == 0 {
					return "", errors.New("tin nhắn không có tệp đính kèm hay nội dung văn bản để lưu")
				}
				name := strings.TrimSpace(in.Filename)
				if name == "" {
					name = "discord-note-" + msg.ID + ".md"
				}
				if !strings.HasSuffix(strings.ToLower(name), ".md") && !strings.HasSuffix(strings.ToLower(name), ".txt") {
					name += ".md"
				}
				name = sanitizeDiscordFilename(name)
				tmpFile, err := os.CreateTemp(stageDir, "cr-msg-*-"+name)
				if err != nil {
					return "", err
				}
				tmpPath := tmpFile.Name()
				defer func() { _ = os.Remove(tmpPath) }()
				if _, err := tmpFile.WriteString(formatDiscordMessageMarkdown(msg)); err != nil {
					_ = tmpFile.Close()
					return "", err
				}
				_ = tmpFile.Close()
				item, err := cr.UploadFromLocal(ctx, tmpPath, dstDir, name)
				if err != nil {
					return "", err
				}
				return marshalJSON(map[string]any{
					"ok":            true,
					"kind":          "message_markdown",
					"file":          item,
					"web_url":       item.WebURL,
					"tailscale_url": CloudreveTailscaleURL,
				})
			}

			idx := in.AttachmentIndex
			if idx < 0 || idx >= len(msg.Attachments) {
				return "", fmt.Errorf("attachment_index %d không hợp lệ (tin nhắn có %d tệp đính kèm)", idx, len(msg.Attachments))
			}
			att := msg.Attachments[idx]
			if att.Size > discordMaxAttachmentBytes {
				return "", fmt.Errorf("tệp %q (%d bytes) vượt giới hạn 50 MB qua bot; vui lòng tải trực tiếp qua Tailscale HTTPS: %s", att.Filename, att.Size, CloudreveTailscaleURL)
			}
			name := strings.TrimSpace(in.Filename)
			if name == "" {
				name = att.Filename
			}
			name = sanitizeDiscordFilename(name)

			req, err := http.NewRequestWithContext(ctx, http.MethodGet, att.URL, nil)
			if err != nil {
				return "", err
			}
			resp, err := dc.http.Do(req)
			if err != nil {
				return "", fmt.Errorf("tải tệp từ Discord thất bại: %w", err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode >= 300 {
				return "", fmt.Errorf("tải tệp Discord HTTP %d", resp.StatusCode)
			}
			tmpFile, err := os.CreateTemp(stageDir, "cr-att-*-"+name)
			if err != nil {
				return "", err
			}
			tmpPath := tmpFile.Name()
			defer func() { _ = os.Remove(tmpPath) }()
			n, err := io.Copy(tmpFile, io.LimitReader(resp.Body, discordMaxAttachmentBytes+1))
			_ = tmpFile.Close()
			if err != nil {
				return "", err
			}
			if n > discordMaxAttachmentBytes {
				return "", errors.New("tệp vượt giới hạn 50 MB")
			}

			item, err := cr.UploadFromLocal(ctx, tmpPath, dstDir, name)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{
				"ok":            true,
				"kind":          "attachment",
				"source_msg_id": msg.ID,
				"file":          item,
				"web_url":       item.WebURL,
				"tailscale_url": CloudreveTailscaleURL,
			})
		},
	})
}
