package agent

import (
	"context"
	"testing"

	"github.com/owainlewis/neo/internal/llm"
	"github.com/owainlewis/neo/internal/llm/llmtest"
)

func TestAgent_TextOnlyTurnReturnsText(t *testing.T) {
	prov := &llmtest.FakeProvider{Responses: []llm.Response{llmtest.Text("hello world")}}
	ag := newTestAgent(t, prov)

	out, err := ag.Send(context.Background(), "hi")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "hello world" {
		t.Fatalf("expected 'hello world', got %q", out)
	}
	// One user message, one assistant message.
	if got := len(ag.Transcript()); got != 2 {
		t.Fatalf("expected 2 messages in transcript, got %d", got)
	}
}

func TestAgent_SendWithDisplayPreservesVisibleTextAndSendsExpandedPrompt(t *testing.T) {
	prov := &llmtest.FakeProvider{Responses: []llm.Response{llmtest.Text("done")}}
	ag := newTestAgent(t, prov)

	_, err := ag.SendWithDisplay(context.Background(), "[phase: review]\nInspect the diff.", "/review", nil)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if got := prov.Calls[0].Messages[0].Content[0].Text; got != "[phase: review]\nInspect the diff." {
		t.Fatalf("provider prompt = %q", got)
	}
	if got := ag.Transcript()[0].DisplayText; got != "/review" {
		t.Fatalf("display text = %q, want /review", got)
	}
}

// echoTool returns whatever was passed in the "text" field. Used to drive
// tool_use → tool_result cycles in tests.

func TestAgent_ToolUseFollowedByText(t *testing.T) {
	prov := &llmtest.FakeProvider{Responses: []llm.Response{
		llmtest.ToolUse("call_1", "echo", map[string]any{"text": "pong"}),
		llmtest.Text("done"),
	}}
	ag := newTestAgent(t, prov, echoTool{})

	out, err := ag.Send(context.Background(), "ping")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "done" {
		t.Fatalf("expected final text 'done', got %q", out)
	}

	// Transcript invariant: every assistant tool_use must be followed by a
	// user tool_result with a matching ToolUseID.
	assertToolUseResultsPaired(t, ag.Transcript())
}
