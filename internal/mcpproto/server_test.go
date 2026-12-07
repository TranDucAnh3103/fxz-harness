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

	byID := make(map[string]string, len(lines))
	for _, line := range lines {
		var env struct {
			ID json.RawMessage `json:"id"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("invalid json response %q: %v", line, err)
		}
		byID[string(env.ID)] = line
	}

	if !strings.Contains(byID["1"], ProtocolVersion) {
		t.Fatalf("expected initialize protocolVersion %s, got %s", ProtocolVersion, byID["1"])
	}
	if !strings.Contains(byID["2"], `"echo"`) {
		t.Fatalf("expected tools/list to contain echo, got %s", byID["2"])
	}
	if !strings.Contains(byID["3"], `"echo:hello"`) || !strings.Contains(byID["3"], `"isError":false`) {
		t.Fatalf("unexpected tools/call success response: %s", byID["3"])
	}
	if !strings.Contains(byID["4"], `"isError":true`) || !strings.Contains(byID["4"], `tool failed cleanly`) {
		t.Fatalf("unexpected tools/call error response: %s", byID["4"])
	}
}

func TestServerReadCacheAndMutationInvalidation(t *testing.T) {
	srv := NewServer("cache-test", "0.1.0", slog.New(slog.NewTextHandler(io.Discard, nil)))
	calls := 0
	srv.Register(Tool{
		Name:        "router_get_quota",
		Description: "Read quota",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			calls++
			return `{"call":` + string(rune('0'+calls)) + `}`, nil
		},
	})
	srv.Register(Tool{
		Name:        "router_manage_connection",
		Description: "Mutate connection",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			return `{"mutated":true}`, nil
		},
	})
	srv.SetReadCacheTTL("router_get_quota", 30_000_000_000) // 30s

	// Run 1: miss -> calls=1. Run 2: hit -> still calls=1.
	for _, id := range []string{"1", "2"} {
		var out bytes.Buffer
		in := `{"jsonrpc":"2.0","id":` + id + `,"method":"tools/call","params":{"name":"router_get_quota","arguments":{}}}` + "\n"
		if err := srv.Serve(context.Background(), strings.NewReader(in), &out); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("expected cache hit (calls=1), got calls=%d", calls)
	}

	// Mutating tool invalidates read cache.
	var mutOut bytes.Buffer
	mutIn := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"router_manage_connection","arguments":{}}}` + "\n"
	if err := srv.Serve(context.Background(), strings.NewReader(mutIn), &mutOut); err != nil {
		t.Fatal(err)
	}

	// Next read must miss and execute handler again -> calls=2.
	var afterOut bytes.Buffer
	afterIn := `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"router_get_quota","arguments":{}}}` + "\n"
	if err := srv.Serve(context.Background(), strings.NewReader(afterIn), &afterOut); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("expected cache invalidation after mutation (calls=2), got calls=%d", calls)
	}
}
