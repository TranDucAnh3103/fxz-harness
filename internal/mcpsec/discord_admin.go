package mcpsec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/vault"
)

type DiscordAdminClient struct {
	token   string
	guildID string
	vault   *vault.Vault
	http    *http.Client
}

type KnownBotEntry struct {
	Name        string `json:"name"`
	ClientID    string `json:"client_id"`
	Category    string `json:"category"`
	Permissions string `json:"permissions"`
	Note        string `json:"note"`
}

var knownBotCatalog = []KnownBotEntry{
	{Name: "Jockie Music", ClientID: "411916947773587456", Category: "music", Permissions: "36700160", Note: "Bot nghe nhạc đa nguồn phổ biến cho kênh Voice"},
	{Name: "FredBoat", ClientID: "184405311681986560", Category: "music", Permissions: "36700160", Note: "Bot phát nhạc chất lượng cao trong Voice Channel"},
	{Name: "Chip", ClientID: "614109280508968980", Category: "music", Permissions: "36700160", Note: "Bot nghe nhạc miễn phí giao diện nút bấm"},
	{Name: "Lofi Radio", ClientID: "944016826751389717", Category: "music", Permissions: "36700160", Note: "Phát radio Lo-fi 24/7 trong Voice Channel"},
	{Name: "Pancake", ClientID: "239631525350604801", Category: "music", Permissions: "36700160", Note: "Bot nhạc + tiện ích quản lý server"},
	{Name: "Carl-bot", ClientID: "235148962103951360", Category: "utility", Permissions: "8", Note: "Tự động phân quyền role, log & moderation"},
	{Name: "MEE6", ClientID: "159985870458322944", Category: "utility", Permissions: "8", Note: "Quản trị server & chào mừng thành viên"},
}

func NewDiscordAdminClient(v *vault.Vault) *DiscordAdminClient {
	gid := strings.TrimSpace(os.Getenv("DISCORD_GUILD_ID"))
	if gid == "" {
		gid = "1578704224639000586"
	}
	return &DiscordAdminClient{
		token:   strings.TrimSpace(os.Getenv("DISCORD_BOT_TOKEN")),
		guildID: gid,
		vault:   v,
		http:    &http.Client{Timeout: 15 * time.Second},
	}
}

func (d *DiscordAdminClient) doAPI(ctx context.Context, method, path string, body any) ([]byte, error) {
	if d.token == "" {
		return nil, errors.New("chưa cấu hình DISCORD_BOT_TOKEN cho mcp-security")
	}
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://discord.com/api/v10"+path, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bot "+d.token)
	req.Header.Set("User-Agent", "FXZ-Harness-Admin/0.6")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := d.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("discord %s %s HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return raw, nil
}

func (d *DiscordAdminClient) ensureSensitivePIN(pin, purpose string) error {
	if d.vault == nil {
		return errors.New("vault chưa khởi tạo")
	}
	if strings.TrimSpace(pin) != "" {
		_, err := d.vault.VerifyFreshSensitivePIN("owner", pin, purpose)
		return err
	}
	_, ok, err := d.vault.HasFreshSensitiveApproval("owner")
	if err != nil {
		return err
	}
	if !ok {
		return vault.ErrSensitiveAuth
	}
	return nil
}

func (d *DiscordAdminClient) ListBots(ctx context.Context) ([]map[string]any, error) {
	raw, err := d.doAPI(ctx, http.MethodGet, fmt.Sprintf("/guilds/%s/members?limit=200", d.guildID), nil)
	if err != nil {
		return nil, err
	}
	var members []struct {
		Nick  string   `json:"nick"`
		Roles []string `json:"roles"`
		User  struct {
			ID       string `json:"id"`
			Username string `json:"username"`
			Bot      bool   `json:"bot"`
		} `json:"user"`
	}
	if err := json.Unmarshal(raw, &members); err != nil {
		return nil, err
	}
	var bots []map[string]any
	for _, m := range members {
		if !m.User.Bot {
			continue
		}
		bots = append(bots, map[string]any{
			"id":       m.User.ID,
			"username": m.User.Username,
			"nick":     m.Nick,
			"roles":    len(m.Roles),
		})
	}
	return bots, nil
}

func (d *DiscordAdminClient) InviteBot(botName, customClientID string) map[string]any {
	q := strings.ToLower(strings.TrimSpace(botName))
	cid := strings.TrimSpace(customClientID)
	perms := "36700160" // Connect + Speak + Send Messages + Embed Links + Use Voice Activity
	matchedName := botName
	note := "Link mời trực tiếp vào server Discord của bạn."

	if cid == "" && q != "" {
		for _, entry := range knownBotCatalog {
			if strings.Contains(strings.ToLower(entry.Name), q) || strings.Contains(q, strings.ToLower(entry.Name)) {
				cid = entry.ClientID
				perms = entry.Permissions
				matchedName = entry.Name
				note = entry.Note
				break
			}
		}
		if cid == "" && (strings.Contains(q, "nhạc") || strings.Contains(q, "music")) {
			// Return full music bot choices if user asked generically for a music bot.
			var choices []map[string]any
			for _, e := range knownBotCatalog {
				if e.Category == "music" {
					choices = append(choices, map[string]any{
						"name":       e.Name,
						"note":       e.Note,
						"invite_url": buildDiscordInviteURL(e.ClientID, d.guildID, e.Permissions),
					})
				}
			}
			return map[string]any{
				"ok":         true,
				"guild_id":   d.guildID,
				"music_bots": choices,
				"note":       "Theo quy định bảo mật OAuth2 của Discord, bot ngoài cần chủ server bấm 1 lần vào link mời để cấp quyền vào server.",
			}
		}
	}

	if cid == "" {
		return map[string]any{
			"ok":      false,
			"catalog": knownBotCatalog,
			"message": "Không tìm thấy tên bot trong danh mục sẵn; hãy cung cấp client_id của bot muốn thêm hoặc chọn trong danh mục gợi ý.",
		}
	}

	return map[string]any{
		"ok":         true,
		"bot_name":   matchedName,
		"client_id":  cid,
		"guild_id":   d.guildID,
		"invite_url": buildDiscordInviteURL(cid, d.guildID, perms),
		"note":       note + " (Bấm link chọn Authorize 1 lần trên trình duyệt/Discord để bot vào server ngay).",
	}
}

func buildDiscordInviteURL(clientID, guildID, perms string) string {
	v := url.Values{}
	v.Set("client_id", strings.TrimSpace(clientID))
	v.Set("permissions", perms)
	v.Set("scope", "bot applications.commands")
	v.Set("guild_id", strings.TrimSpace(guildID))
	v.Set("disable_guild_select", "false")
	return "https://discord.com/oauth2/authorize?" + v.Encode()
}

func (d *DiscordAdminClient) RemoveBot(ctx context.Context, botTarget, pin string) (map[string]any, error) {
	if err := d.ensureSensitivePIN(pin, "discord_remove_bot"); err != nil {
		return map[string]any{
			"blocked_requires_pin": true,
			"reason":               err.Error(),
			"instruction":          "Xóa bot khỏi Discord bắt buộc xác thực mã PIN Root 6 số (dùng /sec-verify-pin hoặc đọc mã PIN qua giọng nói trong jarvis-voice).",
		}, nil
	}
	target := strings.ToLower(strings.TrimSpace(botTarget))
	if target == "" {
		return nil, errors.New("cần cung cấp bot_target (tên hoặc ID bot cần xóa)")
	}
	bots, err := d.ListBots(ctx)
	if err != nil {
		return nil, err
	}
	var matches []struct{ id, name string }
	for _, b := range bots {
		id, _ := b["id"].(string)
		uname, _ := b["username"].(string)
		nick, _ := b["nick"].(string)
		if id == botTarget {
			matches = []struct{ id, name string }{{id: id, name: uname}}
			break
		}
		if strings.Contains(strings.ToLower(uname), target) || strings.Contains(strings.ToLower(nick), target) {
			matches = append(matches, struct{ id, name string }{id: id, name: uname})
		}
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("không tìm thấy bot %q trong server", botTarget)
	}
	if len(matches) > 1 {
		names := make([]string, 0, len(matches))
		for _, m := range matches {
			names = append(names, fmt.Sprintf("%s (%s)", m.name, m.id))
		}
		return nil, fmt.Errorf("tên bot %q khớp nhiều bot (%s); hãy truyền chính xác bot_id", botTarget, strings.Join(names, ", "))
	}
	foundID, foundName := matches[0].id, matches[0].name
	// Never kick self (fail closed if @me check errors)
	meRaw, err := d.doAPI(ctx, http.MethodGet, "/users/@me", nil)
	if err != nil {
		return nil, fmt.Errorf("không thể xác minh bot ID bản thân trước khi xóa: %w", err)
	}
	var me struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(meRaw, &me); err != nil || me.ID == "" {
		return nil, errors.New("không đọc được bot ID bản thân; hủy thao tác để tránh tự kick")
	}
	if me.ID == foundID {
		return nil, errors.New("không thể tự xóa chính FXZ harness khỏi server")
	}
	if _, err := d.doAPI(ctx, http.MethodDelete, fmt.Sprintf("/guilds/%s/members/%s", d.guildID, foundID), nil); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "removed_bot_id": foundID, "removed_bot_name": foundName}, nil
}

func loadProtectedChannels() (map[string]string, error) {
	policyPath := strings.TrimSpace(os.Getenv("FXZ_DISCORD_POLICY_FILE"))
	if policyPath == "" {
		policyPath = "/opt/harness-agent/config/discord-policy.json"
	}
	raw, err := os.ReadFile(policyPath)
	if err != nil {
		return nil, err
	}
	var doc struct {
		ProtectedChannels map[string]string `json:"protected_channels"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return doc.ProtectedChannels, nil
}

func (d *DiscordAdminClient) ManageChannel(ctx context.Context, action, name, kind, parentID, channelID, topic, pin string) (map[string]any, error) {
	action = strings.ToLower(strings.TrimSpace(action))
	switch action {
	case "list":
		raw, err := d.doAPI(ctx, http.MethodGet, fmt.Sprintf("/guilds/%s/channels", d.guildID), nil)
		if err != nil {
			return nil, err
		}
		var chs []map[string]any
		_ = json.Unmarshal(raw, &chs)
		out := make([]map[string]any, 0, len(chs))
		for _, c := range chs {
			out = append(out, map[string]any{
				"id":        c["id"],
				"name":      c["name"],
				"type":      c["type"],
				"parent_id": c["parent_id"],
			})
		}
		return map[string]any{"count": len(out), "channels": out}, nil

	case "create":
		chType := 0
		switch strings.ToLower(strings.TrimSpace(kind)) {
		case "voice":
			chType = 2
		case "category":
			chType = 4
		}
		payload := map[string]any{
			"name": strings.TrimSpace(name),
			"type": chType,
		}
		if strings.TrimSpace(parentID) != "" {
			payload["parent_id"] = strings.TrimSpace(parentID)
		}
		if strings.TrimSpace(topic) != "" && chType == 0 {
			payload["topic"] = strings.TrimSpace(topic)
		}
		raw, err := d.doAPI(ctx, http.MethodPost, fmt.Sprintf("/guilds/%s/channels", d.guildID), payload)
		if err != nil {
			return nil, err
		}
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return map[string]any{"ok": true, "id": out["id"], "name": out["name"], "type": out["type"]}, nil

	case "rename":
		if strings.TrimSpace(channelID) == "" || strings.TrimSpace(name) == "" {
			return nil, errors.New("channel_id và name là bắt buộc khi đổi tên kênh")
		}
		prot, protErr := loadProtectedChannels()
		if protErr != nil {
			if err := d.ensureSensitivePIN(pin, "discord_rename_channel:"+strings.TrimSpace(channelID)); err != nil {
				return map[string]any{
					"blocked_requires_pin": true,
					"reason":               fmt.Sprintf("không đọc được protected_channels (%v); yêu cầu PIN Root 6 số", protErr),
					"instruction":          "Không thể xác minh danh sách kênh bảo vệ; hãy xác thực PIN Root 6 số trước khi đổi tên kênh.",
				}, nil
			}
		} else if prot != nil {
			if label, isProt := prot[strings.TrimSpace(channelID)]; isProt {
				if err := d.ensureSensitivePIN(pin, "discord_rename_protected_channel:"+label); err != nil {
					return map[string]any{
						"blocked_requires_pin": true,
						"reason":               err.Error(),
						"instruction":          fmt.Sprintf("Đổi tên kênh cốt lõi %s bắt buộc xác thực mã PIN Root 6 số.", label),
					}, nil
				}
			}
		}
		payload := map[string]any{"name": strings.TrimSpace(name)}
		if strings.TrimSpace(topic) != "" {
			payload["topic"] = strings.TrimSpace(topic)
		}
		raw, err := d.doAPI(ctx, http.MethodPatch, "/channels/"+url.PathEscape(strings.TrimSpace(channelID)), payload)
		if err != nil {
			return nil, err
		}
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return map[string]any{"ok": true, "id": out["id"], "name": out["name"]}, nil

	case "delete":
		if strings.TrimSpace(channelID) == "" {
			return nil, errors.New("channel_id là bắt buộc khi xóa kênh")
		}
		prot, protErr := loadProtectedChannels()
		if protErr != nil {
			return nil, fmt.Errorf("không đọc được protected_channels trong discord-policy.json (%w); từ chối xóa kênh để bảo vệ hệ thống", protErr)
		}
		if prot != nil {
			if label, isProt := prot[strings.TrimSpace(channelID)]; isProt {
				return map[string]any{
					"ok":                false,
					"blocked_protected": true,
					"channel_id":        strings.TrimSpace(channelID),
					"reason":            fmt.Sprintf("Kênh %s nằm trong danh sách protected_channels của discord-policy.json; từ chối xóa để bảo vệ hệ thống.", label),
				}, nil
			}
		}
		if err := d.ensureSensitivePIN(pin, "discord_delete_channel"); err != nil {
			return map[string]any{
				"blocked_requires_pin": true,
				"reason":               err.Error(),
				"instruction":          "Xóa kênh Discord bắt buộc xác thực mã PIN Root 6 số (/sec-verify-pin hoặc đọc mã PIN qua giọng nói trong jarvis-voice).",
			}, nil
		}
		raw, err := d.doAPI(ctx, http.MethodDelete, "/channels/"+url.PathEscape(strings.TrimSpace(channelID)), nil)
		if err != nil {
			return nil, err
		}
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return map[string]any{"ok": true, "deleted_channel_id": channelID, "name": out["name"]}, nil

	default:
		return nil, fmt.Errorf("action %q không hợp lệ (chọn: list, create, rename, delete)", action)
	}
}
