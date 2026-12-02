package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"
)

// clientInfo identifies thooh in the initialize handshake.
var clientInfo = map[string]any{"name": "thooh", "version": "dev"}

// protocolVersion is the MCP revision thooh speaks. The three methods thooh
// uses have been stable across revisions, so a server that negotiates a
// different version is accepted as-is.
const protocolVersion = "2025-06-18"

// connectAttempts bounds dial + handshake retries. Tool calls are never
// retried: a retried call could run the tool twice.
const connectAttempts = 3

// Server is one configured MCP server. It connects lazily on first use,
// performs the initialize handshake, and reconnects on the call after a
// transport failure. All methods are safe for concurrent use; message
// exchanges are serialized per transport, so a slow call blocks other calls
// to the same server but never to other servers.
type Server struct {
	entry Entry

	mu        sync.Mutex
	tr        *lockedTransport
	connected bool
	closed    bool
	tools     []ToolInfo
	// instructions is the server's self-description from the handshake.
	instructions string

	// dial builds the transport; overridable in tests.
	dial func(Entry) (transport, error)
}

// NewServer returns a disconnected server for entry.
func NewServer(entry Entry) *Server {
	return &Server{entry: entry, dial: dialTransport}
}

func dialTransport(e Entry) (transport, error) {
	if e.Command != "" {
		return newStdio(e)
	}
	return newHTTP(e), nil
}

// Entry returns the server configuration.
func (s *Server) Entry() Entry { return s.entry }

// State reports the connection state for display: "disconnected",
// "connected", or "closed".
func (s *Server) State() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.closed:
		return "closed"
	case s.connected:
		return "connected"
	default:
		return "disconnected"
	}
}

// Instructions returns the server instructions from the handshake, or "".
func (s *Server) Instructions() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.instructions
}

// listToolsMaxPages bounds tools/list pagination so a misbehaving server
// cannot keep thooh paging forever.
const listToolsMaxPages = 64

// Tools lists the server's tools, connecting first. The result is cached
// until the connection drops, so repeated discovery calls do not re-list.
func (s *Server) Tools(ctx context.Context) ([]ToolInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}
	if s.tools != nil {
		return append([]ToolInfo(nil), s.tools...), nil
	}
	if err := s.ensureLocked(ctx); err != nil {
		return nil, err
	}
	var tools []ToolInfo
	var cursor string
	for page := 0; ; page++ {
		if page >= listToolsMaxPages {
			return nil, fmt.Errorf("mcp %s: tools/list exceeded %d pages", s.entry.Name, listToolsMaxPages)
		}
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var out struct {
			Tools []struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				InputSchema json.RawMessage `json:"inputSchema"`
			} `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		frame, err := s.exchangeLocked(ctx, "tools/list", params)
		if err != nil {
			return nil, err
		}
		if err := applyResult(frame, &out); err != nil {
			return nil, err
		}
		for _, t := range out.Tools {
			schema := t.InputSchema
			if len(schema) == 0 {
				schema = json.RawMessage(`{"type":"object"}`)
			}
			tools = append(tools, ToolInfo{Name: t.Name, Description: t.Description, InputSchema: schema})
		}
		if out.NextCursor == "" {
			break
		}
		cursor = out.NextCursor
	}
	s.tools = tools
	return append([]ToolInfo(nil), tools...), nil
}

// Call runs one tool on the server, connecting first. The call itself is
// never retried; a transport failure surfaces as an error, drops the
// connection, and the next call reconnects.
func (s *Server) Call(ctx context.Context, tool string, args map[string]any) (CallResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return CallResult{}, ErrClosed
	}
	if err := s.ensureLocked(ctx); err != nil {
		return CallResult{}, err
	}
	if args == nil {
		args = map[string]any{}
	}
	frame, err := s.exchangeLocked(ctx, "tools/call", map[string]any{"name": tool, "arguments": args})
	if err != nil {
		return CallResult{}, err
	}
	var out struct {
		Content []ContentBlock `json:"content"`
		IsError bool           `json:"isError"`
	}
	if err := applyResult(frame, &out); err != nil {
		return CallResult{}, err
	}
	return CallResult{Content: out.Content, IsError: out.IsError}, nil
}

// Close tears down the connection, if any. A closed server refuses further
// use with ErrClosed.
func (s *Server) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	s.connected = false
	s.tools = nil
	if s.tr != nil {
		tr := s.tr
		s.tr = nil
		return tr.close()
	}
	return nil
}

// Ensure connects and completes the handshake when the server is not yet
// connected. Exposure "direct" wiring calls it at startup to surface bad
// configuration early; lazy servers skip it until first use.
func (s *Server) Ensure(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	return s.ensureLocked(ctx)
}

// ensureLocked connects and handshakes when disconnected. A connect step that
// fails transiently is retried as a whole — fresh dial and fresh handshake —
// because retrying on a half-dead stdio pipe cannot recover. The caller
// holds mu.
func (s *Server) ensureLocked(ctx context.Context) error {
	if s.connected {
		return nil
	}
	var lastErr error
	for attempt := 1; attempt <= connectAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("mcp %s: connect: %w", s.entry.Name, err)
		}
		if attempt > 1 {
			select {
			case <-ctx.Done():
				return fmt.Errorf("mcp %s: connect: %w", s.entry.Name, ctx.Err())
			case <-time.After(transientRetryDelay(attempt - 1)):
			}
		}
		raw, err := s.dial(s.entry)
		if err != nil {
			// A failed dial is a configuration or launch problem, not a
			// transient network condition; retrying it just delays the error.
			return fmt.Errorf("mcp %s: connect: %w", s.entry.Name, err)
		}
		tr := &lockedTransport{t: raw}
		err = s.handshake(ctx, tr)
		if err == nil {
			s.tr = tr
			s.connected = true
			s.tools = nil
			return nil
		}
		lastErr = err
		_ = tr.close()
		if !isRetryableConnect(err) || attempt == connectAttempts {
			return fmt.Errorf("mcp %s: connect: %w", s.entry.Name, err)
		}
	}
	return fmt.Errorf("mcp %s: connect: %w", s.entry.Name, lastErr)
}

// handshake performs initialize and the initialized notification on a fresh
// transport.
func (s *Server) handshake(ctx context.Context, tr *lockedTransport) error {
	var out struct {
		ProtocolVersion string `json:"protocolVersion"`
		Instructions    string `json:"instructions"`
	}
	params := map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      clientInfo,
	}
	frame, err := exchangeOnce(ctx, s.entry, tr, "initialize", params)
	if err != nil {
		return err
	}
	if err := applyResult(frame, &out); err != nil {
		return err
	}
	notifyCtx, cancel := context.WithTimeout(ctx, s.entry.timeout())
	defer cancel()
	if err := tr.notify(notifyCtx, mustMarshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
	})); err != nil {
		return fmt.Errorf("initialized notification: %w", err)
	}
	s.instructions = out.Instructions
	return nil
}

// exchangeLocked performs one request on the live connection. The caller
// holds mu. A transport failure drops the connection; a protocol-level error
// (a valid JSON-RPC error frame) keeps it.
func (s *Server) exchangeLocked(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if s.tr == nil {
		return nil, ErrDisconnected
	}
	frame, err := exchangeOnce(ctx, s.entry, s.tr, method, params)
	if err != nil {
		s.dropLocked()
		return nil, err
	}
	return frame, nil
}

// exchangeOnce sends one request on tr with the entry timeout and returns
// the raw response frame. Transport failures error here; protocol-level
// errors travel in the frame and are separated by applyResult at the
// caller, so only transport failures drop the connection.
func exchangeOnce(ctx context.Context, e Entry, tr *lockedTransport, method string, params any) (json.RawMessage, error) {
	body, err := request(method, params)
	if err != nil {
		return nil, err
	}
	callCtx, cancel := context.WithTimeout(ctx, e.timeout())
	defer cancel()
	frame, err := tr.request(callCtx, body)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", method, err)
	}
	return frame, nil
}

// applyResult decodes a response frame into out, separating protocol-level
// errors (reported, connection kept) from decode failures.
func applyResult(frame json.RawMessage, out any) error {
	var resp rpcMessage
	if err := json.Unmarshal(frame, &resp); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	if resp.Error != nil {
		return resp.Error
	}
	if out != nil {
		if err := json.Unmarshal(resp.Result, out); err != nil {
			return fmt.Errorf("decode result: %w", err)
		}
	}
	return nil
}

// dropLocked marks the server disconnected after a transport failure. The
// next call redials, handshakes, and re-lists.
func (s *Server) dropLocked() {
	if s.tr != nil {
		tr := s.tr
		s.tr = nil
		go func() { _ = tr.close() }()
	}
	s.connected = false
	s.tools = nil
	s.instructions = ""
}

// isRetryableConnect classifies a handshake failure for the connect retry
// loop: a fresh transport that died mid-exchange is worth one more dial,
// while unknown errors fail fast.
func isRetryableConnect(err error) bool {
	if errors.Is(err, ErrDisconnected) {
		return true
	}
	return isTransient(err)
}

// isTransient classifies a same-transport failure as retry-safe. Timeouts
// and cancellations are ambiguous — the request may have reached the server
// — so they are never retried; neither are closed or dropped connections.
func isTransient(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, ErrClosed) || errors.Is(err, ErrDisconnected) {
		return false
	}
	var status *httpStatusError
	if errors.As(err, &status) {
		return status.Code == http.StatusRequestTimeout ||
			status.Code == http.StatusTooManyRequests ||
			status.Code >= 500
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}

// transientRetryDelay spaces connect retries.
func transientRetryDelay(attempt int) time.Duration {
	if attempt <= 1 {
		return 250 * time.Millisecond
	}
	return time.Second
}
