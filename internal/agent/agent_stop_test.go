package agent

import (
	"context"
	"errors"
	"testing"

	"github.com/owainlewis/neo/internal/llm"
	"github.com/owainlewis/neo/internal/llm/llmtest"
	"github.com/owainlewis/neo/internal/tools"
)

func TestAgent_MaxTurnsReturnsSentinelWithPartialText(t *testing.T) {
	prov := &llmtest.FakeProvider{Responses: []llm.Response{
		textAndToolUse("first partial", "call_1"),
		textAndToolUse("second partial", "call_2"),
	}}
	var events []Event
	ag := New(Config{
		Model:    "test-model",
		Provider: prov,
		Tools:    tools.NewRegistry(echoTool{}),
		MaxTurns: 2,
		OnEvent: func(e Event) {
			events = append(events, e)
		},
	})

	out, err := ag.Send(context.Background(), "hi")
	if !errors.Is(err, ErrMaxTurns) {
		t.Fatalf("expected ErrMaxTurns, got %v", err)
	}
	if out != "first partial\nsecond partial" {
		t.Fatalf("expected accumulated partial text, got %q", out)
	}
	if got := len(prov.Calls); got != 2 {
		t.Fatalf("provider calls = %d, want 2", got)
	}
	if !sawMaxTurnsEvent(events, 2) {
		t.Fatalf("missing max-turns event in %#v", events)
	}
	for _, text := range []string{"first partial", "second partial"} {
		if !sawEvent(events, EventAssistantCommentary, text) {
			t.Fatalf("missing commentary event for %q in %#v", text, events)
		}
	}
	assertToolUseResultsPaired(t, ag.Transcript())
}

func TestAgent_MaxOutputTokensEndsTurnWithPartialText(t *testing.T) {
	prov := &llmtest.FakeProvider{Responses: []llm.Response{{
		Content:    []llm.ContentBlock{{Type: "text", Text: "truncated answer"}},
		StopReason: "max_tokens",
	}}}
	var events []Event
	ag := New(Config{
		Model:    "test-model",
		Provider: prov,
		OnEvent: func(e Event) {
			events = append(events, e)
		},
	})

	out, err := ag.Send(context.Background(), "hi")
	if !errors.Is(err, ErrMaxOutputTokens) {
		t.Fatalf("expected ErrMaxOutputTokens, got %v", err)
	}
	if out != "truncated answer" {
		t.Fatalf("expected partial text, got %q", out)
	}
	// The loop must not silently re-call the provider on a max_tokens stop.
	if got := len(prov.Calls); got != 1 {
		t.Fatalf("provider calls = %d, want 1", got)
	}
	sawErr := false
	for _, e := range events {
		if e.Kind == EventError && errors.Is(e.Err, ErrMaxOutputTokens) {
			sawErr = true
		}
	}
	if !sawErr {
		t.Fatalf("missing max-output-tokens error event in %#v", events)
	}
}

func TestAgent_RefusalEndsTurnAfterOneProviderCall(t *testing.T) {
	toolCalled := false
	prov := &llmtest.FakeProvider{Responses: []llm.Response{
		{
			Content: []llm.ContentBlock{
				{Type: "text", Text: "I cannot help with that request."},
				{Type: "tool_use", ID: "call_1", Name: "mutate", Input: map[string]any{}},
			},
			StopReason: "refusal",
		},
		llmtest.Text("Follow-up response."),
	}}
	ag := newTestAgent(t, prov, recordingTool{name: "mutate", called: &toolCalled})

	out, err := ag.Send(context.Background(), "hi")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "I cannot help with that request." {
		t.Fatalf("refusal text = %q", out)
	}
	if got := len(prov.Calls); got != 1 {
		t.Fatalf("provider calls = %d, want 1", got)
	}
	if toolCalled {
		t.Fatal("tool from refusal response was executed")
	}
	transcript := ag.Transcript()
	assertToolUseResultsPaired(t, transcript)
	if got := transcript[len(transcript)-1].Content[0].Text; got != out {
		t.Fatalf("transcript refusal = %q, want %q", got, out)
	}

	followUp, err := ag.Send(context.Background(), "safe follow-up")
	if err != nil {
		t.Fatalf("follow-up send: %v", err)
	}
	if followUp != "Follow-up response." {
		t.Fatalf("follow-up response = %q", followUp)
	}
	assertToolUseResultsPaired(t, ag.Transcript())
}

func TestAgent_RefusalAppliesAcceptedSteering(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	prov := &blockingFirstProvider{
		started: started,
		release: release,
		responses: []llm.Response{
			{
				Content:    []llm.ContentBlock{{Type: "text", Text: "I cannot help with that request."}},
				StopReason: "refusal",
			},
			llmtest.Text("Revised answer."),
		},
	}
	ag := newTestAgent(t, prov)
	done := make(chan error, 1)
	go func() {
		_, err := ag.Send(context.Background(), "start")
		done <- err
	}()

	<-started
	if !ag.Steer("answer a safe version instead") {
		t.Fatal("active refusal turn rejected steering")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("send: %v", err)
	}

	if got := len(prov.calls); got != 2 {
		t.Fatalf("provider calls = %d, want 2", got)
	}
	messages := prov.calls[1].Messages
	last := messages[len(messages)-1]
	if last.Role != llm.RoleUser || len(last.Content) != 1 || last.Content[0].Text != "answer a safe version instead" {
		t.Fatalf("last continuation message = %#v", last)
	}
	assertToolUseResultsPaired(t, ag.Transcript())
	if ag.Steer("too late") {
		t.Fatal("completed turn accepted steering")
	}
}

func TestAgent_PauseTurnContinuesWithAssistantResponse(t *testing.T) {
	prov := &llmtest.FakeProvider{Responses: []llm.Response{
		{
			Content:    []llm.ContentBlock{{Type: "text", Text: "Still working."}},
			StopReason: "pause_turn",
		},
		llmtest.Text("Done."),
	}}
	ag := newTestAgent(t, prov)

	out, err := ag.Send(context.Background(), "hi")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "Still working.\nDone." {
		t.Fatalf("response text = %q", out)
	}
	if got := len(prov.Calls); got != 2 {
		t.Fatalf("provider calls = %d, want 2", got)
	}
	messages := prov.Calls[1].Messages
	if len(messages) != 2 || messages[1].Role != llm.RoleAssistant || messages[1].Content[0].Text != "Still working." {
		t.Fatalf("continuation messages = %#v", messages)
	}
}

func TestAgent_UnexpectedStopReasonFailsWithoutRepeating(t *testing.T) {
	toolCalled := false
	prov := &llmtest.FakeProvider{Responses: []llm.Response{
		{
			Content: []llm.ContentBlock{
				{Type: "text", Text: "Partial response."},
				{Type: "tool_use", ID: "call_1", Name: "mutate", Input: map[string]any{}},
			},
			StopReason: "new_provider_reason",
		},
		llmtest.Text("Follow-up response."),
	}}
	ag := newTestAgent(t, prov, recordingTool{name: "mutate", called: &toolCalled})

	out, err := ag.Send(context.Background(), "hi")
	if !errors.Is(err, ErrUnexpectedStopReason) {
		t.Fatalf("error = %v, want ErrUnexpectedStopReason", err)
	}
	if out != "Partial response." {
		t.Fatalf("partial response = %q", out)
	}
	if got := len(prov.Calls); got != 1 {
		t.Fatalf("provider calls = %d, want 1", got)
	}
	if toolCalled {
		t.Fatal("tool from response with unknown stop reason was executed")
	}
	assertToolUseResultsPaired(t, ag.Transcript())

	followUp, followUpErr := ag.Send(context.Background(), "safe follow-up")
	if followUpErr != nil {
		t.Fatalf("follow-up send: %v", followUpErr)
	}
	if followUp != "Follow-up response." {
		t.Fatalf("follow-up response = %q", followUp)
	}
	assertToolUseResultsPaired(t, ag.Transcript())
}

func TestAgent_ContextWindowExceededReturnsPartialText(t *testing.T) {
	toolCalled := false
	prov := &llmtest.FakeProvider{Responses: []llm.Response{{
		Content: []llm.ContentBlock{
			{Type: "text", Text: "Partial response."},
			{Type: "tool_use", ID: "call_1", Name: "mutate", Input: map[string]any{}},
		},
		StopReason: "model_context_window_exceeded",
	}}}
	ag := newTestAgent(t, prov, recordingTool{name: "mutate", called: &toolCalled})

	out, err := ag.Send(context.Background(), "hi")
	if !errors.Is(err, ErrContextWindowExceeded) {
		t.Fatalf("error = %v, want ErrContextWindowExceeded", err)
	}
	if out != "Partial response." {
		t.Fatalf("partial response = %q", out)
	}
	if got := len(prov.Calls); got != 1 {
		t.Fatalf("provider calls = %d, want 1", got)
	}
	if toolCalled {
		t.Fatal("tool from context-limit response was executed")
	}
	assertToolUseResultsPaired(t, ag.Transcript())
}

func TestAgent_MaxTokensWithToolCallsStillRunsTools(t *testing.T) {
	prov := &llmtest.FakeProvider{Responses: []llm.Response{
		{
			Content:    []llm.ContentBlock{{Type: "tool_use", ID: "call_1", Name: "echo", Input: map[string]any{"text": "pong"}}},
			StopReason: "max_tokens",
		},
		llmtest.Text("done"),
	}}
	ag := newTestAgent(t, prov, echoTool{})

	out, err := ag.Send(context.Background(), "ping")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "done" {
		t.Fatalf("expected 'done', got %q", out)
	}
	assertToolUseResultsPaired(t, ag.Transcript())
}

func sawMaxTurnsEvent(events []Event, limit int) bool {
	for _, event := range events {
		if event.Kind == EventMaxTurnsReached && event.MaxTurns == limit && errors.Is(event.Err, ErrMaxTurns) {
			return true
		}
	}
	return false
}

// A provider reporting tool_use with no tool call has nothing to execute and
// nothing to reply with, so the next request would be identical. It must fail
// after one call rather than spin to MaxTurns.
func TestToolUseStopWithoutToolCallFailsAfterOneCall(t *testing.T) {
	provider := &llmtest.FakeProvider{Responses: []llm.Response{
		{
			Content:    []llm.ContentBlock{{Type: "text", Text: "I'll read that file."}},
			StopReason: "tool_use",
		},
		llmtest.Text("should never be reached"),
	}}
	ag := New(Config{Model: "m", Provider: provider, MaxTurns: 20})

	out, err := ag.Send(context.Background(), "read main.go")

	if !errors.Is(err, ErrMissingToolCall) {
		t.Fatalf("err = %v, want ErrMissingToolCall", err)
	}
	if len(provider.Calls) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(provider.Calls))
	}
	if out != "I'll read that file." {
		t.Fatalf("partial text = %q, want it preserved", out)
	}
	transcript := ag.Transcript()
	last := transcript[len(transcript)-1]
	if last.Role != llm.RoleAssistant || last.Content[0].Text != "I'll read that file." {
		t.Fatalf("partial text should stay in the transcript: %+v", last)
	}
}

// The guard must not fire when the response does carry a tool call.

// The guard must not fire when the response does carry a tool call.
func TestToolUseStopWithToolCallStillRuns(t *testing.T) {
	provider := &llmtest.FakeProvider{Responses: []llm.Response{
		llmtest.ToolUse("t1", "echo", map[string]any{}),
		llmtest.Text("done"),
	}}
	ag := New(Config{
		Model:    "m",
		Provider: provider,
		Tools:    tools.NewRegistry(echoTool{}),
	})

	if _, err := ag.Send(context.Background(), "go"); err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if len(provider.Calls) != 2 {
		t.Fatalf("provider calls = %d, want 2", len(provider.Calls))
	}
}
