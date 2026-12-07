package mcpproto

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func BenchmarkServer_Serve_ToolsCall(b *testing.B) {
	srv := NewServer("bench", "v1", slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv.Register(Tool{
		Name:        "echo_fast",
		Description: "Fast echo",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			return `{"ok":true}`, nil
		},
	})

	reqLine := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo_fast","arguments":{}}}` + "\n"
	var out bytes.Buffer
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out.Reset()
		if err := srv.Serve(context.Background(), strings.NewReader(reqLine), &out); err != nil {
			b.Fatal(err)
		}
	}
}

// TestServe_PipelinedConcurrencyBaseline measures wall-clock time for 5 simulated
// 40ms network tool calls sent back-to-back over one stdio stream.
func TestServe_PipelinedConcurrencyBaseline(t *testing.T) {
	srv := NewServer("bench", "v1", slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv.Register(Tool{
		Name:        "slow_io",
		Description: "Simulated 40ms I/O",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			time.Sleep(40 * time.Millisecond)
			return `{"ok":true}`, nil
		},
	})

	var in strings.Builder
	for i := 1; i <= 5; i++ {
		fmt.Fprintf(&in, `{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"slow_io","arguments":{}}}`+"\n", i)
	}
	var out bytes.Buffer
	start := time.Now()
	if err := srv.Serve(context.Background(), strings.NewReader(in.String()), &out); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	t.Logf("5x 40ms pipelined calls elapsed: %v (responses=%d)", elapsed, strings.Count(out.String(), "\n"))
}
