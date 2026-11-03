package tui

import (
	"context"
	"io"
	"os"

	tea "charm.land/bubbletea/v2"

	"github.com/owainlewis/neo/internal/agent"
	"github.com/owainlewis/neo/internal/logx"
	"github.com/owainlewis/neo/internal/skills"
	"github.com/owainlewis/neo/internal/workflow"
)

// Options configures the chat program: callbacks, model choices, and streams.
type Options struct {
	AfterSend      func() error
	ModelChoices   []ModelChoice
	Provider       string
	ModelSwitcher  func(string) error
	WorkflowEvents <-chan workflow.Event
	Verbose        bool
	Input          io.Reader
	Output         io.Writer
}

// Option mutates Options during program construction.
type Option func(*Options)

// WithAfterSend runs fn after each completed turn.
func WithAfterSend(fn func() error) Option {
	return func(opts *Options) { opts.AfterSend = fn }
}

// WithModelSwitcher enables model selection for the active provider. The
// callback must finish the model switch before returning.
func WithModelSwitcher(provider string, choices []ModelChoice, fn func(string) error) Option {
	return func(opts *Options) {
		opts.Provider = provider
		opts.ModelChoices = choices
		opts.ModelSwitcher = fn
	}
}

// WithWorkflowEvents delivers checklist events from the workflow tool.
func WithWorkflowEvents(ch <-chan workflow.Event) Option {
	return func(opts *Options) { opts.WorkflowEvents = ch }
}

// WithVerbose controls tool activity rendering: false (the default) shows live
// activity and concise completed receipts while hiding successful tool result
// bodies; true restores full tool call/result cards. Errors always render in
// full regardless of this setting.
func WithVerbose(verbose bool) Option {
	return func(opts *Options) { opts.Verbose = verbose }
}

// WithIO configures the terminal streams used by Bubble Tea. When omitted,
// Run preserves the standard stdin/stdout behavior.
func WithIO(input io.Reader, output io.Writer) Option {
	return func(opts *Options) {
		opts.Input = input
		opts.Output = output
	}
}

// Run starts the Bubble Tea chat TUI. It returns when the user quits. cwd is
// the effective working directory for display and file references. sk is the
// loaded skill set used for $name expansion (nil when the feature is off).
func Run(ctx context.Context, ag *agent.Agent, model, version, cwd string, sk []skills.Skill, options ...Option) error {
	logx.Debug("tui start", "model", model, "skills", len(sk))
	opts := Options{}
	for _, option := range options {
		option(&opts)
	}
	m, err := newModel(ctx, ag, model, version, cwd, sk, opts)
	if err != nil {
		return err
	}
	// AltScreen + MouseMode are properties of the View in v2 (see View()).
	p := tea.NewProgram(m, programOptions(opts)...)
	// Pipe agent events directly into the Bubble Tea program. This avoids a
	// hand-rolled channel pump and the back-pressure that came with it.
	ag.SetEventHandler(func(e agent.Event) { p.Send(agentEventMsg{ev: e}) })
	if opts.WorkflowEvents != nil {
		go func() {
			for ev := range opts.WorkflowEvents {
				p.Send(workflowEventMsg{ev: ev})
			}
		}()
	}
	ag.SetApprover(func(ctx context.Context, req agent.ApprovalRequest) (bool, error) {
		reply := make(chan bool, 1)
		p.Send(approvalRequestMsg{req: req, reply: reply})
		select {
		case ok := <-reply:
			return ok, nil
		case <-ctx.Done():
			return false, ctx.Err()
		}
	})
	_, err = p.Run()
	if err != nil {
		logx.Debug("tui exit", "error", err.Error())
	} else {
		logx.Debug("tui exit", "error", "")
	}
	return err
}

func programOptions(opts Options) []tea.ProgramOption {
	var options []tea.ProgramOption
	// Let Bubble Tea resolve the controlling terminal when the process stdin is
	// redirected. Explicit input is reserved for genuinely injected readers.
	input, isFile := opts.Input.(*os.File)
	if opts.Input != nil && (!isFile || input != os.Stdin) {
		options = append(options, tea.WithInput(opts.Input))
	}
	if opts.Output != nil {
		options = append(options, tea.WithOutput(opts.Output))
	}
	return options
}

type sendResultMsg struct {
	err           error
	saveErr       error
	saveAttempted bool
}
type persistenceRetryResultMsg struct{ err error }
type agentEventMsg struct{ ev agent.Event }
type workflowEventMsg struct{ ev workflow.Event }
type branchMsg struct{ branch string }
type approvalRequestMsg struct {
	req   agent.ApprovalRequest
	reply chan bool
}

type approvalState struct {
	req      agent.ApprovalRequest
	reply    chan bool
	selected rune
}

type turnStats struct {
	tools    int
	errors   int
	workflow bool
	direct   bool
	// label names the slash-invoked skill driving this turn, if any.
	label string
}

type queuedTurn struct {
	displayText string
	agentText   string
	images      []string
}
