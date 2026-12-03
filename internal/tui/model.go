package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/glamour/v2"
	"charm.land/lipgloss/v2"

	"github.com/x-thooh/thooh/internal/agent"
	"github.com/x-thooh/thooh/internal/logx"
	"github.com/x-thooh/thooh/internal/skills"
)

type model struct {
	ctx         context.Context
	ag          *agent.Agent
	modelTag    string
	providerTag string

	cwd    string
	branch string

	width, height int

	viewport viewport.Model
	input    textarea.Model
	spin     spinner.Model
	picker   commandPicker
	files    filePicker
	models   modelBrowser

	// lastInputHeight is the textarea height the current layout was computed
	// for. When the textarea grows/shrinks (DynamicHeight), this lets us
	// detect the change and re-layout the viewport around it.
	lastInputHeight int

	blocks []block
	md     *glamour.TermRenderer
	// mdWidth is the wrap width m.md was built for, so layout only rebuilds
	// the renderer (style parse plus chroma setup) when the width changes.
	mdWidth int
	// rendered caches each block's output at renderedWidth, index-aligned with
	// blocks. Rendering a block means a glamour pass for markdown, so redoing
	// the whole transcript on every event made each event cost O(transcript).
	// Entries are dropped when the width changes, when blocks are reset, and
	// from the first mutated index onward; pointer blocks that mutate in place
	// are never cached.
	rendered      []string
	renderedWidth int

	busy      bool
	busySince time.Time
	spinning  bool // a spinner tick is scheduled
	// inflight holds the tool calls the agent has started and not yet
	// finished, keyed by tool-use ID. Serial calls hold one entry; a parallel
	// group holds several. The status line reads it; receipts are appended
	// as each result arrives.
	inflight map[string]*toolCallBlock
	// workflow is the checklist block for the current turn, if the workflow
	// tool created one. It lives in the transcript like any other block and
	// is updated in place until the next turn starts.
	workflow       *workflowBlock
	// streamText and streamReasoning are the blocks the current request is
	// growing as text arrives. streamText is dropped when the response's own
	// text block arrives; streamReasoning is reused, because a reasoning
	// summary is shown nowhere else.
	streamText      *streamBlock
	streamReasoning *streamBlock
	turn           turnStats
	approval       *approvalState
	quitting       bool
	quitPending    bool
	persistenceErr error

	// cancel for the currently in-flight Send, if any.
	sendCancel      context.CancelFunc
	steer           func(string) bool
	pendingSteering []string
	queued          *queuedTurn
	// conversationGeneration tags the work started by the current turn. It
	// advances on every send and on /clear, so buffered workflow events from
	// an earlier turn are recognised as stale and ignored.
	conversationGeneration uint64

	// mdStyleName is the glamour style chosen at startup. We re-use it when
	// recreating the renderer on resize so we never re-probe the terminal
	// from inside raw mode (which leaks the OSC 11 reply into the textarea).
	mdStyleName string

	// skills drives $name expansion of the user's input and /name skill
	// invocations before a turn is sent. A slash-invoked skill also labels the
	// turn in the status line and receipt.
	skills []skills.Skill

	afterSend     func() error
	modelChoices  []ModelChoice
	modelSwitcher func(string) error
	verbose       bool
}

func newModel(ctx context.Context, ag *agent.Agent, modelTag, version, workingDir string, sk []skills.Skill, opts Options) (*model, error) {
	// Detect dark/light once, here, before Bubble Tea puts stdin in raw mode.
	// Glamour's WithAutoStyle issues an OSC 11 query each time; doing that
	// from inside Update (e.g. on resize) leaks the terminal's reply into the
	// textarea. We capture the chosen style and reuse it.
	styleName := "dark"
	input, inputOK := opts.Input.(*os.File)
	output, outputOK := opts.Output.(*os.File)
	if opts.Input == nil {
		input, inputOK = os.Stdin, true
	}
	if opts.Output == nil {
		output, outputOK = os.Stdout, true
	}
	if inputOK && outputOK && !lipgloss.HasDarkBackground(input, output) {
		styleName = "light"
	}
	md, err := glamour.NewTermRenderer(
		glamour.WithStandardStyle(styleName),
		glamour.WithWordWrap(0),
	)
	if err != nil {
		md = nil
	}

	ta := textarea.New()
	ta.Placeholder = defaultPlaceholder
	ta.Prompt = "› "
	ta.CharLimit = 0
	// Let the textarea grow and shrink to fit its content. DynamicHeight
	// accounts for soft-wrapped lines (a long unwrapped paragraph still
	// expands), which a manual LineCount() height never could. The box stays
	// between one row and inputMaxRows; past that it scrolls internally.
	ta.DynamicHeight = true
	ta.MinHeight = 1
	ta.MaxHeight = inputMaxRows
	ta.SetHeight(1)
	ta.ShowLineNumbers = false
	// Give the textarea the same solid background as its wrapping bar so the
	// composer reads as one continuous block (Codex-style), with no seams
	// between the textarea cells and the surrounding padding.
	taStyles := ta.Styles()
	for _, st := range []*textarea.StyleState{&taStyles.Focused, &taStyles.Blurred} {
		st.Base = st.Base.Background(colInputBg)
		st.Text = st.Text.Background(colInputBg)
		st.Prompt = st.Prompt.Background(colInputBg)
		st.Placeholder = st.Placeholder.Background(colInputBg)
		st.CursorLine = st.CursorLine.Background(colInputBg)
		st.EndOfBuffer = st.EndOfBuffer.Background(colInputBg)
	}
	ta.SetStyles(taStyles)
	ta.Focus()

	vp := viewport.New(viewport.WithWidth(80), viewport.WithHeight(20))
	vp.MouseWheelEnabled = true
	// Content is word-wrapped to the viewport width, so there is nothing to
	// scroll to horizontally. A horizontal trackpad swipe emits a wheel-right
	// (or shift+wheel) event that would otherwise slide the whole transcript.
	vp.SetHorizontalStep(0)

	sp := spinner.New()
	sp.Spinner = statusSpinner
	sp.Style = lipgloss.NewStyle().Foreground(colDotThinking)

	absCWD := workingDir
	if absCWD == "" {
		absCWD, _ = os.Getwd()
	}
	cwd := absCWD
	if home, err := os.UserHomeDir(); err == nil {
		if rel, err := filepath.Rel(home, cwd); err == nil && !strings.HasPrefix(rel, "..") {
			cwd = "~/" + rel
		}
	}

	branch := gitBranch()
	if version == "" {
		version = "dev"
	}
	providerTag := strings.TrimSpace(opts.Provider)
	m := &model{
		ctx:           ctx,
		ag:            ag,
		modelTag:      modelTag,
		providerTag:   providerTag,
		mdStyleName:   styleName,
		cwd:           cwd,
		branch:        branch,
		viewport:      vp,
		input:         ta,
		spin:          sp,
		files:         newFilePicker(absCWD),
		md:            md,
		skills:        sk,
		afterSend:     opts.AfterSend,
		modelChoices:  normalizeModelChoices(modelTag, opts.ModelChoices),
		modelSwitcher: opts.ModelSwitcher,
		verbose:       opts.Verbose,
		steer:         ag.Steer,
	}
	// Welcome banner shown once at the top of scrollback.
	m.blocks = append(m.blocks, splashBlock{
		version: version,
	})
	m.appendTranscript(ag.Transcript())
	return m, nil
}

// Init starts nothing: the spinner ticks only while a turn is running (see
// the end of Update), so an idle session does not wake up every second.
func (m *model) Init() tea.Cmd {
	return nil
}

// Update handles one message and returns the model and any follow-up commands.
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	wasBusy := m.busy

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.layout()
		m.refreshViewport()

	case tea.KeyMsg:
		if m.models.visible {
			return m.handleModelBrowserKey(msg)
		}
		if m.approval != nil {
			return m, m.handleApprovalKey(msg)
		}
		cmds = append(cmds, m.handleKey(msg))

	case tea.PasteMsg:
		if m.approval != nil {
			m.clearApprovalSelection()
			break
		}
		if m.models.visible || m.quitPending {
			break
		}
		cmds = append(cmds, m.updateInput(msg))

	case tea.MouseWheelMsg:
		m.clearApprovalSelection()
		// Some terminals and multiplexers report vertical trackpad gestures
		// with Shift set. The viewport interprets those as horizontal wheel
		// events, but Thooh intentionally disables horizontal transcript scrolling,
		// turning the gesture into a no-op. Vertical wheel buttons should always
		// move through transcript history regardless of that modifier.
		if msg.Button == tea.MouseWheelUp || msg.Button == tea.MouseWheelDown {
			msg.Mod &^= tea.ModShift
		}
		var cmd tea.Cmd
		m.viewport, cmd = m.viewport.Update(msg)
		cmds = append(cmds, cmd)

	case tea.MouseClickMsg, tea.MouseReleaseMsg, tea.MouseMotionMsg:
		m.clearApprovalSelection()

	case agentEventMsg:
		m.handleEvent(msg.ev)
		// Tie the dot's color to whether a tool is currently running.
		if len(m.inflight) > 0 {
			m.setDotColor(colDotTool)
		} else if m.busy {
			m.setDotColor(colDotThinking)
		}
		m.layout()

	case approvalRequestMsg:
		logx.Debug("tui approval requested", "tool", msg.req.ToolName)
		m.approval = &approvalState{req: msg.req, reply: msg.reply}
		m.appendBlock(approvalBlock{req: msg.req})
		m.layout()

	case sendResultMsg:
		m.finishStream()
		elapsed := time.Since(m.busySince)
		m.busy = false
		m.clearInflight()
		m.layout()
		if m.sendCancel != nil {
			m.sendCancel()
			m.sendCancel = nil
		}
		canceled := errors.Is(msg.err, context.Canceled)
		if canceled {
			m.appendBlock(noticeBlock{text: "turn canceled"})
		} else if errors.Is(msg.err, agent.ErrMaxTurns) {
			// EventMaxTurnsReached already appended a maxTurnsBlock
			// describing this turn; don't also emit a result summary.
		} else if msg.err != nil {
			m.appendBlock(errorBlock{err: msg.err})
		} else if summary, ok := m.resultSummary(msg.err, elapsed); ok {
			m.appendBlock(summary)
		}
		if msg.saveAttempted {
			m.recordPersistenceResult(msg.saveErr)
			if msg.saveErr != nil {
				m.appendBlock(errorBlock{err: fmt.Errorf("save session: %w", msg.saveErr)})
			}
		}
		cmds = append(cmds, refreshBranch())
		var recovered []string
		if msg.err != nil && len(m.pendingSteering) > 0 {
			recovered = append(recovered, m.pendingSteering...)
			m.appendBlock(noticeBlock{text: "unapplied steering returned to the composer"})
		}
		if (msg.err != nil || msg.saveErr != nil) && m.queued != nil {
			recovered = append(recovered, m.queued.displayText)
			m.queued = nil
			m.appendBlock(noticeBlock{text: "queued follow-up returned to the composer"})
		}
		if len(recovered) > 0 {
			m.restoreInput(recovered...)
		}
		m.pendingSteering = nil
		if m.quitPending {
			if m.persistenceErr != nil {
				m.quitPending = false
				m.appendBlock(noticeBlock{text: "quit canceled because the session was not saved; press ctrl+c to retry"})
				break
			}
			m.quitting = true
			return m, tea.Quit
		}
		if m.queued != nil { // a successful turn starts its single follow-up
			queued := m.queued
			m.queued = nil
			m.appendBlock(noticeBlock{text: "starting queued follow-up"})
			cmds = append(cmds, m.submitUserTurn(queued.displayText, queued.agentText, queued.images))
		}

	case persistenceRetryResultMsg:
		m.recordPersistenceResult(msg.err)
		if msg.err != nil {
			m.quitPending = false
			m.appendBlock(errorBlock{err: fmt.Errorf("save session: %w", msg.err)})
			m.appendBlock(noticeBlock{text: "quit canceled because the session was not saved; press ctrl+c to retry"})
			break
		}
		m.quitting = true
		return m, tea.Quit

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		if m.busy {
			cmds = append(cmds, cmd)
		} else {
			m.spinning = false
		}

	case workflowEventMsg:
		m.handleWorkflowEvent(msg.ev)

	case branchMsg:
		if strings.TrimSpace(msg.branch) != "" {
			m.branch = msg.branch
		}

	default:
		var cmd tea.Cmd
		m.viewport, cmd = m.viewport.Update(msg)
		cmds = append(cmds, cmd)
	}

	// The spinner drives elapsed-time displays, so it runs only while a turn
	// is active: it starts when a message makes the model busy and a tick
	// that arrives after the turn ends is not rescheduled.
	if m.busy && !wasBusy && !m.spinning {
		m.spinning = true
		cmds = append(cmds, m.spin.Tick)
	}
	return m, tea.Batch(cmds...)
}
