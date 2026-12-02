package main

import (
	"fmt"
	"io"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/x-thooh/thooh/internal/config"
	"github.com/x-thooh/thooh/internal/llm"
	"github.com/x-thooh/thooh/internal/profile"
	"github.com/x-thooh/thooh/internal/projectctx"
	"github.com/x-thooh/thooh/internal/skills"
	"github.com/x-thooh/thooh/internal/tools"
	"github.com/x-thooh/thooh/internal/workspace"
)

func newRegistry(cwd, root string, extra ...tools.Tool) *tools.Registry {
	base := append([]tools.Tool{
		tools.Bash{Timeout: tools.DefaultBashTimeout, CWD: cwd},
		tools.Grep{Root: root},
		tools.Glob{Root: root},
	}, tools.NewFileTools()...)
	return tools.NewRegistry(append(base, extra...)...)
}

// chatSystem builds the chat agent's system prompt as ordered blocks: a stable,
// cacheable base (the static instructions plus the skill catalog) followed by
// uncached dynamic session context blocks. Splitting it this way lets prompt
// caching reuse the base across turns and sessions while the project tail
// varies. Discovery errors are non-fatal, warning and falling back to the blocks
// built so far rather than failing to start.
func chatSystem(cfg *config.Config, cwd string, sk []skills.Skill, agentProfile profile.Profile, reg *tools.Registry, errOut io.Writer) (string, []llm.SystemBlock) {
	// Base block: static instructions plus the skill catalog. Stable within a session
	// and largely reused across them, so it's the cache breakpoint.
	//
	// An agent profile replaces the instructions outright rather than appending
	// to them: a personal assistant should not be carrying "run tests after you
	// change code". Everything after this block composes unchanged.
	instructions := chatSystemPrompt
	if agentProfile.Body != "" {
		instructions = agentProfile.Body
	}
	instructions += capabilitySections(reg)
	base := skills.Augment(instructions, sk)
	cache := cfg.PromptCachingEnabled()
	blocks := []llm.SystemBlock{{Text: base, Cache: cache}}
	// Dynamic tail: everything below is kept uncached and after the breakpoint
	// so it never evicts the cached base.
	if section := environmentSection(cwd, time.Now()); section != "" {
		blocks = append(blocks, llm.SystemBlock{Text: section})
	}
	if section := mcpServersSection(cfg, reg); section != "" {
		blocks = append(blocks, llm.SystemBlock{Text: section})
	}
	if cfg.AgentsFileEnabled() && cwd != "" {
		docs, err := projectctx.Load(cwd)
		if err != nil {
			fmt.Fprintf(errOut, "warning: AGENTS.md: %v\n", err)
		}
		if section := projectctx.Augment("", docs); section != "" {
			blocks = append(blocks, llm.SystemBlock{Text: section})
		}
	}
	var b strings.Builder
	for _, blk := range blocks {
		b.WriteString(blk.Text)
	}
	return b.String(), blocks
}

// mcpServersSection lists the configured MCP servers whose tools are not
// declared (lazy exposure). Like the skill catalog it is a directory, not
// the content: one line per server, so the model knows what exists and calls
// mcp_search to load. Direct-exposure servers need no line — their tools are
// declared up front.
func mcpServersSection(cfg *config.Config, reg *tools.Registry) string {
	if cfg == nil || reg == nil || !cfg.MCPEnabled() {
		return ""
	}
	if _, ok := reg.Get("mcp_search"); !ok {
		return ""
	}
	names := make([]string, 0, len(cfg.MCP.Servers))
	for name := range cfg.MCP.Servers {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("# MCP servers\n\n")
	b.WriteString("Tools of these servers are available through mcp_search.\n")
	for _, name := range names {
		cs := cfg.MCP.Servers[name]
		// hidden and direct entries are excluded: hidden is unreachable,
		// direct tools are already declared
		exp := cs.Exposure
		if exp == "" {
			exp = config.MCPExposureLazy
		}
		if exp != config.MCPExposureLazy {
			continue
		}
		if cs.Description != "" {
			fmt.Fprintf(&b, "- %s: %s\n", name, cs.Description)
		} else {
			fmt.Fprintf(&b, "- %s\n", name)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// environmentSection states where the agent is running. Without it the model
// has to spend a bash call on pwd and has no idea what today's date is. These
// facts are fixed for the session, so a branch name is deliberately absent: it
// changes underneath us and the model can ask git when it matters.
//
// The date is captured once, when the session starts, so a chat left open
// across midnight reports the previous day. Refreshing it would mean rebuilding
// the system blocks every turn, which is more machinery than the failure is
// worth; resuming a session rebuilds this section.
func environmentSection(cwd string, now time.Time) string {
	if cwd == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n# Environment\n\n")
	fmt.Fprintf(&b, "Working directory: %s\n", promptValue(cwd))
	if root := workspace.Root(cwd); root != cwd {
		fmt.Fprintf(&b, "Repository root: %s\n", promptValue(root))
	}
	fmt.Fprintf(&b, "Platform: %s\n", runtime.GOOS)
	fmt.Fprintf(&b, "Today's date: %s\n", now.Format("2006-01-02"))
	return b.String()
}

// promptValue keeps a discovered value on one line. A path may legally contain
// a newline, and pasting one verbatim would let a directory name introduce its
// own headings into the system prompt.
func promptValue(s string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
}

// capabilitySections returns the instructions for tools that are actually
// registered. A nil registry contributes nothing, which keeps the prompt honest
// for callers that build one later.
func capabilitySections(reg *tools.Registry) string {
	if reg == nil {
		return ""
	}
	var b strings.Builder
	if _, ok := reg.Get("workflow"); ok {
		b.WriteString(workflowCapability)
	}
	if _, ok := reg.Get("agent"); ok {
		b.WriteString(subagentCapability)
	}
	if _, ok := reg.Get("mcp_search"); ok {
		b.WriteString(mcpSearchCapability)
	}
	return b.String()
}

func loadConfig(errOut io.Writer) (*config.Config, bool) {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(errOut, "config: %v\n", err)
		return nil, false
	}
	return cfg, true
}

// loadSkills returns the built-in skills plus any discovered ones when the
// feature is enabled. A discovery error is non-fatal — it warns and falls
// back to the built-ins rather than failing to start.
func loadSkills(cfg *config.Config, cwd string, errOut io.Writer) []skills.Skill {
	if !cfg.SkillsEnabled() || cwd == "" {
		return defaultSkills(errOut)
	}
	sk, err := skills.Load(cwd)
	if err != nil {
		fmt.Fprintf(errOut, "warning: skills: %v\n", err)
		return defaultSkills(errOut)
	}
	return sk
}

// defaultSkills returns the built-ins, warning instead of exiting when the
// embedded assets are broken: a missing builtin is degraded, not fatal.
func defaultSkills(errOut io.Writer) []skills.Skill {
	sk, err := skills.Defaults()
	if err != nil {
		fmt.Fprintf(errOut, "warning: skills: %v\n", err)
		return nil
	}
	return sk
}
