package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/x-thooh/thooh/internal/llm"
	"github.com/x-thooh/thooh/internal/tools"
)

// mcpToolPrefix namespaces every MCP tool so approvals, audit, and prompts
// can trace a tool to its server. Characters outside letters, digits, and
// underscores are replaced so a provider cannot smuggle structure through a
// server or tool name.
const mcpToolPrefix = "mcp__"

// ToolName builds the registered name of a server tool: mcp__<server>__<tool>.
func ToolName(server, tool string) string {
	return mcpToolPrefix + sanitizeName(server) + "__" + sanitizeName(tool)
}

// isNameRune reports whether r survives tool-name sanitization: letters,
// digits, and underscores.
func isNameRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_'
}

func sanitizeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if isNameRune(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// toolAdapter exposes one MCP server tool as a thooh Tool. It never
// implements ParallelTool: a remote call's side effects are unknown, so it
// fails closed to serial execution, exactly like bash.
type toolAdapter struct {
	server *Server
	tool   ToolInfo
}

// NewTool adapts one server tool for a registry.
func NewTool(server *Server, tool ToolInfo) tools.Tool {
	return &toolAdapter{server: server, tool: tool}
}

// Name returns the namespaced tool name.
func (t *toolAdapter) Name() string { return ToolName(t.server.Entry().Name, t.tool.Name) }

// Spec declares the tool to providers, preserving the server's schema.
func (t *toolAdapter) Spec() llm.ToolSpec {
	schema := map[string]any{"type": "object"}
	_ = json.Unmarshal(t.tool.InputSchema, &schema)
	description := t.tool.Description
	if description == "" {
		description = fmt.Sprintf("Tool %s of MCP server %s.", t.tool.Name, t.server.Entry().Name)
	}
	return llm.ToolSpec{
		Name:        t.Name(),
		Description: description,
		InputSchema: schema,
	}
}

// Run calls the server tool. A server-reported IsError maps to an error
// result that keeps the server's text, so the model sees both; transport
// failures return the error and the adapter stays reconnectable for the next
// call.
func (t *toolAdapter) Run(ctx context.Context, input map[string]any) (string, error) {
	res, err := t.server.Call(ctx, t.tool.Name, input)
	text := tools.TruncateOutput(res.Text(), tools.MaxOutputBytes)
	if err != nil {
		if text != "" {
			return text, fmt.Errorf("mcp %s: %w", t.server.Entry().Name, err)
		}
		return "", fmt.Errorf("mcp %s: %w", t.server.Entry().Name, err)
	}
	if res.IsError {
		return text, fmt.Errorf("mcp %s: tool %s reported an error", t.server.Entry().Name, t.tool.Name)
	}
	return text, nil
}

// RegisterTools adapts and registers every listed tool of a server. It
// returns the registered names in server listing order.
func RegisterTools(reg *tools.Registry, server *Server, list []ToolInfo) []string {
	names := make([]string, 0, len(list))
	for _, info := range list {
		reg.Register(NewTool(server, info))
		names = append(names, ToolName(server.Entry().Name, info.Name))
	}
	return names
}

// SortedToolNames returns the names sorted, for deterministic reporting.
func SortedToolNames(names []string) []string {
	out := append([]string(nil), names...)
	sort.Strings(out)
	return out
}
