// Package mcp implements a minimal Model Context Protocol client: it
// connects to configured servers over stdio or streamable HTTP, performs the
// initialize handshake, and lists and calls tools. Servers connect lazily on
// first use and reconnect on the next call after a transport failure. The
// client covers only tools (initialize, tools/list, tools/call); resources,
// sampling, OAuth, and progress notifications are out of scope.
//
// The package is a leaf: it depends only on the standard library and logx, so
// the agent loop and product wiring stay unaware of MCP specifics.
package mcp

import (
	"encoding/json"
	"strings"
	"time"
)

// DefaultTimeout bounds one JSON-RPC request when an entry sets none.
const DefaultTimeout = 60 * time.Second

// ToolInfo describes one tool a server lists.
type ToolInfo struct {
	Name        string
	Description string
	// InputSchema is the server-provided JSON Schema for the tool arguments,
	// kept raw so the adapter can hand it to providers unchanged.
	InputSchema json.RawMessage
}

// ContentBlock is one content block of a tools/call result. Only text blocks
// carry meaning for thooh; other types (images, audio, embedded resources)
// are preserved so callers can report what was dropped.
type ContentBlock struct {
	Type     string
	Text     string
	MimeType string
}

// CallResult is the outcome of one tools/call request.
type CallResult struct {
	Content []ContentBlock
	// IsError marks a tool-level failure the server reported in a valid
	// response, as opposed to a transport or protocol error.
	IsError bool
}

// Text joins the text blocks of the result with newlines.
func (r CallResult) Text() string {
	parts := make([]string, 0, len(r.Content))
	for _, b := range r.Content {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// Entry configures one MCP server. Exactly one of Command (stdio) and URL
// (streamable HTTP) must be set. Environment-variable expansion happens at
// configuration load, before an Entry reaches this package.
type Entry struct {
	// Name identifies the server in tool names, logs, and errors.
	Name string
	// Description is a one-line human summary used in prompts.
	Description string

	// Command, Args, and Env configure a stdio server. Env entries are added
	// on top of the thooh process environment.
	Command string
	Args    []string
	Env     map[string]string

	// URL points at a streamable HTTP endpoint. Headers are sent with every
	// request, after any authenticate header is injected.
	URL     string
	Headers map[string]string

	// Timeout bounds one request; zero means DefaultTimeout. Tool calls are
	// never retried, so a timeout means the tool may still be running on the
	// server.
	Timeout time.Duration
}

// timeout returns the effective per-request timeout.
func (e Entry) timeout() time.Duration {
	if e.Timeout > 0 {
		return e.Timeout
	}
	return DefaultTimeout
}

// kind reports the transport the entry selects.
func (e Entry) kind() string {
	if e.Command != "" {
		return "stdio"
	}
	return "http"
}
