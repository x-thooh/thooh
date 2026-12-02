package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/x-thooh/thooh/internal/agent"
	"github.com/x-thooh/thooh/internal/approval"
	"github.com/x-thooh/thooh/internal/compact"
	"github.com/x-thooh/thooh/internal/config"
	"github.com/x-thooh/thooh/internal/llm"
	"github.com/x-thooh/thooh/internal/session"
	"github.com/x-thooh/thooh/internal/subagent"
	"github.com/x-thooh/thooh/internal/tools"
	"github.com/x-thooh/thooh/internal/tui"
	"github.com/x-thooh/thooh/internal/workflow"
	"github.com/x-thooh/thooh/internal/workspace"
)

func runChat(ctx context.Context, agentName string, streams stdio) int {
	store, ok := loadSessionStore(streams.err)
	if !ok {
		return 1
	}
	return runChatSession(ctx, store, nil, agentName, streams)
}

func resumeSession(ctx context.Context, id string, agentName string, streams stdio) int {
	store, ok := loadSessionStore(streams.err)
	if !ok {
		return 1
	}
	sess, err := store.Load(ctx, id)
	if err != nil {
		if errors.Is(err, session.ErrNotFound) {
			fmt.Fprintf(streams.err, "session not found: %s\n", id)
		} else {
			fmt.Fprintf(streams.err, "load session: %v\n", err)
		}
		return 1
	}
	restoreSessionCWD(sess.Metadata.CWD, streams.err)
	// A resumed session keeps the agent it was started with unless the user
	// names a different one; reverting to the coding prompt mid-conversation
	// would change who the agent is.
	if agentName == "" {
		agentName = sess.Metadata.Agent
	}
	return runChatSession(ctx, store, sess, agentName, streams)
}

func restoreSessionCWD(cwd string, errOut io.Writer) {
	if cwd == "" {
		return
	}
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		fmt.Fprintf(errOut, "warning: session cwd %s is unavailable; using current directory\n", cwd)
		return
	}
	if err := os.Chdir(cwd); err != nil {
		fmt.Fprintf(errOut, "warning: session cwd %s: %v; using current directory\n", cwd, err)
	}
}

func runChatSession(ctx context.Context, store *session.Store, sess *session.Session, agentName string, streams stdio) int {
	cfg, ok := loadConfig(streams.err)
	if !ok {
		return 1
	}
	providerName, model := sessionBackend(cfg, sessionMetadata(sess), streams.err)
	prov, err := chatSessionProvider(ctx, cfg, sess, providerName)
	if err != nil && providerName != cfg.Provider {
		fmt.Fprintf(streams.err, "warning: cannot resume with %s (%v); continuing with %s model %s\n", providerName, err, cfg.Provider, cfg.Model)
		providerName, model = cfg.Provider, cfg.Model
		prov, err = newProvider(cfg, cfg.Provider)
		if err != nil {
			fmt.Fprintln(streams.err, err)
			return 1
		}
	} else if err != nil {
		fmt.Fprintln(streams.err, err)
		return 1
	}

	cwd, _ := os.Getwd() // "" on failure → cwd-dependent capabilities are skipped
	root := workspace.Root(cwd)
	agentProfile, ok := loadProfile(cwd, agentName, streams.err)
	if !ok {
		return 1
	}
	// The chat agent is the primary coordinator. It gets the agent tool (as
	// caller node 0) so it can spawn amnesiac subagents with self-contained
	// prompts directly from the conversation. Sequencing is the agent's
	// judgment, not a stored workflow artifact.
	var extra []tools.Tool
	var agentRunner *subagent.AgentRunner
	var agentRunnerFollowsCoordinator bool
	var workflowEvents <-chan workflow.Event
	wf := make(chan workflow.Event, 128)
	workflowEvents = wf
	extra = append(extra, workflow.Tool{Events: wf})
	if cwd != "" {
		var at subagent.AgentTool
		workerProvider, workerModel, followsCoordinator := subagentBackend(ctx, cfg, prov, model)
		agentRunnerFollowsCoordinator = followsCoordinator
		at, _, agentRunner = chatAgentTool(workerProvider, workerModel, cwd, root, cfg)
		extra = append(extra, at)
	}
	reg := newRegistry(cwd, root, extra...)
	mcpServers := setupMCP(ctx, cfg, reg, streams.err)
	defer func() { _ = closeMCPServers(mcpServers) }()

	if sess == nil {
		var err error
		adapterName := prov.Name()
		sess, err = store.Create(ctx, session.Metadata{
			CWD:        cwd,
			Agent:      agentProfile.Name,
			Model:      model,
			Provider:   sessionProviderID(adapterName),
			OpenAIAuth: adapterOpenAIAuth(adapterName),
		})
		if err != nil {
			fmt.Fprintf(streams.err, "create session: %v\n", err)
			return 1
		}
	}
	// Skills are loaded once: the catalog is advertised in the system prompt
	// (via chatSystem), and the same slice drives $name and /name expansion in
	// the TUI.
	sk := loadSkills(cfg, cwd, streams.err)

	system, systemBlocks := chatSystem(cfg, cwd, sk, agentProfile, reg, streams.err)
	var requiresApproval func(string, map[string]any) bool
	if len(cfg.ToolApprovals) > 0 {
		requiresApproval = approval.New(cfg.ToolApprovals).Requires
	}
	ag := agent.New(agent.Config{
		Model:            model,
		System:           system,
		SystemBlocks:     systemBlocks,
		Provider:         prov,
		Tools:            reg,
		Compactor:        chatCompactor(prov, model, cfg),
		RequiresApproval: requiresApproval,
		Messages:         sess.Messages,
		Usage:            sess.Usage,
	})

	saveSession := func() error {
		return saveChatSession(ctx, store, sess, ag, cwd, agentProfile.Name)
	}

	switchModel := func(nextModel string) error {
		if agentRunner != nil && agentRunnerFollowsCoordinator {
			if err := agentRunner.SetBackend(prov, nextModel); err != nil {
				return err
			}
		}
		return ag.SetBackend(prov, nextModel, chatCompactor(prov, nextModel, cfg))
	}

	if err := tui.Run(ctx, ag, model, Version, cwd, sk,
		tui.WithAfterSend(saveSession),
		tui.WithModelSwitcher(providerName, modelChoices(ctx, cfg, providerName, streams.err), switchModel),
		tui.WithWorkflowEvents(workflowEvents),
		tui.WithVerbose(cfg.VerboseEnabled()),
		tui.WithIO(streams.in, streams.out),
	); err != nil {
		fmt.Fprintln(streams.err, err)
		return 1
	}
	return 0
}

func saveChatSession(ctx context.Context, store *session.Store, sess *session.Session, ag *agent.Agent, cwd, agentName string) error {
	activeProvider, activeModel := ag.Backend()
	sess.Messages = ag.Transcript()
	sess.Usage = ag.Usage()
	sess.Metadata.CWD = cwd
	// Resuming with a different --agent switches the session's agent, so record
	// the one actually in use rather than the one it was created with.
	sess.Metadata.Agent = agentName
	sess.Metadata.Model = activeModel
	sess.Metadata.Provider = sessionProviderID(activeProvider)
	sess.Metadata.OpenAIAuth = adapterOpenAIAuth(activeProvider)
	return store.Save(ctx, sess)
}

func chatCompactor(prov llm.Provider, model string, cfg *config.Config) compact.Compactor {
	contextWindowTokens := 0
	if cfg != nil {
		contextWindowTokens = cfg.Compaction.ContextWindowTokens
	}
	return compact.NewSummarizerForContextWindow(prov, model, contextWindowTokens)
}

func sessionMetadata(sess *session.Session) session.Metadata {
	if sess == nil {
		return session.Metadata{}
	}
	return sess.Metadata
}
