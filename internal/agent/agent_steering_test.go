package agent

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/owainlewis/neo/internal/llm"
	"github.com/owainlewis/neo/internal/llm/llmtest"
	"github.com/owainlewis/neo/internal/tools"
)

func TestAgent_SteeringIsAppliedAfterToolBoundary(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	prov := &llmtest.FakeProvider{Responses: []llm.Response{
		llmtest.ToolUse("call_1", "block", nil),
		llmtest.Text("redirected"),
	}}
	ag := newTestAgent(t, prov, steeringBlockingTool{started: started, release: release})
	done := make(chan error, 1)
	go func() {
		_, err := ag.Send(context.Background(), "start")
		done <- err
	}()

	<-started
	if !ag.Steer("inspect the fallback instead") {
		t.Fatal("active turn rejected steering")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("send: %v", err)
	}

	if got := len(prov.Calls); got != 2 {
		t.Fatalf("provider calls = %d, want 2", got)
	}
	content := prov.Calls[1].Messages[2].Content
	if len(content) != 2 {
		t.Fatalf("continuation content = %#v, want tool result and steering text", content)
	}
	if content[0].Type != "tool_result" || content[0].ToolUseID != "call_1" {
		t.Fatalf("first continuation block = %#v, want paired tool result", content[0])
	}
	if content[1].Type != "text" || content[1].Text != "inspect the fallback instead" {
		t.Fatalf("second continuation block = %#v, want steering text", content[1])
	}
	assertToolUseResultsPaired(t, ag.Transcript())
	if ag.Steer("too late") {
		t.Fatal("completed turn accepted steering")
	}
}

func TestAgent_SteeringSkipsStaleSiblingTools(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	mutated := false
	prov := &llmtest.FakeProvider{Responses: []llm.Response{
		{
			Content: []llm.ContentBlock{
				{Type: "tool_use", ID: "call_1", Name: "block"},
				{Type: "tool_use", ID: "call_2", Name: "mutate"},
			},
			StopReason: "tool_use",
		},
		llmtest.Text("redirected"),
	}}
	ag := newTestAgent(t, prov,
		steeringBlockingTool{started: started, release: release},
		recordingTool{name: "mutate", called: &mutated},
	)
	done := make(chan error, 1)
	go func() {
		_, err := ag.Send(context.Background(), "start")
		done <- err
	}()

	<-started
	if !ag.Steer("stop before mutating") {
		t.Fatal("active turn rejected steering")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("send: %v", err)
	}
	if mutated {
		t.Fatal("stale sibling tool ran after steering")
	}

	content := prov.Calls[1].Messages[2].Content
	if len(content) != 3 {
		t.Fatalf("continuation content = %#v, want two results and steering text", content)
	}
	if content[1].Type != "tool_result" || content[1].ToolUseID != "call_2" || !content[1].IsError || !strings.Contains(content[1].Content, "steered") {
		t.Fatalf("skipped sibling result = %#v", content[1])
	}
	if content[2].Type != "text" || content[2].Text != "stop before mutating" {
		t.Fatalf("steering block = %#v", content[2])
	}
	assertToolUseResultsPaired(t, ag.Transcript())
}

func TestAgent_ParallelSafeCallsOverlapAndKeepSourceOrder(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	running, maxRunning := 0, 0
	tool := parallelProbeTool{started: started, release: release, once: &once, mu: &mu, running: &running, max: &maxRunning}
	prov := &llmtest.FakeProvider{Responses: []llm.Response{
		{Content: []llm.ContentBlock{
			{Type: "tool_use", ID: "call_a", Name: tool.Name(), Input: map[string]any{"id": "A"}},
			{Type: "tool_use", ID: "call_b", Name: tool.Name(), Input: map[string]any{"id": "B"}},
		}, StopReason: "tool_use"},
		llmtest.Text("done"),
	}}
	var events []Event
	ag := New(Config{Model: "test", Provider: prov, Tools: tools.NewRegistry(tool), OnEvent: func(e Event) {
		events = append(events, e)
	}})
	done := make(chan error, 1)
	go func() {
		_, err := ag.Send(context.Background(), "inspect")
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("parallel calls did not overlap")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if maxRunning != 2 {
		t.Fatalf("max concurrent calls = %d, want 2", maxRunning)
	}
	results := prov.Calls[1].Messages[2].Content
	if len(results) != 2 || results[0].ToolUseID != "call_a" || results[0].Content != "A" || results[1].ToolUseID != "call_b" || results[1].Content != "B" {
		t.Fatalf("ordered results = %#v", results)
	}
	if len(events) < 5 || events[0].Kind != EventParallelStart || events[0].GroupSize != 2 {
		t.Fatalf("parallel events = %#v", events)
	}
	if events[1].Kind != EventToolCall || events[1].ToolUseID != "call_a" || events[2].Kind != EventToolCall || events[2].ToolUseID != "call_b" {
		t.Fatalf("call events lost source order: %#v", events[:3])
	}
	if events[3].Kind != EventToolResult || events[3].ToolUseID != "call_a" || events[4].Kind != EventToolResult || events[4].ToolUseID != "call_b" {
		t.Fatalf("result events lost source order: %#v", events[3:5])
	}
}

func TestAgent_ParallelConcurrencyIsBounded(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	running, maxRunning := 0, 0
	tool := parallelProbeTool{started: started, release: release, once: &once, mu: &mu, running: &running, max: &maxRunning}
	prov := &llmtest.FakeProvider{Responses: []llm.Response{
		{Content: []llm.ContentBlock{
			{Type: "tool_use", ID: "call_a", Name: tool.Name()},
			{Type: "tool_use", ID: "call_b", Name: tool.Name()},
			{Type: "tool_use", ID: "call_c", Name: tool.Name()},
		}, StopReason: "tool_use"},
		llmtest.Text("done"),
	}}
	ag := New(Config{Model: "test", Provider: prov, Tools: tools.NewRegistry(tool), MaxParallelTools: 2})
	done := make(chan error, 1)
	go func() {
		_, err := ag.Send(context.Background(), "inspect")
		done <- err
	}()
	<-started
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if maxRunning != 2 {
		t.Fatalf("max concurrent calls = %d, want cap 2", maxRunning)
	}
}

func TestAgent_SteeringAfterParallelGroupSkipsWriteBarrier(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	running, maxRunning := 0, 0
	probe := parallelProbeTool{started: started, release: release, once: &once, mu: &mu, running: &running, max: &maxRunning}
	mutated := false
	prov := &llmtest.FakeProvider{Responses: []llm.Response{
		{Content: []llm.ContentBlock{
			{Type: "tool_use", ID: "call_a", Name: probe.Name(), Input: map[string]any{"id": "A"}},
			{Type: "tool_use", ID: "call_b", Name: probe.Name(), Input: map[string]any{"id": "B"}},
			{Type: "tool_use", ID: "call_write", Name: "mutate"},
		}, StopReason: "tool_use"},
		llmtest.Text("redirected"),
	}}
	ag := newTestAgent(t, prov, probe, recordingTool{name: "mutate", called: &mutated})
	done := make(chan error, 1)
	go func() {
		_, err := ag.Send(context.Background(), "start")
		done <- err
	}()
	<-started
	if !ag.Steer("do not write") {
		t.Fatal("steering rejected")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if mutated {
		t.Fatal("write barrier ran after steering")
	}
	resultBlocks := prov.Calls[1].Messages[2].Content
	if len(resultBlocks) != 4 || resultBlocks[2].ToolUseID != "call_write" || !resultBlocks[2].IsError || !strings.Contains(resultBlocks[2].Content, "steered") {
		t.Fatalf("steered results = %#v", resultBlocks)
	}
	assertToolUseResultsPaired(t, ag.Transcript())
}

func TestAgent_SteeringContinuesTextOnlyResponse(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	prov := &blockingFirstProvider{
		started: started,
		release: release,
		responses: []llm.Response{
			llmtest.Text("initial answer"),
			llmtest.Text("revised answer"),
		},
	}
	ag := newTestAgent(t, prov)
	done := make(chan error, 1)
	go func() {
		_, err := ag.Send(context.Background(), "start")
		done <- err
	}()

	<-started
	if !ag.Steer("change direction") {
		t.Fatal("active turn rejected steering")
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
	if last.Role != llm.RoleUser || len(last.Content) != 1 || last.Content[0].Text != "change direction" {
		t.Fatalf("last continuation message = %#v, want steering user message", last)
	}
}
