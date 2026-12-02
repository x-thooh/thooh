package config

import (
	"os"
	"strings"
	"testing"
)

func TestMCPDefaultsOff(t *testing.T) {
	// A config with no mcp feature parses clean and reports the feature off:
	// nothing about existing behavior changes until the flag is set.
	cfg, err := parseConfig([]byte("provider: anthropic\n"), "test")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if cfg.MCPEnabled() {
		t.Fatal("mcp must default to disabled")
	}
	if len(cfg.MCP.Servers) != 0 {
		t.Fatalf("servers = %v", cfg.MCP.Servers)
	}
}

func TestMCPServerParsing(t *testing.T) {
	yaml := `
provider: anthropic
features:
  mcp: true
mcp:
  servers:
    magpie:
      url: http://127.0.0.1:3425/mcp/magpie/hub/thooh
      description: tool hub
    codegraph:
      command: codegraph
      args: [serve, --mcp]
      exposure: direct
      timeout_s: 120
`
	cfg, err := parseConfig([]byte(yaml), "test")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !cfg.MCPEnabled() {
		t.Fatal("features.mcp: true must enable mcp")
	}
	magpie := cfg.MCP.Servers["magpie"]
	if magpie.URL == "" || magpie.Command != "" {
		t.Fatalf("magpie entry = %+v", magpie)
	}
	if magpie.Exposure != "" {
		t.Fatalf("omitted exposure must stay empty (resolved as lazy at wiring): %q", magpie.Exposure)
	}
	cg := cfg.MCP.Servers["codegraph"]
	if cg.Command != "codegraph" || len(cg.Args) != 2 || cg.Exposure != MCPExposureDirect {
		t.Fatalf("codegraph entry = %+v", cg)
	}
	if cg.TimeoutS != 120 {
		t.Fatalf("timeout_s = %d", cg.TimeoutS)
	}
}

func TestMCPServerValidation(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		want string
	}{
		{"both transports", "mcp:\n  servers:\n    x:\n      command: c\n      url: http://e\n", "pick one transport"},
		{"no transport", "mcp:\n  servers:\n    x:\n      description: d\n", "needs either command"},
		{"bad exposure", "mcp:\n  servers:\n    x:\n      url: http://e\n      exposure: always\n", "exposure must be one of"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseConfig([]byte(tc.yaml), "test")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestMCPEnvExpansion(t *testing.T) {
	t.Setenv("TOKEN_TEST", "s3cret")
	yaml := `
mcp:
  servers:
    hub:
      url: http://e/mcp
      headers:
        Authorization: "Bearer ${TOKEN_TEST}"
        Keep: "plain"
      env:
        KEY: "${TOKEN_TEST}"
`
	cfg, err := parseConfig([]byte(yaml), "test")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	s := cfg.MCP.Servers["hub"]
	if got := s.Headers["Authorization"]; got != "Bearer s3cret" {
		t.Fatalf("header not expanded: %q", got)
	}
	if got := s.Headers["Keep"]; got != "plain" {
		t.Fatalf("plain value rewritten: %q", got)
	}
	if got := s.Env["KEY"]; got != "s3cret" {
		t.Fatalf("env not expanded: %q", got)
	}
}

func TestMCPArgsExpansion(t *testing.T) {
	t.Setenv("TOKEN_TEST", "s3cret")
	yaml := `
mcp:
  servers:
    local:
      command: c
      args: ["--token=${TOKEN_TEST}", plain]
`
	cfg, err := parseConfig([]byte(yaml), "test")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	s := cfg.MCP.Servers["local"]
	if len(s.Args) != 2 {
		t.Fatalf("args len = %d, want 2", len(s.Args))
	}
	if got := s.Args[0]; got != "--token=s3cret" {
		t.Fatalf("arg not expanded: %q", got)
	}
	if got := s.Args[1]; got != "plain" {
		t.Fatalf("plain arg rewritten: %q", got)
	}
}

func TestMCPEnvUnsetLeavesEmpty(t *testing.T) {
	_ = os.Unsetenv("DEFINITELY_UNSET_TOKEN_9182")
	yaml := `
mcp:
  servers:
    hub:
      url: http://e/mcp
      headers:
        Authorization: "Bearer ${DEFINITELY_UNSET_TOKEN_9182}"
`
	cfg, err := parseConfig([]byte(yaml), "test")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	// Unset variables expand to empty; a literal "${...}" would silently send
	// a broken header, so empty makes the misconfiguration visible at first use.
	if got := cfg.MCP.Servers["hub"].Headers["Authorization"]; got != "Bearer " {
		t.Fatalf("unset var should expand empty, got %q", got)
	}
}
