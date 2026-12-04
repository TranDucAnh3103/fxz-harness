package mcpproto

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
)

func TestServerStdioLifecycle(t *testing.T) {
	srv := NewServer("test-mcp", "0.1.0", slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv.Register(Tool{
		Name:        "echo",
		Description: "Echo input message",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"msg": map[string]any{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var in struct {
				Msg string `json:"msg"`
			}
			if err := json.Unmarshal(args, &in); err != nil {
				return "", err
			}
			if in.Msg == "fail" {
				return "", errors.New("tool failed cleanly")
			}
			return "echo:" + in.Msg, nil
		},
	})

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"msg":"hello"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"echo","arguments":{"msg":"fail"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := srv.Serve(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatalf("Serve failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 responses (notification skipped), got %d:\n%s", len(lines), out.String())
	}

	if !strings.Contains(lines[0], ProtocolVersion) {
		t.Fatalf("expected initialize protocolVersion %s, got %s", ProtocolVersion, lines[0])
	}
	if !strings.Contains(lines[1], `"echo"`) {
		t.Fatalf("expected tools/list to contain echo, got %s", lines[1])
	}
	if !strings.Contains(lines[2], `"echo:hello"`) || !strings.Contains(lines[2], `"isError":false`) {
		t.Fatalf("unexpected tools/call success response: %s", lines[2])
	}
	if !strings.Contains(lines[3], `"isError":true`) || !strings.Contains(lines[3], `tool failed cleanly`) {
		t.Fatalf("unexpected tools/call error response: %s", lines[3])
	}
}
