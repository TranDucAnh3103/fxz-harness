package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/pkg/httputil"
	"github.com/tranducanh3103/harness-agent/internal/pkg/textutil"
)

// DiscordNotifier sends PR review alerts directly to Discord via Webhook URL or Bot REST API.
type DiscordNotifier struct {
	webhookURL string
	botToken   string
	channelID  string
	httpClient *http.Client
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

// SendAlert posts a concise message capped to Discord's 2000-char limit to the default channel/webhook.
func (d *DiscordNotifier) SendAlert(ctx context.Context, message string) error {
	return d.SendToChannel(ctx, d.channelID, message)
}

// SendToChannel posts a capped message directly to targetChannelID (falling back to webhookURL if no botToken).
func (d *DiscordNotifier) SendToChannel(ctx context.Context, targetChannelID, message string) error {
	content := textutil.TruncateUTF8(textutil.LimitDiscordLinkEmbeds(message, 1), 1950)
	payload, err := json.Marshal(map[string]string{"content": content})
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
		body, _ := httputil.ReadBounded(resp.Body, 64*1024)
		return fmt.Errorf("discord api error (status %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}
