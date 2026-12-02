package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/x-thooh/thooh/internal/logx"
	"github.com/x-thooh/thooh/internal/profile"
)

// Version is overridable at build time via -ldflags "-X main.Version=...".
// Default "dev" makes local builds obvious in the splash screen.
var Version = "dev"

// chatSystemPrompt is always loaded, so it stays short and assumes nothing
// about which tools are registered. Behaviour that depends on a specific tool
// lives in the capability blocks below and is appended only when that tool is
// present — `thooh run` has no workflow or agent tool, and instructing a model to
// use tools it was not given wastes tokens and invites invented calls.
const chatSystemPrompt = `You are thooh, a coding agent working in the user's current working directory.

Inspect the project before changing it, and prefer the smallest change that does
the job. After changing code, run the checks that cover it and say what you ran;
if something could not be verified, say that instead of implying it passed.

Answer the request that was made. An inspection, explanation, review, or design
request is answered, not implemented, unless changes were asked for. Leave
unrelated work alone, and do not commit, push, or deploy unless asked.

Before a tool call, write one short sentence explaining what you are checking or
changing and why. Do not narrate obvious individual calls or expose private
reasoning. Issue independent reads, searches, or inspections together in one
response. When you finish a task, briefly summarize what changed.`

// workflowCapability is appended when the workflow tool is registered.
const workflowCapability = `

# Workflow checklist

For multi-step tasks, or when workflow instructions are provided, create a
visible checklist with the workflow tool before doing the work. Instructions may
come from the user's request, AGENTS.md, an invoked skill, or your own plan;
render them through the workflow tool either way, preserving the wording and
order of user-provided numbered steps. Do not invent a workflow for a simple
single-step request. Mark each high-level item running before working on it, and
done, failed, or skipped based on the outcome.`

// subagentCapability is appended when the agent tool is registered.
const subagentCapability = `

# Delegation

When the user asks for a coordinator-worker or orchestrated-agent flow, act as
the coordinator: plan first, delegate suitable self-contained tasks to subagents
with the agent tool, inspect their results, and base any workflow status on
evidence. Do not mirror every tool call manually; Thooh attaches tool and subagent
activity to the active workflow item automatically. Write subagent prompts from
the user's goal and current context, and use the normal tools directly when
delegation is unnecessary.`

// mcpSearchCapability is appended when the mcp_search tool is registered.
const mcpSearchCapability = `

# MCP tools

Tools from MCP servers are not listed in your tool declarations. When the user
asks for a capability you lack, search for it with mcp_search using a few
descriptive words; matching tools become available for the following calls.
Loaded tools keep their mcp__<server>__<tool> names. Search once per need and
reuse already-loaded tools instead of searching again.`

func main() {
	os.Exit(execute(os.Args[1:], stdio{
		in:  os.Stdin,
		out: os.Stdout,
		err: os.Stderr,
	}, lifecycle{
		init:  logx.InitFromEnv,
		close: logx.Close,
	}))
}

type stdio struct {
	in  io.Reader
	out io.Writer
	err io.Writer
}

type lifecycle struct {
	init  func() error
	close func() error
}

// execute owns process-lifetime setup and cleanup. It returns before main
// terminates the process, so deferred cleanup is never skipped on failures.
func execute(args []string, streams stdio, life lifecycle) int {
	if err := life.init(); err != nil {
		fmt.Fprintf(streams.err, "warning: THOOH_LOG: %v\n", err)
	}
	defer func() { _ = life.close() }()
	return run(args, streams)
}

// run is the testable command boundary. It owns signal handling, dispatches one
// command, and returns the process exit code without terminating the process.
func run(args []string, streams stdio) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logx.Debug("thooh start", "args", logx.SafeAny(args))

	// --agent is global: it selects the system prompt, not a subcommand, so it
	// is pulled out before dispatch and works with both chat and run.
	args, agentName, err := takeAgentFlag(args)
	if err != nil {
		fmt.Fprintln(streams.err, err)
		return 2
	}

	// `thooh` with no subcommand defaults to chat — the common case.
	if len(args) == 0 {
		return runChat(ctx, agentName, streams)
	}

	switch args[0] {
	case "chat":
		return runChat(ctx, agentName, streams)
	case "run":
		return runHeadless(ctx, args[1:], agentName, streams)
	case "agents":
		return runAgents(streams)
	case "sessions":
		return runSessions(ctx, args[1:], streams)
	case "doctor":
		return runDoctor(ctx, streams.out)
	case "resume":
		if len(args) < 2 {
			fmt.Fprintln(streams.err, "usage: thooh resume <session-id>")
			return 2
		}
		return resumeSession(ctx, args[1], agentName, streams)
	case "login":
		return runLogin(ctx, streams)
	case "logout":
		return runLogout(streams)
	case "-v", "--version", "version":
		printVersion(streams.out)
		return 0
	case "-h", "--help", "help":
		printUsage(streams.out)
		return 0
	default:
		logx.Debug("thooh unknown command", "command", args[0])
		fmt.Fprintf(streams.err, "unknown command: %s\n", args[0])
		printUsage(streams.out)
		return 2
	}
}

var errAgentNeedsName = fmt.Errorf("--agent needs a name, for example --agent=reviewer")

// takeAgentFlag removes --agent from anywhere in args and returns its value.
// It is handled here rather than by a FlagSet because it has to be readable
// before we know which subcommand is running.
func takeAgentFlag(args []string) ([]string, string, error) {
	var out []string
	name := ""
	seen := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		flag, value, hasValue := strings.Cut(arg, "=")
		if flag != "--agent" && flag != "-agent" {
			out = append(out, arg)
			continue
		}
		seen = true
		if hasValue {
			name = value
			continue
		}
		if i+1 >= len(args) {
			return nil, "", errAgentNeedsName
		}
		i++
		name = args[i]
	}
	if seen && strings.TrimSpace(name) == "" {
		return nil, "", errAgentNeedsName
	}
	return out, strings.TrimSpace(name), nil
}

// loadProfile resolves --agent. An unknown name is fatal: continuing with the
// built-in coding prompt would make a typo look like a working session.
func loadProfile(cwd, name string, errOut io.Writer) (profile.Profile, bool) {
	if name == "" {
		return profile.Profile{}, true
	}
	p, err := profile.Load(cwd, name)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return profile.Profile{}, false
	}
	return p, true
}

func runAgents(streams stdio) int {
	cwd, _ := os.Getwd()
	found, err := profile.List(cwd)
	if err != nil {
		fmt.Fprintf(streams.err, "agents: %v\n", err)
		return 1
	}
	if len(found) == 0 {
		fmt.Fprintln(streams.out, "No agents defined. Create one at ~/.thooh/agents/<name>.md or .thooh/agents/<name>.md")
		return 0
	}
	w := tabwriter.NewWriter(streams.out, 0, 0, 2, ' ', 0)
	for _, p := range found {
		fmt.Fprintf(w, "%s\t%s\n", p.Name, p.Path)
	}
	return flushTabwriter(w, streams.err)
}

func flushTabwriter(w *tabwriter.Writer, errOut io.Writer) int {
	if err := w.Flush(); err != nil {
		fmt.Fprintf(errOut, "write: %v\n", err)
		return 1
	}
	return 0
}

const usageText = `thooh — a Go coding agent

USAGE:
  thooh                Interactive chat mode (default)
  thooh chat           Interactive chat mode (explicit)
  thooh run [options] <prompt>
                     Run one headless prompt and exit
  thooh agents         List available agent prompts
  thooh sessions       List saved chat sessions
  thooh sessions search <query>
                     Search saved session transcripts
  thooh doctor         Check local config and environment
  thooh resume <id>    Resume a saved chat session
  thooh login          Log in to an OpenAI ChatGPT/Codex subscription (device code)
  thooh logout         Remove stored subscription credentials
  thooh version        Show the Thooh version (also -v, --version)
  thooh help           Show this help

CONFIG:
  Reads thooh.yaml (cwd) → ~/.thooh/config.yaml → embedded defaults.
  Select a backend with the "provider" key: "anthropic" (default), "openai", "openrouter", or "google".

  ANTHROPIC_API_KEY    required when provider is "anthropic"
  OPENAI_API_KEY       required for "openai" api_key auth (optional with openai_base_url)
  OPENROUTER_API_KEY   required when provider is "openrouter"
  GOOGLE_API_KEY       required when provider is "google"

  To use a ChatGPT subscription instead of an API key, set in thooh.yaml:
    provider: openai
    openai_auth: subscription
  then run "thooh login".

AGENT PROMPTS:
  --agent <name>     Replace the built-in system prompt with a markdown file
                     from ~/.thooh/agents/<name>.md or .thooh/agents/<name>.md.
                     Works with chat, run, and resume. Use "thooh agents" to list.

    thooh --agent=assistant
    thooh run --agent=reviewer "review the current diff"

HEADLESS RUN:
  thooh run --json --timeout 10m "Review this repo without changing files"
  cat prompt.md | thooh run --json
  git diff | thooh run "Review this diff" -

  Options: --timeout <duration>, --json
  stdin is the prompt when no prompt argument is given; pass "-" to prepend
  stdin to a prompt argument.`

func printUsage(out io.Writer) {
	fmt.Fprintln(out, usageText)
}

func printVersion(w io.Writer) {
	fmt.Fprintf(w, "thooh version %s\n", Version)
}
