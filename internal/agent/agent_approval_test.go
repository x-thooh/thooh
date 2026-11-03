package agent

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/owainlewis/neo/internal/llm"
	"github.com/owainlewis/neo/internal/llm/llmtest"
	"github.com/owainlewis/neo/internal/tools"
)

func requireApproval(string, map[string]any) bool {
	return true
}

func TestAgent_ApprovalTurnsParallelSafeCallsIntoSerialBarriers(t *testing.T) {
	var mu sync.Mutex
	running, maxRunning := 0, 0
	tool := approvalProbeTool{mu: &mu, running: &running, max: &maxRunning}
	prov := &llmtest.FakeProvider{Responses: []llm.Response{
		{Content: []llm.ContentBlock{
			{Type: "tool_use", ID: "call_a", Name: tool.Name()},
			{Type: "tool_use", ID: "call_b", Name: tool.Name()},
		}, StopReason: "tool_use"},
		llmtest.Text("done"),
	}}
	var events []Event
	ag := New(Config{
		Model: "test", Provider: prov, Tools: tools.NewRegistry(tool), RequiresApproval: requireApproval,
		Approve: func(context.Context, ApprovalRequest) (bool, error) { return true, nil },
		OnEvent: func(e Event) { events = append(events, e) },
	})
	if _, err := ag.Send(context.Background(), "inspect"); err != nil {
		t.Fatal(err)
	}
	if maxRunning != 1 {
		t.Fatalf("approval-requiring calls overlapped: max=%d", maxRunning)
	}
	for _, event := range events {
		if event.Kind == EventParallelStart {
			t.Fatalf("approval-requiring calls formed a parallel group: %#v", event)
		}
	}
}

func TestAgent_ApprovalAllowsTool(t *testing.T) {
	prov := &llmtest.FakeProvider{Responses: []llm.Response{
		llmtest.ToolUse("call_1", "echo", map[string]any{"text": "pong"}),
		llmtest.Text("done"),
	}}
	ag := New(Config{
		Model:            "test-model",
		Provider:         prov,
		Tools:            tools.NewRegistry(echoTool{}),
		RequiresApproval: requireApproval,
		Approve: func(context.Context, ApprovalRequest) (bool, error) {
			return true, nil
		},
	})
	out, err := ag.Send(context.Background(), "ping")
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if out != "done" {
		t.Fatalf("out = %q", out)
	}
	assertToolUseResultsPaired(t, ag.Transcript())
}

func TestAgent_ApprovalDenialBecomesToolError(t *testing.T) {
	called := false
	prov := &llmtest.FakeProvider{Responses: []llm.Response{
		llmtest.ToolUse("call_1", "echo", map[string]any{"text": "pong"}),
		llmtest.Text("done"),
	}}
	ag := New(Config{
		Model:            "test-model",
		Provider:         prov,
		Tools:            tools.NewRegistry(recordingTool{name: "echo", called: &called}),
		RequiresApproval: requireApproval,
		Approve: func(context.Context, ApprovalRequest) (bool, error) {
			return false, nil
		},
	})
	if _, err := ag.Send(context.Background(), "ping"); err != nil {
		t.Fatalf("send: %v", err)
	}
	msgs := ag.Transcript()
	result := msgs[2].Content[0]
	if !result.IsError || !strings.Contains(result.Content, "denied") {
		t.Fatalf("tool result = %+v, want denial error", result)
	}
	if called {
		t.Fatal("denied tool executed")
	}
}

func TestAgent_NonMatchingApprovalRunsWithoutPrompt(t *testing.T) {
	prov := &llmtest.FakeProvider{Responses: []llm.Response{
		llmtest.ToolUse("call_1", "echo", map[string]any{"text": "pong"}),
		llmtest.Text("done"),
	}}
	ag := New(Config{
		Model:    "test-model",
		Provider: prov,
		Tools:    tools.NewRegistry(echoTool{}),
		RequiresApproval: func(string, map[string]any) bool {
			return false
		},
		Approve: func(context.Context, ApprovalRequest) (bool, error) {
			t.Fatal("non-matching call requested approval")
			return false, nil
		},
	})
	if _, err := ag.Send(context.Background(), "ping"); err != nil {
		t.Fatalf("send: %v", err)
	}
	result := ag.Transcript()[2].Content[0]
	if result.IsError || result.Content != "pong" {
		t.Fatalf("tool result = %+v, want successful execution", result)
	}
}

func TestAgent_MissingApproverDeniesAskedTool(t *testing.T) {
	prov := &llmtest.FakeProvider{Responses: []llm.Response{
		llmtest.ToolUse("call_1", "echo", map[string]any{"text": "pong"}),
		llmtest.Text("done"),
	}}
	ag := New(Config{
		Model:            "test-model",
		Provider:         prov,
		Tools:            tools.NewRegistry(echoTool{}),
		RequiresApproval: requireApproval,
	})
	if _, err := ag.Send(context.Background(), "ping"); err != nil {
		t.Fatalf("send: %v", err)
	}
	msgs := ag.Transcript()
	result := msgs[2].Content[0]
	if !result.IsError || !strings.Contains(result.Content, "no approver") {
		t.Fatalf("tool result = %+v, want missing approver error", result)
	}
}

func TestAgent_RunToolUsesApprovalAndDoesNotMutateTranscript(t *testing.T) {
	var events []Event
	approvals := 0
	ag := New(Config{
		Model:            "test-model",
		Provider:         &llmtest.FakeProvider{},
		Tools:            tools.NewRegistry(namedTool("bash")),
		RequiresApproval: requireApproval,
		Approve: func(context.Context, ApprovalRequest) (bool, error) {
			approvals++
			return true, nil
		},
		OnEvent: func(e Event) {
			events = append(events, e)
		},
	})

	out, isErr := ag.RunTool(context.Background(), "bash", map[string]any{"command": "date"})
	if isErr {
		t.Fatalf("RunTool returned error output: %q", out)
	}
	if out != "ok" {
		t.Fatalf("RunTool output = %q, want ok", out)
	}
	if approvals != 1 {
		t.Fatalf("approvals = %d, want 1", approvals)
	}
	if got := len(ag.Transcript()); got != 0 {
		t.Fatalf("RunTool mutated transcript with %d messages", got)
	}
	if len(events) != 2 || events[0].Kind != EventToolCall || events[1].Kind != EventToolResult {
		t.Fatalf("events = %#v, want tool call then result", events)
	}
}

func TestAgent_RunToolCapsReturnedOutput(t *testing.T) {
	ag := New(Config{
		Model:    "test-model",
		Provider: &llmtest.FakeProvider{},
		Tools:    tools.NewRegistry(echoTool{}),
	})

	out, isErr := ag.RunTool(context.Background(), "echo", map[string]any{"text": strings.Repeat("x", maxToolResultContentBytes+1)})
	if isErr {
		t.Fatalf("RunTool returned error output: %q", out)
	}
	if len(out) > maxToolResultContentBytes {
		t.Fatalf("RunTool output stored %d bytes, want at most %d", len(out), maxToolResultContentBytes)
	}
	assertTruncationMarker(t, out, maxToolResultContentBytes+1, 1)
}
