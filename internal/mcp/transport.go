package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/x-thooh/thooh/internal/logx"
)

// ErrClosed reports use of a server after Close.
var ErrClosed = errors.New("mcp server closed")

// ErrDisconnected reports a transport that failed mid-request. The next call
// reconnects; the current one surfaces this error so callers can decide.
var ErrDisconnected = errors.New("mcp connection lost")

// transport carries JSON-RPC messages to one server.
type transport interface {
	// request sends one message and returns the response frame with the
	// matching id.
	request(ctx context.Context, body []byte) ([]byte, error)
	// notify sends one message that expects no response.
	notify(ctx context.Context, body []byte) error
	// close releases the transport and the server process, if any.
	close() error
}

// rpcMessage is one JSON-RPC 2.0 message in either direction. The protocol
// layers meanings: a response has ID plus Result or Error, a request has ID
// plus Method, a notification has Method without ID.
type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Error renders the JSON-RPC error with its protocol code.
func (e *rpcError) Error() string {
	return fmt.Sprintf("mcp error %d: %s", e.Code, e.Message)
}

// httpStatusError reports a non-2xx HTTP response so callers can classify
// transient failures and session expiry without parsing message strings.
type httpStatusError struct {
	Code int
}

// Error renders the unexpected HTTP status code.
func (e *httpStatusError) Error() string {
	return fmt.Sprintf("http status %d", e.Code)
}

// stdioTransport speaks newline-delimited JSON-RPC over a subprocess. A
// reader goroutine decouples the pipe from request waiters: server-initiated
// notifications would otherwise stall reading once a waiter leaves, and a
// stalled reader lets the server block on a full pipe.
type stdioTransport struct {
	cmd    proc
	stdin  io.WriteCloser
	frames chan []byte
}

// frameBufferFrames is the queue depth for frames no one is waiting for.
// Only notifications arrive between requests, and they are never acted on,
// so overflow drops them instead of blocking the pipe.
const frameBufferFrames = 64

func newStdio(e Entry) (*stdioTransport, error) {
	p, err := startProc(e)
	if err != nil {
		return nil, err
	}
	t := &stdioTransport{cmd: p, stdin: p.Stdin(), frames: make(chan []byte, frameBufferFrames)}
	go t.readLoop(p.Stdout())
	return t, nil
}

// readLoop parses stdout lines into frames until the process exits.
func (t *stdioTransport) readLoop(r io.Reader) {
	defer close(t.frames)
	buf := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := buf.ReadBytes('\n')
		if len(line) > 0 && json.Valid(line) {
			select {
			case t.frames <- line:
			default: // no waiter: notification, drop it
			}
		}
		if err != nil {
			// Reader death is the disconnect signal: waiters see ErrDisconnected
			// through the channel close, so log the cause and stop draining.
			logx.Debug("mcp stdio reader stopped", "error", err.Error())
			return
		}
	}
}

func (t *stdioTransport) request(ctx context.Context, body []byte) ([]byte, error) {
	want, err := requestID(body)
	if err != nil {
		return nil, err
	}
	if err := t.notify(ctx, body); err != nil {
		return nil, err
	}
	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("mcp stdio: %w", ctx.Err())
		case line, ok := <-t.frames:
			if !ok {
				return nil, fmt.Errorf("mcp stdio: %w", ErrDisconnected)
			}
			var in rpcMessage
			if err := json.Unmarshal(line, &in); err != nil {
				continue
			}
			if string(in.ID) != string(want) {
				continue
			}
			return line, nil
		}
	}
}

func (t *stdioTransport) notify(ctx context.Context, body []byte) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("mcp stdio notify: %w", err)
	}
	if _, err := t.stdin.Write(append(body, '\n')); err != nil {
		return fmt.Errorf("mcp stdio write: %w", err)
	}
	return nil
}

// close shuts the server down in the order that lets it exit cleanly first:
// close stdin, SIGTERM the process group, wait the grace period, SIGKILL the
// group. Wrappers such as npx or uvx put the real server in a child process,
// so only group signals reach it.
func (t *stdioTransport) close() error {
	_ = t.stdin.Close()
	_ = t.cmd.terminate()
	done := make(chan struct{})
	go func() {
		_ = t.cmd.wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(shutdownGrace):
		_ = t.cmd.kill()
		<-done
	}
	return nil
}

// shutdownGrace is how long the server may take to exit after stdin closes
// and SIGTERM arrives. It is a variable so tests shrink the kill path.
var shutdownGrace = 2 * time.Second

// httpTransport speaks streamable HTTP: every message is one POST, and the
// session id header the server returns on initialize is echoed afterwards.
type httpTransport struct {
	client    *http.Client
	url       string
	headers   map[string]string
	sessionID string
}

func newHTTP(e Entry) *httpTransport {
	return &httpTransport{client: &http.Client{}, url: e.URL, headers: e.Headers}
}

func (t *httpTransport) request(ctx context.Context, body []byte) ([]byte, error) {
	want, err := requestID(body)
	if err != nil {
		return nil, err
	}
	respBody, ctype, err := t.post(ctx, body)
	if err != nil {
		return nil, err
	}
	return decodeFrame(want, ctype, respBody)
}

func (t *httpTransport) notify(ctx context.Context, body []byte) error {
	_, _, err := t.post(ctx, body)
	return err
}

func (t *httpTransport) post(ctx context.Context, body []byte) (data []byte, contentType string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.url, strings.NewReader(string(body)))
	if err != nil {
		return nil, "", fmt.Errorf("mcp http request build: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range t.headers {
		req.Header.Set(k, v)
	}
	if t.sessionID != "" {
		req.Header.Set("Mcp-Session-Id", t.sessionID)
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("mcp http post %s: %w", t.url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
		t.sessionID = sid
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", &httpStatusError{Code: resp.StatusCode}
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, maxHTTPBodyBytes))
	if err != nil {
		return nil, "", fmt.Errorf("mcp http read: %w", err)
	}
	return data, resp.Header.Get("Content-Type"), nil
}

// maxHTTPBodyBytes bounds one HTTP response. Ordinary tool results are far
// smaller; a server that exceeds it is a protocol failure, not a memory sink.
const maxHTTPBodyBytes = 16 << 20

// decodeFrame extracts the response frame for want from a JSON or SSE body.
// Streamable HTTP may answer as an event stream whose frames interleave the
// response with server notifications.
func decodeFrame(want json.RawMessage, contentType string, data []byte) ([]byte, error) {
	mediaType := strings.TrimSpace(strings.Split(contentType, ";")[0])
	frames := [][]byte{data}
	if mediaType == "text/event-stream" {
		frames = sseDataFrames(data)
	}
	for _, frame := range frames {
		var in rpcMessage
		if err := json.Unmarshal(frame, &in); err != nil {
			continue
		}
		if string(in.ID) != string(want) {
			continue
		}
		return frame, nil
	}
	return nil, fmt.Errorf("mcp http: no response frame in %d bytes", len(data))
}

// sseDataFrames returns the data payload of every SSE event, joining the
// multi-line data fields of one event per the SSE format.
func sseDataFrames(body []byte) [][]byte {
	var frames [][]byte
	var current []string
	flush := func() {
		if len(current) > 0 {
			frames = append(frames, []byte(strings.Join(current, "\n")))
			current = nil
		}
	}
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case line == "":
			flush()
		case strings.HasPrefix(line, "data:"):
			current = append(current, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	flush()
	return frames
}

func (t *httpTransport) close() error {
	t.client.CloseIdleConnections()
	return nil
}

// requestID extracts the id field of a request body for response matching.
func requestID(body []byte) (json.RawMessage, error) {
	var probe struct {
		ID json.RawMessage `json:"id"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		return nil, fmt.Errorf("mcp decode own message: %w", err)
	}
	if len(probe.ID) == 0 {
		return nil, errors.New("mcp request without id")
	}
	return probe.ID, nil
}

// lockedTransport serializes message exchanges: JSON-RPC over one stream
// carries no interleaving, while thooh may call a server from concurrent
// tool groups.
type lockedTransport struct {
	mu sync.Mutex
	t  transport
}

func (l *lockedTransport) request(ctx context.Context, body []byte) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.t.request(ctx, body)
}

func (l *lockedTransport) notify(ctx context.Context, body []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.t.notify(ctx, body)
}

func (l *lockedTransport) close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.t.close()
}

// request builds one JSON-RPC request and returns the encoded body.
func request(method string, params any) ([]byte, error) {
	id := nextRequestID()
	msg := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	body, err := json.Marshal(msg)
	if err != nil {
		return nil, fmt.Errorf("mcp encode %s: %w", method, err)
	}
	return body, nil
}

// requestSeq numbers JSON-RPC ids. Ids only need to be unique per transport
// lifetime for response matching, not across reconnects.
var requestSeq atomic.Int64

func nextRequestID() int64 { return requestSeq.Add(1) }

// mustMarshal encodes a message that cannot fail by construction.
func mustMarshal(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte(`{"jsonrpc":"2.0","error":{"code":-32603,"message":"encode failed"}}`)
	}
	return b
}
