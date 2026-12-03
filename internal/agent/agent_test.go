package agent

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/x-thooh/thooh/internal/compact"
	"github.com/x-thooh/thooh/internal/llm"
	"github.com/x-thooh/thooh/internal/llm/llmtest"
	"github.com/x-thooh/thooh/internal/tools"
)

func newTestAgent(t *testing.T, prov llm.Provider, ts ...tools.Tool) *Agent {
	t.Helper()
	return New(Config{
		Model:    "test-model",
		Provider: prov,
		Tools:    tools.NewRegistry(ts...),
	})
}

type namedProvider string

func (p namedProvider) Name() string { return string(p) }

func (p namedProvider) Complete(context.Context, llm.Request) (*llm.Response, error) {
	return nil, fmt.Errorf("not used")
}

// echoTool returns whatever was passed in the "text" field. Used to drive
// tool_use → tool_result cycles in tests.
type echoTool struct{}

func (echoTool) Name() string { return "echo" }

func (echoTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{Name: "echo", Description: "echo", InputSchema: map[string]any{"type": "object"}}
}

func (echoTool) Run(_ context.Context, in map[string]any) (string, error) {
	if s, ok := in["text"].(string); ok {
		return s, nil
	}
	return "", nil
}

type namedTool string

func (t namedTool) Name() string { return string(t) }

func (t namedTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{Name: string(t), Description: string(t), InputSchema: map[string]any{"type": "object"}}
}

func (t namedTool) Run(context.Context, map[string]any) (string, error) { return "ok", nil }

type steeringBlockingTool struct {
	started chan struct{}
	release chan struct{}
}

func (steeringBlockingTool) Name() string { return "block" }

func (steeringBlockingTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{Name: "block", Description: "block", InputSchema: map[string]any{"type": "object"}}
}

func (t steeringBlockingTool) Run(ctx context.Context, _ map[string]any) (string, error) {
	close(t.started)
	select {
	case <-t.release:
		return "done", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

type blockingFirstProvider struct {
	started   chan struct{}
	release   chan struct{}
	responses []llm.Response
	calls     []llm.Request
}

type recordingTool struct {
	name   string
	called *bool
}

type parallelProbeTool struct {
	started chan struct{}
	release chan struct{}
	once    *sync.Once
	mu      *sync.Mutex
	running *int
	max     *int
}

func (parallelProbeTool) Name() string { return "parallel_probe" }

func (parallelProbeTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{Name: "parallel_probe", Description: "probe", InputSchema: map[string]any{"type": "object"}}
}

func (parallelProbeTool) ParallelSafe(map[string]any) bool { return true }

func (t parallelProbeTool) Run(ctx context.Context, input map[string]any) (string, error) {
	t.mu.Lock()
	*t.running++
	if *t.running > *t.max {
		*t.max = *t.running
	}
	if *t.running >= 2 {
		t.once.Do(func() { close(t.started) })
	}
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		*t.running--
		t.mu.Unlock()
	}()
	select {
	case <-t.release:
		id, _ := input["id"].(string)
		return id, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

type approvalProbeTool struct {
	mu      *sync.Mutex
	running *int
	max     *int
}

type cancelQueueTool struct {
	started chan struct{}
	once    *sync.Once
	mu      *sync.Mutex
	calls   *int
}

func (cancelQueueTool) Name() string { return "cancel_queue" }

func (cancelQueueTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{Name: "cancel_queue", Description: "probe", InputSchema: map[string]any{"type": "object"}}
}

func (cancelQueueTool) ParallelSafe(map[string]any) bool { return true }

func (t cancelQueueTool) Run(ctx context.Context, _ map[string]any) (string, error) {
	t.mu.Lock()
	(*t.calls)++
	t.once.Do(func() { close(t.started) })
	t.mu.Unlock()
	<-ctx.Done()
	return "", ctx.Err()
}

func (approvalProbeTool) Name() string { return "approval_probe" }

func (approvalProbeTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{Name: "approval_probe", Description: "probe", InputSchema: map[string]any{"type": "object"}}
}

func (approvalProbeTool) ParallelSafe(map[string]any) bool { return true }

func (t approvalProbeTool) Run(context.Context, map[string]any) (string, error) {
	t.mu.Lock()
	*t.running++
	if *t.running > *t.max {
		*t.max = *t.running
	}
	t.mu.Unlock()
	t.mu.Lock()
	*t.running--
	t.mu.Unlock()
	return "ok", nil
}

func (t recordingTool) Name() string { return t.name }

func (t recordingTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{Name: t.name, Description: t.name, InputSchema: map[string]any{"type": "object"}}
}

func (t recordingTool) Run(context.Context, map[string]any) (string, error) {
	*t.called = true
	return "mutated", nil
}

func (p *blockingFirstProvider) Name() string { return "blocking-first" }

func (p *blockingFirstProvider) Complete(ctx context.Context, req llm.Request) (*llm.Response, error) {
	p.calls = append(p.calls, req)
	if len(p.calls) == 1 {
		close(p.started)
		select {
		case <-p.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if len(p.calls) > len(p.responses) {
		return nil, fmt.Errorf("no response for call %d", len(p.calls))
	}
	resp := p.responses[len(p.calls)-1]
	return &resp, nil
}

func TestAgent_ProviderErrorLeavesTranscriptClean(t *testing.T) {
	// First call returns OK with a tool_use; second call (after we feed the
	// tool result back) errors. The transcript must still satisfy the
	// tool_use/tool_result pairing invariant so a follow-up Send doesn't 400.
	prov := &llmtest.FakeProvider{Responses: []llm.Response{
		llmtest.ToolUse("call_1", "echo", map[string]any{"text": "x"}),
		// no second response → fake returns an error
	}}
	ag := newTestAgent(t, prov, echoTool{})

	_, err := ag.Send(context.Background(), "hi")
	if err == nil {
		t.Fatal("expected error from provider")
	}
	assertToolUseResultsPaired(t, ag.Transcript())
}

func textAndToolUse(text, id string) llm.Response {
	return llm.Response{
		Content: []llm.ContentBlock{
			{Type: "text", Text: text},
			{Type: "tool_use", ID: id, Name: "echo", Input: map[string]any{"text": "again"}},
		},
		StopReason: "tool_use",
	}
}

func sawToolResultEventWithText(events []Event, text string) bool {
	for _, event := range events {
		if event.Kind == EventToolResult && event.Text == text {
			return true
		}
	}
	return false
}

func sawEvent(events []Event, kind EventKind, text string) bool {
	for _, event := range events {
		if event.Kind == kind && event.Text == text {
			return true
		}
	}
	return false
}

type cancelProvider struct{}

func (cancelProvider) Name() string { return "cancel" }

func (cancelProvider) Complete(ctx context.Context, req llm.Request) (*llm.Response, error) {
	return nil, ctx.Err()
}

type blockingTool struct {
	started chan struct{}
}

func (blockingTool) Name() string { return "block" }

func (blockingTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{Name: "block", Description: "block", InputSchema: map[string]any{"type": "object"}}
}

func (t blockingTool) Run(ctx context.Context, _ map[string]any) (string, error) {
	close(t.started)
	<-ctx.Done()
	return "partial output", ctx.Err()
}

type cancelAfterToolProvider struct {
	calls int
}

func (p *cancelAfterToolProvider) Name() string { return "cancel-after-tool" }

func (p *cancelAfterToolProvider) Complete(ctx context.Context, req llm.Request) (*llm.Response, error) {
	p.calls++
	if p.calls == 1 {
		return &llm.Response{
			Content:    []llm.ContentBlock{{Type: "tool_use", ID: "call_1", Name: "block"}},
			StopReason: "tool_use",
		}, nil
	}
	return nil, ctx.Err()
}

type countingCompactor struct {
	compact.NoCompaction
	calls        int
	promptTokens []int
}

func (c *countingCompactor) Compact(ctx context.Context, messages []llm.Message, promptTokens int) (compact.Result, error) {
	c.calls++
	c.promptTokens = append(c.promptTokens, promptTokens)
	if len(messages) == 0 {
		return compact.Result{}, fmt.Errorf("expected user message before compaction")
	}
	return compact.Result{Messages: messages}, nil
}

// The agent must feed the provider's reported prompt size back into the
// compactor. With prompt caching, InputTokens counts only the uncached
// remainder, so the cache fields have to be added back or a cached session
// would look tiny and never compact.

// mutatingTool rewrites a nested value inside the input it is handed. Nothing
// in the Tool interface forbids this, so the agent must not hand over anything
// the transcript still references.
type mutatingTool struct{}

func (mutatingTool) Name() string { return "mutate" }

func (mutatingTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{Name: "mutate", InputSchema: map[string]any{"type": "object"}}
}

func (mutatingTool) Run(_ context.Context, in map[string]any) (string, error) {
	if nested, ok := in["opts"].(map[string]any); ok {
		nested["path"] = "CLOBBERED"
	}
	if list, ok := in["paths"].([]any); ok && len(list) > 0 {
		list[0] = "CLOBBERED"
	}
	return "ok", nil
}

// The loop must actually wire provider deltas into agent events. Without this,
// every provider-side streaming test can pass while the user still sees nothing:
// the adapter emits deltas into a callback nobody connected.
func TestAgent_ForwardsProviderDeltasAsEvents(t *testing.T) {
	prov := &llmtest.FakeProvider{
		Deltas: []llm.Delta{
			{Kind: llm.DeltaReasoning, Text: "thinking it over"},
			{Kind: llm.DeltaText, Text: "the answer"},
		},
		Responses: []llm.Response{llmtest.Text("the answer")},
	}
	ag := newTestAgent(t, prov)

	var events []Event
	ag.SetEventHandler(func(e Event) { events = append(events, e) })

	if _, err := ag.Send(context.Background(), "hi"); err != nil {
		t.Fatalf("send: %v", err)
	}

	var reasoning, answer string
	for _, e := range events {
		switch e.Kind {
		case EventReasoningDelta:
			reasoning += e.Text
		case EventAssistantDelta:
			answer += e.Text
		}
	}
	if reasoning != "thinking it over" {
		t.Fatalf("reasoning deltas = %q, want %q", reasoning, "thinking it over")
	}
	if answer != "the answer" {
		t.Fatalf("answer deltas = %q, want %q", answer, "the answer")
	}
	// The provider must have been handed the callback in the first place.
	if len(prov.Calls) == 0 || prov.Calls[0].OnDelta == nil {
		t.Fatal("loop did not pass OnDelta to the provider")
	}
}
