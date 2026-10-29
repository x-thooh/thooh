package llmtest

import (
	"context"
	"strings"
	"testing"

	"github.com/owainlewis/neo/internal/llm"
)

func TestFakeProviderReturnsScriptedResponsesInOrder(t *testing.T) {
	f := &FakeProvider{Responses: []llm.Response{Text("first"), Text("second")}}
	ctx := context.Background()

	for i, want := range []string{"first", "second"} {
		resp, err := f.Complete(ctx, llm.Request{Model: "test"})
		if err != nil {
			t.Fatalf("call %d: %v", i+1, err)
		}
		if got := resp.Content[0].Text; got != want {
			t.Fatalf("call %d text = %q, want %q", i+1, got, want)
		}
	}
	if len(f.Calls) != 2 {
		t.Fatalf("recorded %d calls, want 2", len(f.Calls))
	}
	if f.Calls[0].Model != "test" {
		t.Fatalf("recorded model = %q, want test", f.Calls[0].Model)
	}
}

func TestFakeProviderFailsWhenScriptRunsOut(t *testing.T) {
	f := &FakeProvider{}
	_, err := f.Complete(context.Background(), llm.Request{})
	if err == nil {
		t.Fatal("expected an error when no response is scripted")
	}
	if !strings.Contains(err.Error(), "no scripted response") {
		t.Fatalf("error = %v, want it to name the exhausted script", err)
	}
}

func TestToolUseBuildsOneToolCall(t *testing.T) {
	resp := ToolUse("call_1", "read_file", map[string]any{"path": "a.go"})
	if resp.StopReason != "tool_use" {
		t.Fatalf("stop reason = %q, want tool_use", resp.StopReason)
	}
	if len(resp.Content) != 1 {
		t.Fatalf("content blocks = %d, want 1", len(resp.Content))
	}
	block := resp.Content[0]
	if block.Type != "tool_use" || block.ID != "call_1" || block.Name != "read_file" {
		t.Fatalf("block = %#v", block)
	}
	if block.Input["path"] != "a.go" {
		t.Fatalf("input = %#v", block.Input)
	}
}
