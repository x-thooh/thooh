package main

import (
	"context"
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/x-thooh/thooh/internal/config"
	"github.com/x-thooh/thooh/internal/mcp"
	"github.com/x-thooh/thooh/internal/tools"
)

// directConnectTimeout bounds the startup connection of "direct" servers.
// Beyond it the server is reported and skipped: a chat must not hang on one
// bad entry, and lazy servers stay lazy until first search.
const directConnectTimeout = 10 * time.Second

// setupMCP wires the configured MCP servers into reg. It is shared by chat
// and headless so both build identical capability sets.
//
// Direct servers connect at startup under directConnectTimeout and all their
// tools are registered; a failed entry warns and is skipped — visible
// failure, never a blocked start. Lazy servers register nothing until
// mcp_search loads their tools; one mcp_search tool is added when any lazy
// server exists. Hidden entries are skipped whole.
//
// It returns the servers that hold resources so the caller can close them;
// nil when the feature is disabled or nothing is configured, in which case
// nothing is registered and the process behaves exactly as before.
func setupMCP(ctx context.Context, cfg *config.Config, reg *tools.Registry, errOut io.Writer) []*mcp.Server {
	if cfg == nil || reg == nil || !cfg.MCPEnabled() || len(cfg.MCP.Servers) == 0 {
		return nil
	}
	names := make([]string, 0, len(cfg.MCP.Servers))
	for name := range cfg.MCP.Servers {
		names = append(names, name)
	}
	sort.Strings(names)

	var live []*mcp.Server
	var lazy []*mcp.Server
	for _, name := range names {
		cs := cfg.MCP.Servers[name]
		server := mcp.NewServer(entryFromConfig(name, cs))
		switch effectiveExposure(cs) {
		case config.MCPExposureHidden:
			continue
		case config.MCPExposureDirect:
			ctx, cancel := context.WithTimeout(ctx, directConnectTimeout)
			list, err := directTools(ctx, server)
			cancel()
			if err != nil {
				fmt.Fprintf(errOut, "warning: mcp %s: %v (entry skipped)\n", name, err)
				_ = server.Close()
				continue
			}
			mcp.RegisterTools(reg, server, list)
			live = append(live, server)
		default:
			lazy = append(lazy, server)
			live = append(live, server)
		}
	}
	if len(lazy) > 0 {
		reg.Register(mcp.NewSearchTool(lazy, reg))
	}
	return live
}

// entryFromConfig maps one thooh.yaml server entry to a client Entry.
func entryFromConfig(name string, cs config.MCPServer) mcp.Entry {
	e := mcp.Entry{
		Name:    name,
		Command: cs.Command,
		Args:    cs.Args,
		URL:     cs.URL,
		Headers: cs.Headers,
		Env:     cs.Env,
	}
	if cs.TimeoutS > 0 {
		e.Timeout = time.Duration(cs.TimeoutS) * time.Second
	}
	return e
}

// effectiveExposure resolves an omitted exposure to the default lazy.
func effectiveExposure(cs config.MCPServer) string {
	if cs.Exposure == "" {
		return config.MCPExposureLazy
	}
	return cs.Exposure
}

// directTools connects and lists a direct server, returning its tools.
func directTools(ctx context.Context, server *mcp.Server) ([]mcp.ToolInfo, error) {
	if err := server.Ensure(ctx); err != nil {
		return nil, err
	}
	return server.Tools(ctx)
}

// closeMCPServers closes all servers, reporting the first error: closing is
// best-effort teardown on the way out, not a step that can still fail a chat.
func closeMCPServers(servers []*mcp.Server) error {
	var firstErr error
	for _, s := range servers {
		if err := s.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
