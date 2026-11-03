package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/owainlewis/neo/internal/llm"
	"github.com/owainlewis/neo/internal/llm/llmtest"
	"github.com/owainlewis/neo/internal/tools"
)

func TestAgent_CancellationPairsParallelAndUnstartedCalls(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	running, maxRunning := 0, 0
	probe := parallelProbeTool{started: started, release: release, once: &once, mu: &mu, running: &running, max: &maxRunning}
	mutated := false
	prov := &llmtest.FakeProvider{Responses: []llm.Response{{
		Content: []llm.ContentBlock{
			{Type: "tool_use", ID: "call_a", Name: probe.Name()},
			{Type: "tool_use", ID: "call_b", Name: probe.Name()},
			{Type: "tool_use", ID: "call_write", Name: "mutate"},
		},
		StopReason: "tool_use",
	}}}
	ag := newTestAgent(t, prov, probe, recordingTool{name: "mutate", called: &mutated})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := ag.Send(ctx, "start")
		done <- err
	}()
	<-started
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("send error = %v, want context canceled", err)
	}
	if mutated {
		t.Fatal("unstarted write ran after cancellation")
	}
	transcript := ag.Transcript()
	assertToolUseResultsPaired(t, transcript)
	results := transcript[2].Content
	if len(results) != 3 || results[2].ToolUseID != "call_write" || !results[2].IsError || !strings.Contains(results[2].Content, "canceled") {
		t.Fatalf("canceled results = %#v", results)
	}
}

func TestAgent_CancellationDoesNotStartCallsWaitingForParallelSlot(t *testing.T) {
	started := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	calls := 0
	tool := cancelQueueTool{started: started, once: &once, mu: &mu, calls: &calls}
	prov := &llmtest.FakeProvider{Responses: []llm.Response{{
		Content: []llm.ContentBlock{
			{Type: "tool_use", ID: "call_a", Name: tool.Name()},
			{Type: "tool_use", ID: "call_b", Name: tool.Name()},
		},
		StopReason: "tool_use",
	}}}
	ag := New(Config{Model: "test", Provider: prov, Tools: tools.NewRegistry(tool), MaxParallelTools: 1})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := ag.Send(ctx, "start")
		done <- err
	}()
	<-started
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("send error = %v, want context canceled", err)
	}
	mu.Lock()
	gotCalls := calls
	mu.Unlock()
	if gotCalls != 1 {
		t.Fatalf("tool Run calls = %d, want only active call", gotCalls)
	}
	assertToolUseResultsPaired(t, ag.Transcript())
}

func TestAgent_CancelledProviderReturnsContextCanceled(t *testing.T) {
	ag := newTestAgent(t, cancelProvider{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := ag.Send(ctx, "hi")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestAgent_CancelledToolCommitsRecoverableToolResult(t *testing.T) {
	started := make(chan struct{})
	prov := &cancelAfterToolProvider{}
	ag := newTestAgent(t, prov, blockingTool{started: started})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errc := make(chan error, 1)
	go func() {
		_, err := ag.Send(ctx, "run tool")
		errc <- err
	}()
	<-started
	cancel()
	err := <-errc
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	transcript := ag.Transcript()
	assertToolUseResultsPaired(t, transcript)
	if len(transcript) != 3 {
		t.Fatalf("transcript length = %d, want 3: %#v", len(transcript), transcript)
	}
	result := transcript[2].Content[0]
	if result.Type != "tool_result" || !result.IsError || !strings.Contains(result.Content, "context canceled") {
		t.Fatalf("tool result = %+v, want cancellation error", result)
	}
	if prov.calls != 1 {
		t.Fatalf("provider calls = %d, want no follow-up provider call after canceled tool result", prov.calls)
	}
}

func TestAgent_CancellationDoesNotPersistUnappliedSteering(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	prov := &llmtest.FakeProvider{Responses: []llm.Response{
		llmtest.ToolUse("call_1", "block", nil),
	}}
	applied := false
	ag := New(Config{
		Model:    "test-model",
		Provider: prov,
		Tools:    tools.NewRegistry(steeringBlockingTool{started: started, release: release}),
		OnEvent: func(e Event) {
			if e.Kind == EventSteeringApplied {
				applied = true
			}
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := ag.Send(ctx, "start")
		done <- err
	}()

	<-started
	if !ag.Steer("unapplied") {
		t.Fatal("active turn rejected steering")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("send error = %v, want context canceled", err)
	}
	if applied {
		t.Fatal("canceled steering emitted an applied event")
	}
	transcript := ag.Transcript()
	assertToolUseResultsPaired(t, transcript)
	if got := len(transcript[2].Content); got != 1 {
		t.Fatalf("canceled continuation has %d blocks, want only tool result: %#v", got, transcript[2].Content)
	}
	if transcript[2].Content[0].Type != "tool_result" {
		t.Fatalf("canceled continuation = %#v", transcript[2].Content)
	}
}
