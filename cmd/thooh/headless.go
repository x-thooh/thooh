package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/x-thooh/thooh/internal/agent"
	"github.com/x-thooh/thooh/internal/workspace"
)

type headlessOptions struct {
	timeout time.Duration
	json    bool
}

type headlessResult struct {
	OK         bool   `json:"ok"`
	ElapsedMS  int64  `json:"elapsed_ms"`
	Provider   string `json:"provider"`
	Model      string `json:"model"`
	ToolCalls  int    `json:"tool_calls"`
	ToolErrors int    `json:"tool_errors"`
	Final      string `json:"final,omitempty"`
	Error      string `json:"error,omitempty"`
}

func runHeadless(ctx context.Context, args []string, agentName string, streams stdio) int {
	opts, prompt, err := parseHeadlessArgs(args, streams.in)
	if err != nil {
		fmt.Fprintln(streams.err, err)
		fmt.Fprintln(streams.err, "usage: thooh run [--json] [--timeout 10m] <prompt> [-]")
		return 2
	}
	if opts.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.timeout)
		defer cancel()
	}
	started := time.Now()
	cfg, ok := loadConfig(streams.err)
	if !ok {
		return 1
	}
	providerName, model := cfg.Provider, cfg.Model
	prov, err := checkedProvider(ctx, cfg, providerName)
	if err != nil {
		finishHeadless(opts, headlessResult{OK: false, ElapsedMS: time.Since(started).Milliseconds(), Provider: providerName, Model: model, Error: err.Error()}, streams)
		return 1
	}
	cwd, _ := os.Getwd()
	root := workspace.Root(cwd)
	agentProfile, ok := loadProfile(cwd, agentName, streams.err)
	if !ok {
		return 1
	}
	// Skills are not advertised in headless runs: /name and $name invocation
	// are interactive, so the catalog would only spend prompt tokens.
	reg := newRegistry(cwd, root)
	mcpLive := setupMCP(ctx, cfg, reg, nil)
	defer func() { _ = closeMCPServers(mcpLive) }()
	system, systemBlocks := chatSystem(cfg, cwd, nil, agentProfile, reg, streams.err)

	var toolCalls, toolErrors int
	ag := agent.New(agent.Config{
		Model:        model,
		System:       system,
		SystemBlocks: systemBlocks,
		Provider:     prov,
		Tools:        reg,
		Compactor:    chatCompactor(prov, model, cfg),
		OnEvent: func(e agent.Event) {
			switch e.Kind {
			case agent.EventToolCall:
				toolCalls++
			case agent.EventToolResult:
				if e.IsError {
					toolErrors++
				}
			}
		},
	})
	out, err := ag.Send(ctx, prompt)
	result := headlessResult{
		OK:         err == nil,
		ElapsedMS:  time.Since(started).Milliseconds(),
		Provider:   prov.Name(),
		Model:      model,
		ToolCalls:  toolCalls,
		ToolErrors: toolErrors,
		Final:      out,
	}
	if err != nil {
		result.Error = err.Error()
	}
	finishHeadless(opts, result, streams)
	if err != nil {
		return 1
	}
	return 0
}

func parseHeadlessArgs(args []string, stdin io.Reader) (headlessOptions, string, error) {
	opts := headlessOptions{timeout: 10 * time.Minute}
	for _, arg := range args {
		if arg == "--permission" || arg == "-permission" ||
			strings.HasPrefix(arg, "--permission=") || strings.HasPrefix(arg, "-permission=") {
			return opts, "", fmt.Errorf("--permission has been removed; run Thooh inside a sandbox and use tool_approvals for optional interactive confirmations")
		}
	}
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.DurationVar(&opts.timeout, "timeout", opts.timeout, "maximum wall-clock duration")
	fs.BoolVar(&opts.json, "json", false, "print a JSON summary instead of plain text")
	if err := fs.Parse(args); err != nil {
		return opts, "", err
	}
	// stdin is the prompt when no prompt argument is given, and is prepended to
	// the arguments when one of them is "-". It is never read otherwise: a
	// harness that keeps an idle pipe open on stdin would block io.ReadAll
	// forever, and nothing about `thooh run "prompt"` asks for stdin.
	parts, wantStdin := takeStdinMarker(fs.Args())
	if (wantStdin || len(parts) == 0) && stdin != nil && !isCharacterDevice(stdin) {
		b, err := io.ReadAll(stdin)
		if err != nil {
			return opts, "", fmt.Errorf("read stdin: %w", err)
		}
		if s := strings.TrimSpace(string(b)); s != "" {
			parts = append([]string{s}, parts...)
		}
	}
	prompt := strings.TrimSpace(strings.Join(parts, " "))
	if prompt == "" {
		return opts, "", fmt.Errorf("thooh run: missing prompt")
	}
	return opts, prompt, nil
}

// takeStdinMarker removes a literal "-" argument and reports whether one was
// present, so `cat diff | thooh run "review this" -` combines both.
func takeStdinMarker(args []string) ([]string, bool) {
	out := make([]string, 0, len(args))
	found := false
	for _, arg := range args {
		if arg == "-" {
			found = true
			continue
		}
		out = append(out, arg)
	}
	return out, found
}

func isCharacterDevice(in io.Reader) bool {
	input, ok := in.(interface {
		Stat() (os.FileInfo, error)
	})
	if !ok {
		return false
	}
	info, err := input.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func finishHeadless(opts headlessOptions, result headlessResult, streams stdio) {
	if opts.json {
		b, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			fmt.Fprintf(streams.err, "encode result: %v\n", err)
			return
		}
		fmt.Fprintln(streams.out, string(b))
		return
	}
	if result.Final != "" {
		fmt.Fprintln(streams.out, result.Final)
	}
	if result.Error != "" {
		fmt.Fprintln(streams.err, result.Error)
	}
}
