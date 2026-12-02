package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/x-thooh/thooh/internal/config"
	"github.com/x-thooh/thooh/internal/llm"
	"github.com/x-thooh/thooh/internal/tools"
)

func TestSetupMCPDisabledByDefault(t *testing.T) {
	// With no mcp feature the wiring registers nothing and returns nil: the
	// registry, prompts, and behavior are exactly as before the feature.
	// Pin an empty HOME so the embedded default is what loads.
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Chdir(dir)
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.MCPEnabled() {
		t.Fatal("embedded default config must not enable mcp")
	}
	reg := tools.NewRegistry(tools.NewFileTools()...)
	before := reg.Names()
	live := setupMCP(context.Background(), cfg, reg, os.Stderr)
	if live != nil {
		t.Fatalf("live servers = %v, want nil", live)
	}
	if after := reg.Names(); strings.Join(after, ",") != strings.Join(before, ",") {
		t.Fatalf("registry changed while disabled: %v", after)
	}
}

func TestSetupMCPLazyRegistersSearchOnly(t *testing.T) {
	cfg := configForMCPTest(t, `
mcp:
  servers:
    hub:
      url: http://127.0.0.1:1/mcp
      description: unreachable but lazy
`)
	reg := tools.NewRegistry()
	live := setupMCP(context.Background(), cfg, reg, os.Stderr)
	defer func() { _ = closeMCPServers(live) }()
	if len(live) != 1 {
		t.Fatalf("live = %d servers, want 1", len(live))
	}
	// lazy: only mcp_search is registered; the server was never contacted
	if _, ok := reg.Get("mcp_search"); !ok {
		t.Fatal("mcp_search not registered for a lazy server")
	}
	if got := reg.Names(); len(got) != 1 || got[0] != "mcp_search" {
		t.Fatalf("registry = %v, want only mcp_search", got)
	}
	// the prompt catalog lists the lazy server
	section := mcpServersSection(cfg, reg)
	if !strings.Contains(section, "- hub: unreachable but lazy") {
		t.Fatalf("catalog missing lazy server: %q", section)
	}
}

func TestSetupMCPDirectRegistersTools(t *testing.T) {
	cfg := configForMCPTest(t, `
mcp:
  servers:
    hub:
      url: `+testMCPServerURL(t)+`
      exposure: direct
`)
	reg := tools.NewRegistry()
	live := setupMCP(context.Background(), cfg, reg, os.Stderr)
	defer func() { _ = closeMCPServers(live) }()
	specs := reg.Specs()
	if len(specs) != 2 { // echo + reverse from the test server
		t.Fatalf("specs = %d, want 2", len(specs))
	}
	// no mcp_search: everything is already declared
	if _, ok := reg.Get("mcp_search"); ok {
		t.Fatal("mcp_search registered although every server is direct")
	}
	if section := mcpServersSection(cfg, reg); section != "" {
		t.Fatalf("direct-only config must have no catalog section: %q", section)
	}
}

func TestSetupMCPBadDirectWarnsAndContinues(t *testing.T) {
	cfg := configForMCPTest(t, `
mcp:
  servers:
    dead:
      url: http://127.0.0.1:1/mcp
      exposure: direct
    hub:
      url: `+testMCPServerURL(t)+`
      exposure: direct
`)
	reg := tools.NewRegistry()
	live := setupMCP(context.Background(), cfg, reg, os.Stderr)
	defer func() { _ = closeMCPServers(live) }()
	if got := len(reg.Specs()); got != 2 {
		t.Fatalf("working server lost to the dead one: %d specs", got)
	}
}

func TestSetupMCPHiddenSkipped(t *testing.T) {
	cfg := configForMCPTest(t, `
mcp:
  servers:
    secret:
      url: http://127.0.0.1:1/mcp
      exposure: hidden
`)
	reg := tools.NewRegistry()
	live := setupMCP(context.Background(), cfg, reg, os.Stderr)
	defer func() { _ = closeMCPServers(live) }()
	if got := len(reg.Names()); got != 0 {
		t.Fatalf("hidden server registered tools: %v", reg.Names())
	}
	if len(live) != 0 {
		t.Fatalf("hidden server is live: %d", len(live))
	}
}

func TestCapabilitySectionWithSearch(t *testing.T) {
	reg := tools.NewRegistry(&fakeMCPSearch{})
	if !strings.Contains(capabilitySections(reg), "# MCP tools") {
		t.Fatal("capability block missing for mcp_search registration")
	}
	reg2 := tools.NewRegistry()
	if strings.Contains(capabilitySections(reg2), "# MCP tools") {
		t.Fatal("capability block present without mcp_search")
	}
}

type fakeMCPSearch struct{}

func (f *fakeMCPSearch) Name() string { return "mcp_search" }

// Spec returns a minimal declaration; only the name matters here.
func (f *fakeMCPSearch) Spec() llm.ToolSpec { return llm.ToolSpec{Name: "mcp_search"} }

// Run satisfies tools.Tool.
func (f *fakeMCPSearch) Run(context.Context, map[string]any) (string, error) { return "", nil }

// configForMCPTest loads a config through the real first-hit path: a temp
// directory holding thooh.yaml with the mcp feature on and the given "mcp:"
// block, so the test exercises config.Load, validation, and env expansion
// exactly as a user run would.
func configForMCPTest(t *testing.T, mcpYaml string) *config.Config {
	t.Helper()
	dir := t.TempDir()
	yaml := "features:\n  mcp: true\n" + mcpYaml
	if err := os.WriteFile(filepath.Join(dir, "thooh.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("HOME", dir) // keep first-hit resolution inside the temp dir
	t.Chdir(dir)
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	return cfg
}

// testMCPServerURL starts a minimal streamable-HTTP MCP server that lists
// the tools echo and reverse, and returns its URL.
func testMCPServerURL(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(body, &msg)
		if msg.Method == "" {
			return
		}
		resp := map[string]any{"jsonrpc": "2.0", "id": msg.ID}
		switch msg.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "test-sess")
			resp["result"] = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}}
		case "tools/list":
			resp["result"] = map[string]any{"tools": []map[string]any{
				{"name": "echo", "description": "echo a message", "inputSchema": map[string]any{"type": "object"}},
				{"name": "reverse", "description": "reverse a message", "inputSchema": map[string]any{"type": "object"}},
			}}
		default:
			resp["error"] = map[string]any{"code": -32601, "message": "no " + msg.Method}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}
