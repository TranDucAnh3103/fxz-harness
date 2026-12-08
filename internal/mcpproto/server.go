package mcpproto

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	// ProtocolVersion is the MCP JSON-RPC protocol revision implemented by the stdio servers.
	ProtocolVersion = "2024-11-05"
	maxScannerBytes = 2 << 20 // 2 MiB max single JSON-RPC line

	defaultMaxWorkers    = 8
	defaultCacheMaxItems = 64
	defaultCacheMaxBytes = 32 * 1024
)

// ToolHandler executes a registered MCP tool call and returns plain/JSON text or an error.
type ToolHandler func(ctx context.Context, args json.RawMessage) (string, error)

// Tool defines an MCP tool exposed via tools/list and invoked via tools/call.
type Tool struct {
	Name        string
	Description string
	InputSchema map[string]any
	Handler     ToolHandler
}

type readCacheEntry struct {
	output    string
	expiresAt time.Time
}

// Server serves MCP tools over JSON-RPC 2.0 stdio transport.
// os.Stdout is reserved strictly for NDJSON responses; logs always go to os.Stderr.
type Server struct {
	name       string
	version    string
	logger     *slog.Logger
	tools      map[string]Tool
	order      []string
	maxWorkers int
	writeMu    sync.Mutex

	cacheMu  sync.RWMutex
	cacheTTL map[string]time.Duration
	cache    map[string]readCacheEntry
}

// NewServer creates a new stdio MCP server instance.
func NewServer(name, version string, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(os.Stderr, nil))
	}
	return &Server{
		name:       name,
		version:    version,
		logger:     logger,
		tools:      make(map[string]Tool),
		maxWorkers: defaultMaxWorkers,
		cacheTTL:   make(map[string]time.Duration),
		cache:      make(map[string]readCacheEntry),
	}
}

// SetMaxWorkers configures the bounded concurrency limit for concurrent tools/call execution.
func (s *Server) SetMaxWorkers(n int) {
	if n > 0 {
		s.maxWorkers = n
	}
}

// SetReadCacheTTL enables bounded short-TTL in-memory caching for a safe read-only tool.
func (s *Server) SetReadCacheTTL(toolName string, ttl time.Duration) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if ttl <= 0 {
		delete(s.cacheTTL, toolName)
		return
	}
	s.cacheTTL[toolName] = ttl
}

// InvalidateCache clears all cached read-only tool outputs (called after any non-cached mutating tool succeeds).
func (s *Server) InvalidateCache() {
	s.cacheMu.Lock()
	clear(s.cache)
	s.cacheMu.Unlock()
}

// Register adds a tool to the MCP server.
func (s *Server) Register(tool Tool) {
	if _, exists := s.tools[tool.Name]; !exists {
		s.order = append(s.order, tool.Name)
	}
	s.tools[tool.Name] = tool
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// ServeStdio blocks reading NDJSON requests from os.Stdin and writing responses to os.Stdout.
func (s *Server) ServeStdio(ctx context.Context) error {
	return s.Serve(ctx, os.Stdin, os.Stdout)
}

// Serve reads NDJSON requests from r and writes JSON-RPC 2.0 responses to w.
// tools/call requests are dispatched concurrently up to s.maxWorkers so slow
// upstream calls never head-of-line block fast tools on the same stdio server.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), maxScannerBytes)

	workers := s.maxWorkers
	if workers <= 0 {
		workers = defaultMaxWorkers
	}
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	var writeErrMu sync.Mutex
	var firstWriteErr error

	recordWriteErr := func(err error) {
		if err == nil {
			return
		}
		writeErrMu.Lock()
		if firstWriteErr == nil {
			firstWriteErr = err
		}
		writeErrMu.Unlock()
	}

	getWriteErr := func() error {
		writeErrMu.Lock()
		defer writeErrMu.Unlock()
		return firstWriteErr
	}

	for scanner.Scan() {
		if ctx.Err() != nil {
			wg.Wait()
			return ctx.Err()
		}
		if wErr := getWriteErr(); wErr != nil {
			wg.Wait()
			return fmt.Errorf("write mcp response: %w", wErr)
		}

		// Copy scanner bytes because the backing slice is overwritten on next Scan().
		rawLine := scanner.Bytes()
		if len(rawLine) == 0 {
			continue
		}
		line := make([]byte, len(rawLine))
		copy(line, rawLine)

		var req rpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			s.logger.Warn("invalid json-rpc request", "error", err)
			if wErr := s.writeResponse(w, rpcResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &rpcError{Code: -32700, Message: "parse error"},
			}); wErr != nil {
				wg.Wait()
				return wErr
			}
			continue
		}

		// JSON-RPC notifications do not have an id and must not receive a response.
		if len(req.ID) == 0 || string(req.ID) == "null" {
			s.handleNotification(req.Method)
			continue
		}

		// Control-plane RPCs (initialize, ping, tools/list) are non-blocking and run inline.
		if req.Method != "tools/call" {
			resp := s.handleRequest(ctx, req)
			if err := s.writeResponse(w, resp); err != nil {
				wg.Wait()
				return fmt.Errorf("write mcp response: %w", err)
			}
			continue
		}

		// Dispatch tools/call concurrently up to bounded worker limit.
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return ctx.Err()
		}
		wg.Add(1)
		go func(r rpcRequest) {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() {
				if rec := recover(); rec != nil {
					s.logger.Error("panic in mcp tool worker", "method", r.Method, "panic", rec)
					_ = s.writeResponse(w, rpcResponse{
						JSONRPC: "2.0",
						ID:      r.ID,
						Error:   &rpcError{Code: -32603, Message: fmt.Sprintf("internal tool panic: %v", rec)},
					})
				}
			}()
			resp := s.handleToolCall(ctx, r)
			if err := s.writeResponse(w, resp); err != nil {
				recordWriteErr(err)
			}
		}(req)
	}

	wg.Wait()

	if wErr := getWriteErr(); wErr != nil {
		return fmt.Errorf("write mcp response: %w", wErr)
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("read mcp stdin: %w", err)
	}
	return nil
}

func (s *Server) handleNotification(method string) {
	s.logger.Debug("received notification", "method", method)
}

func (s *Server) handleRequest(ctx context.Context, req rpcRequest) rpcResponse {
	switch req.Method {
	case "initialize":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": ProtocolVersion,
				"capabilities": map[string]any{
					"tools": map[string]any{"listChanged": false},
				},
				"serverInfo": map[string]any{
					"name":    s.name,
					"version": s.version,
				},
			},
		}
	case "ping":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "tools/list":
		defs := make([]map[string]any, 0, len(s.order))
		for _, name := range s.order {
			t := s.tools[name]
			schema := make(map[string]any, len(t.InputSchema)+1)
			for k, v := range t.InputSchema {
				schema[k] = v
			}
			// Allow benign extra properties (e.g. LLM-injected "reason") unless explicitly locked down.
			if _, hasAP := schema["additionalProperties"]; !hasAP {
				schema["additionalProperties"] = true
			}
			defs = append(defs, map[string]any{
				"name":        t.Name,
				"description": t.Description,
				"inputSchema": schema,
			})
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": defs},
		}
	case "tools/call":
		return s.handleToolCall(ctx, req)
	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func (s *Server) handleToolCall(ctx context.Context, req rpcRequest) rpcResponse {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32602, Message: "invalid params"},
		}
	}

	tool, ok := s.tools[params.Name]
	if !ok {
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32602, Message: "unknown tool: " + params.Name},
		}
	}

	cacheTTL, cacheKey := s.cacheLookupKey(params.Name, params.Arguments)
	if cacheTTL > 0 {
		if cached, hit := s.cacheGet(cacheKey); hit {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: map[string]any{
					"isError": false,
					"content": []map[string]any{
						{"type": "text", "text": cached},
					},
				},
			}
		}
	}

	output, err := tool.Handler(ctx, params.Arguments)
	if err != nil {
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"isError": true,
				"content": []map[string]any{
					{"type": "text", "text": err.Error()},
				},
			},
		}
	}

	if cacheTTL > 0 {
		s.cachePut(cacheKey, output, cacheTTL)
	} else if isLikelyMutatingToolName(params.Name) {
		s.InvalidateCache()
	}

	return rpcResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result: map[string]any{
			"isError": false,
			"content": []map[string]any{
				{"type": "text", "text": output},
			},
		},
	}
}

func (s *Server) cacheLookupKey(name string, args json.RawMessage) (time.Duration, string) {
	s.cacheMu.RLock()
	ttl := s.cacheTTL[name]
	s.cacheMu.RUnlock()
	if ttl <= 0 {
		return 0, ""
	}
	normArgs := strings.TrimSpace(string(args))
	if normArgs == "" || normArgs == "null" {
		normArgs = "{}"
	}
	return ttl, name + "\x00" + normArgs
}

func (s *Server) cacheGet(key string) (string, bool) {
	now := time.Now()
	s.cacheMu.RLock()
	entry, ok := s.cache[key]
	s.cacheMu.RUnlock()
	if !ok || now.After(entry.expiresAt) {
		return "", false
	}
	return entry.output, true
}

func (s *Server) cachePut(key, output string, ttl time.Duration) {
	if len(output) > defaultCacheMaxBytes {
		return
	}
	now := time.Now()
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if len(s.cache) >= defaultCacheMaxItems {
		for k, v := range s.cache {
			if now.After(v.expiresAt) {
				delete(s.cache, k)
			}
		}
		if len(s.cache) >= defaultCacheMaxItems {
			// Evict oldest expiring entry to keep RAM strictly bounded.
			var oldestKey string
			var oldestExp time.Time
			for k, v := range s.cache {
				if oldestKey == "" || v.expiresAt.Before(oldestExp) {
					oldestKey = k
					oldestExp = v.expiresAt
				}
			}
			if oldestKey != "" {
				delete(s.cache, oldestKey)
			}
		}
	}
	s.cache[key] = readCacheEntry{
		output:    output,
		expiresAt: now.Add(ttl),
	}
}

func isLikelyMutatingToolName(name string) bool {
	lower := strings.ToLower(name)
	for _, kw := range []string{
		"control", "manage", "exec", "write", "create", "delete", "remove",
		"update", "set_", "import", "sync", "oauth", "send", "reset", "change",
		"watch", "unwatch", "save", "learn", "log_", "forget", "reclassify",
		"verify", "lock", "request", "archive", "move", "pin", "restore",
		"rename", "ban", "unban", "refund", "confirm", "cancel", "broadcast", "clear", "bulk",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func (s *Server) writeResponse(w io.Writer, resp rpcResponse) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	data, err := json.Marshal(resp)
	if err != nil {
		return fmt.Errorf("marshal response: %w", err)
	}
	data = append(data, '\n')
	_, err = w.Write(data)
	return err
}
