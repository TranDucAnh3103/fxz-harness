package mcpsec

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/mcpproto"
	"github.com/tranducanh3103/harness-agent/internal/pkg/version"
	"github.com/tranducanh3103/harness-agent/internal/store"
	"github.com/tranducanh3103/harness-agent/internal/vault"
)

// RegisterTools registers 11 Zero-Trust security, Gmail OTP, and Discord Admin tools.
func RegisterTools(srv *mcpproto.Server, st *store.Store, v *vault.Vault, logger *slog.Logger) {
	da := NewDiscordAdminClient(v)

	auditSec := func(ctx context.Context, action, detail string) {
		if st == nil {
			return
		}
		_, _ = st.AddDailyObservation(ctx, time.Now().Format("2006-01-02"), "security", fmt.Sprintf("[%s] %s", action, detail))
	}

	srv.Register(mcpproto.Tool{
		Name:        "sec_status",
		Description: "Check Zero-Trust status: Root PIN set, 5m window, Gmail OTP link, AES-256-GCM IPC.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Handler: func(_ context.Context, _ json.RawMessage) (string, error) {
			if v == nil {
				return "", fmt.Errorf("vault chưa khởi tạo")
			}
			sum, err := v.SecuritySummary()
			if err != nil {
				return "", err
			}
			return marshalJSON(sum)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "sec_verify_root_pin",
		Description: "Verify 6-digit NodePilot Root PIN (supports spoken Vietnamese digits) for 5m sensitive access. NEVER repeat PIN in chat/TTS.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"pin"},
			"properties": map[string]any{
				"pin":     map[string]any{"type": "string", "description": "6-digit/spoken PIN"},
				"purpose": map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				PIN     string `json:"pin"`
				Purpose string `json:"purpose"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", err
			}
			if v == nil {
				return "", fmt.Errorf("vault chưa khởi tạo")
			}
			exp, err := v.VerifyFreshSensitivePIN("owner", in.PIN, in.Purpose)
			if err != nil {
				auditSec(ctx, "pin_verify_failed", in.Purpose)
				return "", err
			}
			auditSec(ctx, "pin_verify_ok", in.Purpose)
			return marshalJSON(map[string]any{
				"ok":         true,
				"expires_at": exp.Local().Format("15:04:05 ICT"),
				"message":    "Đã xác thực mã PIN Root thành công (cửa sổ thao tác nhạy cảm mở trong 5 phút).",
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "sec_lock_sensitive",
		Description: "Revoke active 5m sensitive PIN window.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
			if v == nil {
				return "", fmt.Errorf("vault chưa khởi tạo")
			}
			if err := v.RevokeSensitiveApprovals(); err != nil {
				return "", err
			}
			auditSec(ctx, "sensitive_locked", "manual lock")
			return marshalJSON(map[string]any{"ok": true, "message": "Đã khóa ngay phiên xác thực thao tác nhạy cảm."})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "sec_request_otp",
		Description: "Email 6-digit OTP (5m TTL, HMAC-hashed) to linked Gmail for reset/change PIN or password.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"purpose"},
			"properties": map[string]any{
				"purpose": map[string]any{"type": "string", "enum": []string{"reset_pin", "change_pin", "change_password", "sensitive_action", "restore_backup"}},
				"detail":  map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Purpose string `json:"purpose"`
				Detail  string `json:"detail"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", err
			}
			res, err := SendSecurityOTPEmail(ctx, v, in.Purpose, in.Detail)
			if err != nil {
				return "", err
			}
			auditSec(ctx, "otp_sent", in.Purpose)
			return marshalJSON(res)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "sec_verify_otp",
		Description: "Verify 6-digit Gmail OTP (spoken Vietnamese digits supported).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"otp_code"},
			"properties": map[string]any{
				"otp_code":     map[string]any{"type": "string"},
				"purpose":      map[string]any{"type": "string"},
				"challenge_id": map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				OTPCode     string `json:"otp_code"`
				Purpose     string `json:"purpose"`
				ChallengeID string `json:"challenge_id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", err
			}
			if v == nil {
				return "", fmt.Errorf("vault chưa khởi tạo")
			}
			ch, err := v.VerifyOTPChallenge(in.ChallengeID, in.Purpose, in.OTPCode)
			if err != nil {
				auditSec(ctx, "otp_verify_failed", in.Purpose)
				return "", err
			}
			auditSec(ctx, "otp_verify_ok", ch.Purpose)
			return marshalJSON(map[string]any{
				"ok":           true,
				"challenge_id": ch.ID,
				"purpose":      ch.Purpose,
				"message":      "Xác thực OTP Gmail thành công.",
			})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "sec_reset_pin_with_otp",
		Description: "Reset forgotten 6-digit NodePilot Root PIN using Gmail OTP.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"otp_code", "new_pin"},
			"properties": map[string]any{
				"otp_code": map[string]any{"type": "string"},
				"new_pin":  map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				OTPCode string `json:"otp_code"`
				NewPIN  string `json:"new_pin"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", err
			}
			if v == nil {
				return "", fmt.Errorf("vault chưa khởi tạo")
			}
			if err := v.ResetRootPINWithOTP(in.OTPCode, in.NewPIN); err != nil {
				auditSec(ctx, "pin_reset_failed", err.Error())
				return "", err
			}
			auditSec(ctx, "pin_reset_ok", "NodePilot Root PIN reset via Gmail OTP")
			return marshalJSON(map[string]any{"ok": true, "message": "Đã khôi phục và đặt mã PIN Root 6 số mới thành công qua Gmail OTP."})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "sec_change_pin_with_otp",
		Description: "Change 6-digit NodePilot Root PIN with old PIN + Gmail OTP (2FA).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"old_pin", "new_pin", "otp_code"},
			"properties": map[string]any{
				"old_pin":  map[string]any{"type": "string"},
				"new_pin":  map[string]any{"type": "string"},
				"otp_code": map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				OldPIN  string `json:"old_pin"`
				NewPIN  string `json:"new_pin"`
				OTPCode string `json:"otp_code"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", err
			}
			if v == nil {
				return "", fmt.Errorf("vault chưa khởi tạo")
			}
			if err := v.ChangeRootPINWithOTP(in.OldPIN, in.NewPIN, in.OTPCode); err != nil {
				auditSec(ctx, "pin_change_failed", err.Error())
				return "", err
			}
			auditSec(ctx, "pin_change_ok", "NodePilot Root PIN changed with 2FA OTP")
			return marshalJSON(map[string]any{"ok": true, "message": "Đã đổi mã PIN Root 6 số thành công với xác thực 2 lớp Gmail OTP."})
		},
	})

	// --- Discord Server Admin Tools (4 tools) ---
	srv.Register(mcpproto.Tool{
		Name:        "discord_list_bots",
		Description: "List bots in Discord server.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
			bots, err := da.ListBots(ctx)
			if err != nil {
				return "", err
			}
			return marshalJSON(map[string]any{"count": len(bots), "bots": bots})
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "discord_invite_bot",
		Description: "Generate 1-click Discord OAuth2 invite URL for music/utility bot or custom client_id.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"bot_name":  map[string]any{"type": "string", "description": "music|Jockie Music|FredBoat|Chip|Lofi Radio|Carl-bot|MEE6"},
				"client_id": map[string]any{"type": "string"},
			},
		},
		Handler: func(_ context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				BotName  string `json:"bot_name"`
				ClientID string `json:"client_id"`
			}
			_ = json.Unmarshal(raw, &in)
			return marshalJSON(da.InviteBot(in.BotName, in.ClientID))
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "discord_remove_bot",
		Description: "Kick/remove bot from Discord server (requires 6-digit Root PIN).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"bot_target"},
			"properties": map[string]any{
				"bot_target": map[string]any{"type": "string", "description": "Bot ID or username"},
				"pin":        map[string]any{"type": "string", "description": "6-digit Root PIN"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				BotTarget string `json:"bot_target"`
				PIN       string `json:"pin"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", err
			}
			res, err := da.RemoveBot(ctx, in.BotTarget, in.PIN)
			if err != nil {
				return "", err
			}
			auditSec(ctx, "discord_remove_bot", in.BotTarget)
			return marshalJSON(res)
		},
	})

	srv.Register(mcpproto.Tool{
		Name:        "discord_manage_channel",
		Description: "List/create/rename/delete Discord channels (delete requires 6-digit Root PIN).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]any{
				"action":     map[string]any{"type": "string", "enum": []string{"list", "create", "rename", "delete"}},
				"name":       map[string]any{"type": "string"},
				"kind":       map[string]any{"type": "string", "enum": []string{"text", "voice", "category"}},
				"parent_id":  map[string]any{"type": "string"},
				"channel_id": map[string]any{"type": "string"},
				"topic":      map[string]any{"type": "string"},
				"pin":        map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct {
				Action    string `json:"action"`
				Name      string `json:"name"`
				Kind      string `json:"kind"`
				ParentID  string `json:"parent_id"`
				ChannelID string `json:"channel_id"`
				Topic     string `json:"topic"`
				PIN       string `json:"pin"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return "", err
			}
			res, err := da.ManageChannel(ctx, in.Action, in.Name, in.Kind, in.ParentID, in.ChannelID, in.Topic, in.PIN)
			if err != nil {
				return "", err
			}
			if in.Action != "list" {
				auditSec(ctx, "discord_channel_"+in.Action, in.Name+" "+in.ChannelID)
			}
			return marshalJSON(res)
		},
	})

	_ = logger
}

// NewServer constructs the configured mcp-security stdio server.
func NewServer(st *store.Store, v *vault.Vault, logger *slog.Logger) *mcpproto.Server {
	srv := mcpproto.NewServer("mcp-security", version.Version, logger)
	RegisterTools(srv, st, v, logger)
	return srv
}

func marshalJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("marshal security output: %w", err)
	}
	return string(b), nil
}
