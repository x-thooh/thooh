package mcp

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/x-thooh/thooh/internal/tools"
)

// Live MCP verification: search → load → call through the real stack (no
// model involved) against operator-provided servers. Off unless the operator
// points a run at a live server, so CI stays hermetic:
//
//	MCP_LIVE_HTTP_URL=http://…           run the HTTP chain
//	MCP_LIVE_STDIO_CMD="prog args"       run the stdio chain
//	MCP_LIVE_HTTP_QUERY / MCP_LIVE_STDIO_QUERY            search terms
//	MCP_LIVE_HTTP_CALL_TOOL / MCP_LIVE_STDIO_CALL_TOOL    server tool to call
//	MCP_LIVE_HTTP_CALL_ARGS / MCP_LIVE_STDIO_CALL_ARGS    JSON arguments
//
// The chains exist to verify the client stack end to end; choose read-only
// call targets.
func TestLiveMCPHTTP(t *testing.T) {
	url := os.Getenv("MCP_LIVE_HTTP_URL")
	if url == "" {
		t.Skip("no MCP_LIVE_HTTP_URL; live verification off")
	}
	runLiveSearchCall(t, Entry{Name: "live-http", URL: url, Timeout: 30 * time.Second},
		os.Getenv("MCP_LIVE_HTTP_QUERY"),
		os.Getenv("MCP_LIVE_HTTP_CALL_TOOL"),
		os.Getenv("MCP_LIVE_HTTP_CALL_ARGS"))
}

func TestLiveMCPStdio(t *testing.T) {
	cmd := os.Getenv("MCP_LIVE_STDIO_CMD")
	if cmd == "" {
		t.Skip("no MCP_LIVE_STDIO_CMD; live verification off")
	}
	fields := strings.Fields(cmd)
	runLiveSearchCall(t, Entry{Name: "live-stdio", Command: fields[0], Args: fields[1:], Timeout: 30 * time.Second},
		os.Getenv("MCP_LIVE_STDIO_QUERY"),
		os.Getenv("MCP_LIVE_STDIO_CALL_TOOL"),
		os.Getenv("MCP_LIVE_STDIO_CALL_ARGS"))
}

// runLiveSearchCall exercises the full lazy path: list through a real
// connection, rank by the search rules, register, then call one loaded tool
// through the adapter.
func runLiveSearchCall(t *testing.T, entry Entry, query, callTool, callArgs string) {
	t.Helper()
	if query == "" {
		query = "status"
	}
	reg := tools.NewRegistry()
	s := NewServer(entry)
	defer func() { _ = s.Close() }()
	st := NewSearchTool([]*Server{s}, reg)

	out, err := st.Run(context.Background(), map[string]any{"query": query})
	if err != nil {
		t.Fatalf("mcp_search against %s: %v", entry.Name, err)
	}
	t.Logf("mcp_search(%q):\n%s", query, clip(out, 1200))
	if !strings.Contains(out, "Loaded") {
		t.Fatalf("search loaded nothing:\n%s", out)
	}
	loaded := 0
	for _, name := range reg.Names() {
		if strings.HasPrefix(name, mcpToolPrefix) {
			loaded++
		}
	}
	if loaded == 0 {
		t.Fatal("no mcp__ tools registered after search")
	}
	if callTool == "" {
		t.Log("no call target given; stopping after search→load")
		return
	}
	full := ToolName(entry.Name, callTool)
	tool, ok := reg.Get(full)
	if !ok {
		t.Fatalf("call target %s not among the %d loaded tools", full, loaded)
	}
	args := map[string]any{}
	if callArgs != "" {
		if err := json.Unmarshal([]byte(callArgs), &args); err != nil {
			t.Fatalf("call args not JSON: %v", err)
		}
	}
	res, err := tool.Run(context.Background(), args)
	if err != nil {
		t.Fatalf("call %s: %v\nresult: %s", full, err, clip(res, 400))
	}
	t.Logf("call %s ok:\n%s", full, clip(res, 1200))
	if strings.TrimSpace(res) == "" {
		t.Fatalf("call %s returned empty output", full)
	}
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
