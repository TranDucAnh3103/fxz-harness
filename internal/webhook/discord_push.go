package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/pkg/httputil"
	"github.com/tranducanh3103/harness-agent/internal/pkg/textutil"
)

const (
	embedColorRed        = 0xEF4444
	embedColorAmber      = 0xF59E0B
	embedColorGreen      = 0x22C55E
	embedColorIndigo     = 0x5865F2
	embedColorPurple     = 0x8B5CF6
	maxEmbedPreviewRunes = 120

	discordComponentTypeActionRow = 1
	discordComponentTypeButton    = 2

	discordButtonPrimary   = 1
	discordButtonSecondary = 2
	discordButtonSuccess   = 3
	discordButtonDanger    = 4
	discordButtonLink      = 5
)

// DiscordButton represents a clickable Discord button inside an ActionRow.
type DiscordButton struct {
	Type     int    `json:"type"`
	Style    int    `json:"style"`
	Label    string `json:"label"`
	CustomID string `json:"custom_id,omitempty"`
	URL      string `json:"url,omitempty"`
}

// DiscordActionRow represents a row of up to 5 Discord message components.
type DiscordActionRow struct {
	Type       int             `json:"type"`
	Components []DiscordButton `json:"components"`
}

func makeCustomButton(label, customID string, style int) DiscordButton {
	return DiscordButton{
		Type:     discordComponentTypeButton,
		Style:    style,
		Label:    textutil.TruncateUTF8(strings.TrimSpace(label), 80),
		CustomID: strings.TrimSpace(customID),
	}
}

func makeLinkButton(label, rawURL string) DiscordButton {
	return DiscordButton{
		Type:  discordComponentTypeButton,
		Style: discordButtonLink,
		Label: textutil.TruncateUTF8(strings.TrimSpace(label), 80),
		URL:   strings.TrimSpace(rawURL),
	}
}

func makeActionRow(buttons ...DiscordButton) DiscordActionRow {
	var clean []DiscordButton
	for _, b := range buttons {
		if b.Label == "" {
			continue
		}
		if b.Style == discordButtonLink {
			if b.URL == "" {
				continue
			}
			b.CustomID = ""
		} else if b.CustomID == "" {
			continue
		}
		clean = append(clean, b)
		if len(clean) >= 5 {
			break
		}
	}
	return DiscordActionRow{
		Type:       discordComponentTypeActionRow,
		Components: clean,
	}
}

var mdLinkRegex = regexp.MustCompile(`\[([^\]]+)\]\(([^)]+)\)`)

// DiscordEmbedField represents one field inside a Discord Rich Embed card.
type DiscordEmbedField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline,omitempty"`
}

// DiscordEmbedFooter renders subtle footer text on a Discord Rich Embed card.
type DiscordEmbedFooter struct {
	Text string `json:"text"`
}

// DiscordEmbed models a Discord Rich Embed payload for clean mobile-friendly alerts.
type DiscordEmbed struct {
	Title               string              `json:"title,omitempty"`
	Description         string              `json:"description,omitempty"`
	URL                 string              `json:"url,omitempty"`
	Color               int                 `json:"color,omitempty"`
	Timestamp           string              `json:"timestamp,omitempty"`
	Fields              []DiscordEmbedField `json:"fields,omitempty"`
	Footer              *DiscordEmbedFooter `json:"footer,omitempty"`
	NotificationPreview string              `json:"-"`
	Components          []DiscordActionRow  `json:"-"`
}

// DiscordAllowedMentions explicitly whitelists which users/roles trigger unread badge notifications.
type DiscordAllowedMentions struct {
	Parse []string `json:"parse"`
	Users []string `json:"users,omitempty"`
}

// DiscordNotifier sends alerts directly to Discord via Webhook URL or Bot REST API.
type DiscordNotifier struct {
	webhookURL  string
	botToken    string
	channelID   string
	ownerUserID string
	httpClient  *http.Client
}

// NewDiscordNotifier builds a Discord push client using Webhook URL (preferred) or Bot Token + Channel ID.
func NewDiscordNotifier(webhookURL, botToken, channelID string, httpClient *http.Client) *DiscordNotifier {
	if httpClient == nil {
		httpClient = httputil.NewLowMemClient(10 * time.Second)
	}
	return &DiscordNotifier{
		webhookURL: strings.TrimSpace(webhookURL),
		botToken:   strings.TrimSpace(botToken),
		channelID:  strings.TrimSpace(channelID),
		httpClient: httpClient,
	}
}

// SetOwnerUserID configures the Discord owner user ID mentioned subtly (`-# <@id>`)
// so proactive alerts and questions trigger Discord's red unread counter badge.
func (d *DiscordNotifier) SetOwnerUserID(userID string) {
	if d == nil {
		return
	}
	d.ownerUserID = strings.TrimSpace(userID)
}

func (d *DiscordNotifier) ownerPingContent(base string) (string, *DiscordAllowedMentions) {
	id := strings.TrimSpace(d.ownerUserID)
	if id == "" {
		return base, nil
	}
	am := &DiscordAllowedMentions{
		Parse: []string{},
		Users: []string{id},
	}
	tag := "<@" + id + ">"
	if strings.Contains(base, tag) || strings.Contains(base, "<@!"+id+">") {
		return base, am
	}
	pingLine := "-# " + tag
	if strings.TrimSpace(base) == "" {
		return pingLine, am
	}
	combined := textutil.TruncateUTF8(base, 1950-len(pingLine)-2) + "\n" + pingLine
	return combined, am
}

// SendAlert posts a concise message capped to Discord's 2000-char limit to the default channel/webhook.
func (d *DiscordNotifier) SendAlert(ctx context.Context, message string) error {
	return d.SendToChannel(ctx, d.channelID, message)
}

// SendToChannel posts a capped message directly to targetChannelID (falling back to webhookURL if no botToken).
func (d *DiscordNotifier) SendToChannel(ctx context.Context, targetChannelID, message string) error {
	trimmed := strings.TrimLeft(message, "\r\n")
	content := textutil.TruncateUTF8(textutil.LimitDiscordLinkEmbeds(trimmed, 1), 1950)
	content, allowed := d.ownerPingContent(content)
	body := map[string]any{
		"content": content,
	}
	if allowed != nil {
		body["allowed_mentions"] = allowed
	}
	return d.postJSON(ctx, targetChannelID, body)
}

// SendEmbedAlert posts a Rich Embed card to the default channel/webhook.
func (d *DiscordNotifier) SendEmbedAlert(ctx context.Context, embed DiscordEmbed) error {
	return d.SendEmbedToChannel(ctx, d.channelID, embed)
}

// SendEmbedToChannel posts a Rich Embed card (with a clean notification preview + owner ping) to targetChannelID.
func (d *DiscordNotifier) SendEmbedToChannel(ctx context.Context, targetChannelID string, embed DiscordEmbed) error {
	norm := sanitizeEmbed(embed)
	if strings.TrimSpace(norm.Timestamp) == "" {
		norm.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	body := map[string]any{
		"embeds": []DiscordEmbed{norm},
	}
	if rows := filterDiscordComponents(embed.Components, d.botToken != ""); len(rows) > 0 {
		body["components"] = rows
	}
	if id := strings.TrimSpace(d.ownerUserID); id != "" {
		allowed := &DiscordAllowedMentions{
			Parse: []string{},
			Users: []string{id},
		}
		preview := deriveEmbedPreview(embed)
		if preview != "" {
			body["content"] = preview + " · <@" + id + ">"
		} else {
			body["content"] = "<@" + id + ">"
		}
		body["allowed_mentions"] = allowed
	}
	return d.postJSON(ctx, targetChannelID, body)
}

func deriveEmbedPreview(e DiscordEmbed) string {
	candidate := strings.TrimSpace(e.NotificationPreview)
	if candidate == "" {
		candidate = strings.TrimSpace(e.Title)
	}
	if candidate == "" {
		for _, line := range strings.Split(e.Description, "\n") {
			if t := strings.TrimSpace(line); t != "" {
				candidate = t
				break
			}
		}
	}
	return cleanNotificationPreview(candidate, maxEmbedPreviewRunes)
}

func cleanNotificationPreview(raw string, maxRunes int) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = mdLinkRegex.ReplaceAllString(s, "$1")
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "__", "")
	s = strings.ReplaceAll(s, "`", "")

	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	parts := make([]string, 0, len(lines))
	for _, line := range lines {
		l := strings.TrimSpace(line)
		l = strings.TrimPrefix(l, "-# ")
		l = strings.TrimLeft(l, "#>")
		l = strings.TrimSpace(l)
		l = strings.TrimPrefix(l, "• ")
		l = strings.TrimPrefix(l, "- ")
		l = strings.TrimSpace(l)
		if l != "" {
			parts = append(parts, l)
		}
	}
	cleaned := strings.Join(strings.Fields(strings.Join(parts, " ")), " ")
	if maxRunes <= 0 || cleaned == "" {
		return cleaned
	}
	runes := []rune(cleaned)
	if len(runes) <= maxRunes {
		return cleaned
	}
	if maxRunes <= 1 {
		return string(runes[:maxRunes])
	}
	return strings.TrimRight(string(runes[:maxRunes-1]), " ") + "…"
}

func filterDiscordComponents(rows []DiscordActionRow, allowCustomButtons bool) []DiscordActionRow {
	if len(rows) == 0 {
		return nil
	}
	var out []DiscordActionRow
	for _, r := range rows {
		var kept []DiscordButton
		for _, btn := range r.Components {
			if btn.Label == "" {
				continue
			}
			if btn.Style == discordButtonLink {
				if btn.URL != "" {
					kept = append(kept, btn)
				}
				continue
			}
			if allowCustomButtons && btn.CustomID != "" {
				kept = append(kept, btn)
			}
		}
		if len(kept) > 0 {
			out = append(out, DiscordActionRow{
				Type:       discordComponentTypeActionRow,
				Components: kept,
			})
		}
		if len(out) >= 5 {
			break
		}
	}
	return out
}

func sanitizeEmbed(e DiscordEmbed) DiscordEmbed {
	e.Title = textutil.TruncateUTF8(strings.TrimSpace(e.Title), 256)
	e.Description = textutil.TruncateUTF8(strings.TrimSpace(e.Description), 3800)
	e.URL = strings.TrimSpace(e.URL)
	if len(e.Fields) > 25 {
		e.Fields = e.Fields[:25]
	}
	for i := range e.Fields {
		e.Fields[i].Name = textutil.TruncateUTF8(strings.TrimSpace(e.Fields[i].Name), 256)
		if e.Fields[i].Name == "" {
			e.Fields[i].Name = "\u200b"
		}
		e.Fields[i].Value = textutil.TruncateUTF8(strings.TrimSpace(e.Fields[i].Value), 1000)
		if e.Fields[i].Value == "" {
			e.Fields[i].Value = "-"
		}
	}
	if e.Footer != nil {
		e.Footer.Text = textutil.TruncateUTF8(strings.TrimSpace(e.Footer.Text), 2048)
		if e.Footer.Text == "" {
			e.Footer = nil
		}
	}
	return e
}

func (d *DiscordNotifier) postJSON(ctx context.Context, targetChannelID string, body map[string]any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshal discord alert: %w", err)
	}

	var endpoint string
	var authHeader string
	switch {
	case d.botToken != "" && strings.TrimSpace(targetChannelID) != "":
		endpoint = fmt.Sprintf("https://discord.com/api/v10/channels/%s/messages", strings.TrimSpace(targetChannelID))
		authHeader = "Bot " + d.botToken
	case d.webhookURL != "":
		endpoint = d.webhookURL
	case d.botToken != "" && d.channelID != "":
		endpoint = fmt.Sprintf("https://discord.com/api/v10/channels/%s/messages", d.channelID)
		authHeader = "Bot " + d.botToken
	default:
		return errors.New("neither DISCORD_PR_WEBHOOK_URL nor DISCORD_BOT_TOKEN+channelID is set")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("create discord request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}

	resp, err := d.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("send discord alert: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBody, _ := httputil.ReadBounded(resp.Body, 64*1024)
		return fmt.Errorf("discord api error (status %d): %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return nil
}
