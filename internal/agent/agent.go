package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/x-thooh/thooh/internal/compact"
	"github.com/x-thooh/thooh/internal/llm"
	"github.com/x-thooh/thooh/internal/logx"
	"github.com/x-thooh/thooh/internal/tools"
)

// EventKind names the kind of progress event the loop emits.
type EventKind string

const (
	EventAssistantText       EventKind = "assistant_text"
	EventAssistantCommentary EventKind = "assistant_commentary"
	EventParallelStart       EventKind = "parallel_start"
	EventToolCall            EventKind = "tool_call"
	EventToolResult          EventKind = "tool_result"
	EventSteeringApplied     EventKind = "steering_applied"
	EventDone                EventKind = "done"
	EventError               EventKind = "error"
	EventMaxTurnsReached     EventKind = "max_turns_reached"
	// EventAssistantDelta and EventReasoningDelta carry streamed text as it
	// arrives: progress only. The block a consumer keeps is still the one it
	// builds from EventAssistantText/EventAssistantCommentary, so ignoring
	// deltas loses live feedback and nothing else.
	EventAssistantDelta EventKind = "assistant_delta"
	EventReasoningDelta EventKind = "reasoning_delta"
	// EventStreamReset tells the consumer to discard the deltas it has shown
	// for this turn: a retried request restreams from the beginning.
	EventStreamReset EventKind = "stream_reset"
)

var ErrMaxTurns = errors.New("max turns reached")

// ErrUnexpectedStopReason is returned when a provider reports a stop reason
// the agent does not know how to handle safely. Failing the turn prevents an
// unrecognized response from silently re-calling the provider until MaxTurns.
var ErrUnexpectedStopReason = errors.New("unexpected provider stop reason")

// ErrContextWindowExceeded is returned when the provider stops generation
// because the model's context window is full. The partial response remains
// available to the caller and in the transcript.
var ErrContextWindowExceeded = errors.New("response truncated: model context window exceeded")

// ErrMaxOutputTokens is returned when the model stops because it hit its
// output-token limit with no tool calls to continue on. Ending the turn (with
// the partial text) beats silently re-calling the provider until MaxTurns.
var ErrMaxOutputTokens = errors.New("response truncated: model hit its max output tokens limit")

// ErrMissingToolCall is returned when a provider reports that it stopped to
// call a tool but sends no tool call. There is nothing to run and nothing to
// reply with, so the loop would otherwise re-ask the provider until MaxTurns.
var ErrMissingToolCall = errors.New("provider stopped for a tool call but sent none")

// Event is one progress update emitted during a turn.
type Event struct {
	Kind      EventKind
	Text      string
	Name      string
	Args      map[string]any
	ToolUseID string
	GroupID   string
	GroupSize int
	GroupPos  int
	Calls     []ToolCallRef
	MaxTurns  int
	IsError   bool // set on EventToolResult when the tool returned an error
	Err       error
}

// ToolCallRef is the ordered, immutable summary announced before a parallel
// group starts. IDs are provider tool-use IDs and are opaque to consumers.
type ToolCallRef struct {
	ID   string
	Name string
	Args map[string]any
}

// ApprovalRequest asks the approver whether a tool call may run.
type ApprovalRequest struct {
	ToolName string
	Args     map[string]any
}

// Config assembles everything the loop needs: provider, tools, prompts, and limits.
type Config struct {
	Model string
	// System is the flattened system prompt. SystemBlocks, when set, carries the
	// same prompt as ordered segments so the provider can place cache breakpoints;
	// the loop passes both so providers can use whichever they support.
	System           string
	SystemBlocks     []llm.SystemBlock
	Provider         llm.Provider
	Tools            *tools.Registry
	Compactor        compact.Compactor
	RequiresApproval func(string, map[string]any) bool
	Approve          func(context.Context, ApprovalRequest) (bool, error)
	MaxTurns         int
	MaxParallelTools int
	OnEvent          func(Event)
	Messages         []llm.Message
	Usage            llm.Usage
}

// Agent runs the provider/tool loop and owns the conversation transcript.
type Agent struct {
	cfg      Config
	messages []llm.Message
	usage    llm.Usage
	// promptTokens is the full prompt size the provider reported for the last
	// request, used to decide when to compact.
	promptTokens int

	backendMu sync.RWMutex

	steerMu      sync.Mutex
	steerActive  bool
	steerPending []string

	groupSeq uint64
}

// DefaultMaxTurns is a high safety fuse for runaway tool loops, not a normal
// work budget. Coding tasks can legitimately need many model/tool cycles; the
// model should usually stop because it is done, not because Thooh reached this.
const DefaultMaxTurns = 500

const DefaultMaxParallelTools = 8

// New returns an agent with defaults filled in for any unset limits.
func New(cfg Config) *Agent {
	if cfg.MaxTurns == 0 {
		cfg.MaxTurns = DefaultMaxTurns
	}
	if cfg.MaxParallelTools <= 0 {
		cfg.MaxParallelTools = DefaultMaxParallelTools
	}
	if cfg.Tools == nil {
		cfg.Tools = tools.NewRegistry()
	}
	if cfg.Compactor == nil {
		cfg.Compactor = compact.NoCompaction{}
	}
	return &Agent{cfg: cfg, messages: cloneMessages(cfg.Messages), usage: cfg.Usage}
}

func (a *Agent) emit(e Event) {
	if a.cfg.OnEvent != nil {
		a.cfg.OnEvent(e)
	}
}

// SetEventHandler replaces the event callback. Useful when the consumer (e.g.
// a Bubble Tea program) isn't constructed until after the agent.
func (a *Agent) SetEventHandler(fn func(Event)) {
	a.cfg.OnEvent = fn
}

// SetApprover replaces the approval callback used before gated tool calls.
func (a *Agent) SetApprover(fn func(context.Context, ApprovalRequest) (bool, error)) {
	a.cfg.Approve = fn
}

// Transcript returns a copy of the conversation so callers cannot mutate it.
func (a *Agent) Transcript() []llm.Message { return cloneMessages(a.messages) }

// Model reports the model id currently in use.
func (a *Agent) Model() string {
	a.backendMu.RLock()
	defer a.backendMu.RUnlock()
	return a.cfg.Model
}

// Backend returns a consistent provider/model pair for display and session
// persistence.
func (a *Agent) Backend() (string, string) {
	a.backendMu.RLock()
	defer a.backendMu.RUnlock()
	return a.cfg.Provider.Name(), a.cfg.Model
}

// SetModel switches the model id, ignoring empty input.
func (a *Agent) SetModel(model string) {
	model = strings.TrimSpace(model)
	if model == "" {
		return
	}
	a.backendMu.Lock()
	a.cfg.Model = model
	a.backendMu.Unlock()
}

// SetBackend changes the provider, model, and compactor as one unit. Callers
// switch only between turns, but the lock also keeps diagnostic readers and
// race-enabled tests from observing a half-switched backend.
func (a *Agent) SetBackend(provider llm.Provider, model string, compactor compact.Compactor) error {
	model = strings.TrimSpace(model)
	if provider == nil {
		return fmt.Errorf("provider is required")
	}
	if model == "" {
		return fmt.Errorf("model is required")
	}
	if compactor == nil {
		compactor = compact.NoCompaction{}
	}
	a.backendMu.Lock()
	a.cfg.Provider = provider
	a.cfg.Model = model
	a.cfg.Compactor = compactor
	a.backendMu.Unlock()
	return nil
}

func (a *Agent) backend() (llm.Provider, string, compact.Compactor) {
	a.backendMu.RLock()
	defer a.backendMu.RUnlock()
	return a.cfg.Provider, a.cfg.Model, a.cfg.Compactor
}

// Clear drops the transcript and usage counters, starting a fresh conversation.
func (a *Agent) Clear() {
	a.messages = nil
	a.usage = llm.Usage{}
	a.promptTokens = 0
}

// Usage reports token accounting accumulated across the conversation.
func (a *Agent) Usage() llm.Usage {
	return a.usage
}

// RunTool runs a built-in tool directly through the same approval path used for
// model-requested tool calls. It emits the normal tool call/result events, but
// does not mutate the LLM transcript.
func (a *Agent) RunTool(ctx context.Context, name string, input map[string]any) (string, bool) {
	a.emit(Event{Kind: EventToolCall, Name: name, Args: cloneInput(input)})
	out, isErr := a.runTool(ctx, name, input)
	out = capToolResultContent(out)
	a.emit(Event{Kind: EventToolResult, Name: name, Text: out, IsError: isErr})
	return out, isErr
}

// Send runs one user turn with no image attachments.
func (a *Agent) Send(ctx context.Context, userText string) (string, error) {
	return a.SendWith(ctx, userText, nil)
}

// SendWith sends a user turn that may carry image attachments alongside the
// text. Images are placed before the text block, which is how vision models
// expect a "here's an image, now my question" message to be ordered. Paths
// that can't be read are skipped with an inline note rather than aborting the
// turn — attachments are best-effort.
func (a *Agent) SendWith(ctx context.Context, userText string, imagePaths []string) (string, error) {
	return a.SendWithDisplay(ctx, userText, "", imagePaths)
}

// SendWithDisplay sends promptText to the provider while preserving a shorter
// user-visible value for transcript replay, session titles, and local search.
// An empty displayText keeps the normal prompt text visible.
func (a *Agent) SendWithDisplay(ctx context.Context, promptText, displayText string, imagePaths []string) (string, error) {
	var content []llm.ContentBlock
	var skipped []string
	for _, p := range imagePaths {
		blk, err := imageBlock(p)
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("%s (%v)", p, err))
			continue
		}
		content = append(content, blk)
	}
	text := promptText
	if len(skipped) > 0 {
		text = strings.TrimSpace(text + "\n\n[could not attach: " + strings.Join(skipped, "; ") + "]")
	}
	if text != "" {
		content = append(content, llm.ContentBlock{Type: "text", Text: text})
	}
	if len(content) == 0 {
		return "", nil
	}
	a.beginSteering()
	defer a.endSteering()
	_, model, _ := a.backend()
	logx.Debug("agent turn queued",
		"model", model,
		"messages_before", len(a.messages),
		"images", len(imagePaths),
		"text", logx.SafeString(text, 240),
	)
	visibleText := strings.TrimSpace(displayText)
	if visibleText == strings.TrimSpace(promptText) {
		visibleText = ""
	}
	a.messages = append(a.messages, llm.Message{Role: llm.RoleUser, Content: content, DisplayText: visibleText})
	return a.run(ctx)
}

// Steer adds a user instruction to the active turn. The loop consumes it only
// after the current provider response and any requested tools have completed,
// preserving tool_use/tool_result pairing in the transcript.
func (a *Agent) Steer(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	if !a.steerActive {
		return false
	}
	a.steerPending = append(a.steerPending, text)
	return true
}

func (a *Agent) beginSteering() {
	a.steerMu.Lock()
	a.steerActive = true
	a.steerPending = nil
	a.steerMu.Unlock()
}

func (a *Agent) endSteering() {
	a.steerMu.Lock()
	a.steerActive = false
	a.steerPending = nil
	a.steerMu.Unlock()
}

// takeSteering drains pending instructions. When closeIfEmpty is true, an
// empty inbox is atomically closed so a late instruction cannot be accepted
// after the loop has decided to finish the turn.
func (a *Agent) takeSteering(closeIfEmpty bool) (pending []string, closed bool) {
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	if len(a.steerPending) == 0 {
		if closeIfEmpty {
			a.steerActive = false
			return nil, true
		}
		return nil, false
	}
	pending = append([]string(nil), a.steerPending...)
	a.steerPending = nil
	return pending, false
}
