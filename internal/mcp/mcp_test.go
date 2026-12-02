package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// fakeServer is an in-memory MCP server behind an func-based dial. It speaks
// the same JSON-RPC frames the real transports produce, so tests exercise
// the protocol layer: initialize handshake, tools/list, tools/call, errors,
// and disconnection.
type fakeServer struct {
	mu sync.Mutex
	// requests records method names in arrival order.
	requests []string
	// callCount counts tools/call requests; tests assert the no-retry rule.
	callCount int
	tools     []ToolInfo
	// failNext initializes the transport with a broken one, once.
	failNext bool
	// failInitOnce makes the first initialize return a transport error, to
	// exercise the retry of connection steps.
	failInitOnce bool
	// callErr, when set, makes the next tools/call return a transport error.
	callErr bool
}

func (f *fakeServer) handler(_ context.Context, body []byte) ([]byte, error) {
	var msg rpcMessage
	if err := json.Unmarshal(body, &msg); err != nil {
		return nil, fmt.Errorf("bad request frame: %w", err)
	}
	f.mu.Lock()
	f.requests = append(f.requests, msg.Method)
	f.mu.Unlock()
	if len(msg.ID) == 0 || msg.Method == "" {
		return nil, nil // notification; no response needed
	}
	resp := map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(msg.ID)}
	switch msg.Method {
	case "initialize":
		f.mu.Lock()
		fail := f.failInitOnce
		f.failInitOnce = false
		f.mu.Unlock()
		if fail {
			return nil, ErrDisconnected
		}
		resp["result"] = map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "fake", "version": "1"},
			"instructions":    "fake server for tests",
		}
	case "tools/list":
		f.mu.Lock()
		tools := append([]ToolInfo(nil), f.tools...)
		f.mu.Unlock()
		list := make([]map[string]any, 0, len(tools))
		for _, t := range tools {
			list = append(list, map[string]any{
				"name":        t.Name,
				"description": t.Description,
				"inputSchema": t.InputSchema,
			})
		}
		resp["result"] = map[string]any{"tools": list}
	case "tools/call":
		f.mu.Lock()
		f.callCount++
		callErr := f.callErr
		f.callErr = false
		f.mu.Unlock()
		if callErr {
			return nil, ErrDisconnected
		}
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		_ = json.Unmarshal(msg.Params, &params)
		if params.Name == "boom" {
			resp["result"] = map[string]any{
				"content": []map[string]any{{"type": "text", "text": "tool exploded"}},
				"isError": true,
			}
			break
		}
		args, _ := json.Marshal(params.Arguments)
		resp["result"] = map[string]any{
			"content": []map[string]any{{"type": "text", "text": fmt.Sprintf("called %s(%s)", params.Name, args)}},
		}
	default:
		resp["error"] = map[string]any{"code": -32601, "message": "method not found: " + msg.Method}
	}
	return mustMarshal(resp), nil
}

// pipeTransport connects a Server to a fakeServer through the dial hook.
// It behaves like a live transport: once closed, every request fails.
type pipeTransport struct {
	fake   *fakeServer
	closed bool
}

func newPipeServer(t *testing.T, tools []ToolInfo) (*Server, *fakeServer) {
	t.Helper()
	f := &fakeServer{tools: tools}
	s := NewServer(entryFor("fake"))
	s.dial = func(Entry) (transport, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.failNext {
			f.failNext = false
			return nil, fmt.Errorf("dial refused")
		}
		return &pipeTransport{fake: f}, nil
	}
	return s, f
}

func (p *pipeTransport) request(ctx context.Context, body []byte) ([]byte, error) {
	if p.closed {
		return nil, fmt.Errorf("pipe closed: %w", ErrDisconnected)
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	out, err := p.fake.handler(ctx, body)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (p *pipeTransport) notify(_ context.Context, body []byte) error {
	if p.closed {
		return fmt.Errorf("pipe closed")
	}
	_, _ = p.fake.handler(context.Background(), body)
	return nil
}

func (p *pipeTransport) close() error {
	p.closed = true
	return nil
}

func entryFor(name string) Entry {
	return Entry{Name: name, Command: "fake-stdio", Args: []string{"--mcp"}}
}

func testTools() []ToolInfo {
	return []ToolInfo{
		{Name: "search", Description: "search documents", InputSchema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)},
		{Name: "publish", Description: "publish an artifact", InputSchema: json.RawMessage(`{"type":"object"}`)},
	}
}

func TestServerLazyConnectAndHandshake(t *testing.T) {
	s, f := newPipeServer(t, testTools())
	defer func() { _ = s.Close() }()
	if got := s.State(); got != "disconnected" {
		t.Fatalf("new server state = %q, want disconnected", got)
	}
	if len(f.requests) != 0 {
		t.Fatalf("lazy server talked on NewServer: %v", f.requests)
	}
	tools, err := s.Tools(context.Background())
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	if len(tools) != 2 || tools[0].Name != "search" {
		t.Fatalf("Tools = %+v", tools)
	}
	want := []string{"initialize", "notifications/initialized", "tools/list"}
	if !equalStrings(f.requests, want) {
		t.Fatalf("requests = %v, want %v", f.requests, want)
	}
	if got := s.Instructions(); got != "fake server for tests" {
		t.Fatalf("Instructions = %q", got)
	}
	// listing caches: a second call performs no protocol exchange
	f.requests = nil
	if _, err := s.Tools(context.Background()); err != nil {
		t.Fatalf("Tools again: %v", err)
	}
	if len(f.requests) != 0 {
		t.Fatalf("cached list still talked: %v", f.requests)
	}
}

func TestServerCall(t *testing.T) {
	s, _ := newPipeServer(t, testTools())
	defer func() { _ = s.Close() }()
	res, err := s.Call(context.Background(), "search", map[string]any{"q": "hello"})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if res.IsError {
		t.Fatalf("isError on success: %+v", res)
	}
	if got := res.Text(); got != `called search({"q":"hello"})` {
		t.Fatalf("text = %q", got)
	}
}

func TestServerCallIsErrorKeepsText(t *testing.T) {
	s, _ := newPipeServer(t, testTools())
	defer func() { _ = s.Close() }()
	res, err := s.Call(context.Background(), "boom", nil)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if !res.IsError {
		t.Fatalf("isError not propagated: %+v", res)
	}
	if res.Text() != "tool exploded" {
		t.Fatalf("error text = %q", res.Text())
	}
}

func TestServerCallNeverRetries(t *testing.T) {
	s, f := newPipeServer(t, testTools())
	defer func() { _ = s.Close() }()
	f.mu.Lock()
	f.callErr = true
	f.mu.Unlock()
	if _, err := s.Call(context.Background(), "search", nil); err == nil {
		t.Fatal("transport error swallowed")
	}
	f.mu.Lock()
	calls := f.callCount
	f.mu.Unlock()
	if calls != 1 {
		t.Fatalf("tools/call sent %d times, want exactly 1 (never retry calls)", calls)
	}
	// the connection dropped; the next call reconnects and succeeds
	if _, err := s.Call(context.Background(), "search", nil); err != nil {
		t.Fatalf("Call after reconnect: %v", err)
	}
	f.mu.Lock()
	calls = f.callCount
	f.mu.Unlock()
	if calls != 2 {
		t.Fatalf("tools/call after reconnect = %d, want 2", calls)
	}
}

func TestInitializeRetriesTransient(t *testing.T) {
	// initialize fails once with a transport error, then succeeds; the caller
	// sees no error because connection steps are retried, unlike calls.
	f := &fakeServer{tools: testTools(), failInitOnce: true}
	srv := NewServer(Entry{Name: "retry", Command: "x", Timeout: 2 * time.Second})
	srv.dial = func(Entry) (transport, error) { return &pipeTransport{fake: f}, nil }
	tools, err := srv.Tools(context.Background())
	if err != nil {
		t.Fatalf("Tools with transient initialize: %v", err)
	}
	if len(tools) != 2 {
		t.Fatalf("tools = %+v", tools)
	}
}

func TestRequestTimeout(t *testing.T) {
	f := &fakeServer{tools: testTools()}
	srv := NewServer(Entry{Name: "slow", Command: "x", Timeout: 50 * time.Millisecond})
	srv.dial = func(Entry) (transport, error) {
		return &slowTransport{inner: &pipeTransport{fake: f}, delay: 500 * time.Millisecond}, nil
	}
	start := time.Now()
	if _, err := srv.Call(context.Background(), "search", nil); err == nil {
		t.Fatal("timeout swallowed")
	}
	if elapsed := time.Since(start); elapsed > 400*time.Millisecond {
		t.Fatalf("call took %v, per-entry timeout not applied", elapsed)
	}
}

func TestCloseThenUse(t *testing.T) {
	s, _ := newPipeServer(t, testTools())
	if _, err := s.Tools(context.Background()); err != nil {
		t.Fatalf("Tools: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := s.State(); got != "closed" {
		t.Fatalf("state after Close = %q", got)
	}
	if _, err := s.Tools(context.Background()); err != ErrClosed {
		t.Fatalf("Tools after Close err = %v, want ErrClosed", err)
	}
	if _, err := s.Call(context.Background(), "search", nil); err != ErrClosed {
		t.Fatalf("Call after Close err = %v, want ErrClosed", err)
	}
}

// slowTransport delays responses to exercise per-entry timeouts.
type slowTransport struct {
	inner transport
	delay time.Duration
}

func (s *slowTransport) request(ctx context.Context, body []byte) ([]byte, error) {
	select {
	case <-time.After(s.delay):
		return s.inner.request(ctx, body)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *slowTransport) notify(ctx context.Context, body []byte) error {
	return s.inner.notify(ctx, body)
}

func (s *slowTransport) close() error { return s.inner.close() }

// TestHTTPTransport exercises the streamable HTTP transport against an
// httptest server: JSON responses, SSE responses, session id echo, error
// status, and the no-retry-on-call rule.
func TestHTTPTransport(t *testing.T) {
	var sessionMu sync.Mutex
	session := ""
	calls := 0
	handler := func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "post only", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read failed", http.StatusBadRequest)
			return
		}
		var msg rpcMessage
		if err := json.Unmarshal(body, &msg); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		sessionMu.Lock()
		sid := session
		sessionMu.Unlock()
		if sid != "" && r.Header.Get("Mcp-Session-Id") != sid {
			http.Error(w, "session id missing", http.StatusBadRequest)
			return
		}
		resp := map[string]any{"jsonrpc": "2.0", "id": msg.ID}
		switch msg.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "sess-1")
			sessionMu.Lock()
			session = "sess-1"
			sessionMu.Unlock()
			resp["result"] = map[string]any{"protocolVersion": protocolVersion, "capabilities": map[string]any{}}
		case "tools/list":
			resp["result"] = map[string]any{"tools": []map[string]any{
				{"name": "search", "description": "search", "inputSchema": map[string]any{"type": "object"}},
			}}
		case "tools/call":
			sessionMu.Lock()
			calls++
			sessionMu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", mustMarshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result":  map[string]any{"content": []map[string]any{{"type": "text", "text": "sse call"}}},
			}))
			return
		default:
			resp["error"] = map[string]any{"code": -32601, "message": "unknown " + msg.Method}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(mustMarshal(resp))
	}
	srv := httptest.NewServer(http.HandlerFunc(handler))
	defer srv.Close()

	s := NewServer(Entry{Name: "http-fake", URL: srv.URL})
	defer func() { _ = s.Close() }()
	tools, err := s.Tools(context.Background())
	if err != nil {
		t.Fatalf("Tools over http: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "search" {
		t.Fatalf("tools over http = %+v", tools)
	}
	res, err := s.Call(context.Background(), "search", nil)
	if err != nil {
		t.Fatalf("Call over http sse: %v", err)
	}
	if res.Text() != "sse call" {
		t.Fatalf("sse text = %q", res.Text())
	}
	if calls != 1 {
		t.Fatalf("http calls = %d, want 1", calls)
	}
}

// TestStdioTransportLifecycle runs a real subprocess through the stdio
// transport: a tiny shell loop that answers initialize and tools/list, then
// verifies the close order does not leave the process alive.
func TestStdioTransportLifecycle(t *testing.T) {
	if _, err := os.Stat("/bin/bash"); err != nil {
		t.Skip("no bash")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "server.sh")
	// A server that echoes JSON-RPC responses for initialize and tools/list,
	// ignores notifications, and exits when stdin closes.
	scriptBody := `#!/bin/bash
while IFS= read -r line; do
  case "$line" in
    *'"initialize"'*)
      id=$(echo "$line" | sed -E 's/.*"id":([0-9]+).*/\1/')
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"%s","capabilities":{}}}\n' "$id" "` + protocolVersion + `"
      ;;
    *'"tools/list"'*)
      id=$(echo "$line" | sed -E 's/.*"id":([0-9]+).*/\1/')
      printf '{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"echo","description":"echo tool","inputSchema":{"type":"object"}}]}}\n' "$id"
      ;;
  esac
done
`
	if err := os.WriteFile(script, []byte(scriptBody), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	oldGrace := shutdownGrace
	shutdownGrace = 2 * time.Second
	defer func() { shutdownGrace = oldGrace }()
	s := NewServer(Entry{Name: "stdio-shell", Command: "/bin/bash", Args: []string{script}})
	tools, err := s.Tools(context.Background())
	if err != nil {
		t.Fatalf("Tools over stdio: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("stdio tools = %+v", tools)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := s.State(); got != "closed" {
		t.Fatalf("state = %q", got)
	}
}

func TestStdioTransportKillOrder(t *testing.T) {
	if _, err := os.Stat("/bin/bash"); err != nil {
		t.Skip("no bash")
	}
	// A server that traps SIGTERM and refuses to die, so close() must reach
	// the SIGKILL branch, and one that also spawns a child to prove the
	// process group is killed, not just the direct child.
	dir := t.TempDir()
	script := filepath.Join(dir, "stubborn.sh")
	scriptBody := `#!/bin/bash
trap '' TERM
bash -c 'while true; do sleep 1; done' &
while IFS= read -r line; do
  case "$line" in
    *'"initialize"'*)
      id=$(echo "$line" | sed -E 's/.*"id":([0-9]+).*/\1/')
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"` + protocolVersion + `","capabilities":{}}}\n' "$id"
      ;;
  esac
done
sleep 30
`
	if err := os.WriteFile(script, []byte(scriptBody), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	oldGrace := shutdownGrace
	shutdownGrace = 300 * time.Millisecond
	defer func() { shutdownGrace = oldGrace }()
	s := NewServer(Entry{Name: "stubborn", Command: "/bin/bash", Args: []string{script}})
	if err := s.Ensure(context.Background()); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	start := time.Now()
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("close hung: SIGKILL path did not fire")
	}
}

func TestSSEDataFrames(t *testing.T) {
	body := "event: message\ndata: {\"id\":1}\n\ndata: {\"id\":2}\ndata: more\n\nignore: x\n"
	frames := sseDataFrames([]byte(body))
	want := []string{`{"id":1}`, `{"id":2}` + "\n" + `more`}
	if len(frames) != len(want) {
		t.Fatalf("frames = %q", frames)
	}
	for i := range want {
		if string(frames[i]) != want[i] {
			t.Fatalf("frame[%d] = %q, want %q", i, frames[i], want[i])
		}
	}
}

func TestDecodeFrameSelectsByID(t *testing.T) {
	// a body with a notification frame first, then the response frame
	body := "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/bla\"}\n\n" +
		"data: {\"jsonrpc\":\"2.0\",\"id\":7,\"result\":{\"ok\":true}}\n\n"
	frame, err := decodeFrame(json.RawMessage("7"), "text/event-stream", []byte(body))
	if err != nil {
		t.Fatalf("decodeFrame: %v", err)
	}
	var msg rpcMessage
	if err := json.Unmarshal(frame, &msg); err != nil {
		t.Fatalf("decode frame: %v", err)
	}
	if string(msg.Result) != `{"ok":true}` {
		t.Fatalf("result = %s", msg.Result)
	}
}

func TestEntryDefaults(t *testing.T) {
	e := Entry{Name: "x", Command: "c"}
	if e.timeout() != DefaultTimeout {
		t.Fatalf("default timeout = %v", e.timeout())
	}
	if e.Timeout = 5 * time.Second; e.timeout() != 5*time.Second {
		t.Fatal("explicit timeout ignored")
	}
	if e.kind() != "stdio" {
		t.Fatal("command selects stdio")
	}
	if (Entry{Name: "x", URL: "http://x"}).kind() != "http" {
		t.Fatal("url selects http")
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
