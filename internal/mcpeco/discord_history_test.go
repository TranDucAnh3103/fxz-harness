package mcpeco

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tranducanh3103/harness-agent/internal/mcpproto"
)

func callMCPJSONRPC(t *testing.T, srv *mcpproto.Server, tool string, args any) string {
	t.Helper()
	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      tool,
			"arguments": args,
		},
	}
	b, _ := json.Marshal(req)
	var out bytes.Buffer
	if err := srv.Serve(context.Background(), bytes.NewReader(append(b, '\n')), &out); err != nil {
		t.Fatalf("srv.Serve(%s): %v", tool, err)
	}
	return out.String()
}

func TestDiscordHistoryToolsListAndGet(t *testing.T) {
	mockDiscord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bot test-tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/channels/1586987003516420169/messages":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id":         "123456789012345678",
					"channel_id": "1586987003516420169",
					"timestamp":  "2026-12-28T07:00:00Z",
					"content":    "lưu vào kho",
					"author":     map[string]any{"id": "1", "username": "stephen"},
					"attachments": []map[string]any{
						{"id": "999", "filename": "hop-dong.pdf", "size": 4096, "content_type": "application/pdf", "url": "https://cdn.example/hop-dong.pdf"},
					},
				},
			})
		case "/channels/1586987003516420169/messages/123456789012345678":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":         "123456789012345678",
				"channel_id": "1586987003516420169",
				"timestamp":  "2026-12-28T07:00:00Z",
				"content":    "lưu vào kho",
				"author":     map[string]any{"id": "1", "username": "stephen"},
				"attachments": []map[string]any{
					{"id": "999", "filename": "hop-dong.pdf", "size": 4096, "content_type": "application/pdf", "url": "https://cdn.example/hop-dong.pdf"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockDiscord.Close()

	t.Setenv("DISCORD_API_BASE", mockDiscord.URL)
	t.Setenv("DISCORD_BOT_TOKEN", "test-tok")
	t.Setenv("DISCORD_CLOUDREVE_CHANNEL_ID", "1586987003516420169")

	srv := mcpproto.NewServer("test", "0.1", nil)
	registerDiscordHistoryTools(srv, NewCloudreveClient(nil))

	resList := callMCPJSONRPC(t, srv, "discord_list_messages", map[string]any{"channel_id": "1586987003516420169", "limit": 5})
	if !strings.Contains(resList, "hop-dong.pdf") || !strings.Contains(resList, "123456789012345678") {
		t.Fatalf("unexpected list output: %s", resList)
	}

	resGet := callMCPJSONRPC(t, srv, "discord_get_message", map[string]any{"channel_id": "1586987003516420169", "message_id": "123456789012345678"})
	if !strings.Contains(resGet, "application/pdf") {
		t.Fatalf("unexpected get output: %s", resGet)
	}
}
