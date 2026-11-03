package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/owainlewis/neo/internal/agent"
	"github.com/owainlewis/neo/internal/approval"
	"github.com/owainlewis/neo/internal/llm/llmtest"
	"github.com/owainlewis/neo/internal/tools"
)

func TestBangCommand_EmptyShowsHelpfulError(t *testing.T) {
	m := makeTestModel()

	cmd := m.handleBangCommand("!")

	if cmd != nil {
		t.Fatal("empty ! should not start a command")
	}
	if len(m.blocks) != 1 {
		t.Fatalf("expected one error block, got %d", len(m.blocks))
	}
	eb, ok := m.blocks[0].(errorBlock)
	if !ok {
		t.Fatalf("expected errorBlock, got %T", m.blocks[0])
	}
	if !strings.Contains(eb.err.Error(), "!git status") {
		t.Fatalf("expected helpful example, got %v", eb.err)
	}
}

func TestBangCommand_RunsBashThroughToolEventsWithoutProviderCall(t *testing.T) {
	prov := &llmtest.FakeProvider{}
	approvals := 0
	ag := agent.New(agent.Config{
		Model:            "test",
		Provider:         prov,
		Tools:            tools.NewRegistry(tuiEchoTool{}),
		RequiresApproval: approval.New([]string{"echo"}).Requires,
		Approve: func(context.Context, agent.ApprovalRequest) (bool, error) {
			approvals++
			return true, nil
		},
	})
	m := makeTestModel()
	m.ag = ag
	m.ag.SetEventHandler(m.handleEvent)

	cmd := m.handleBangCommand("!echo hello")
	if cmd == nil {
		t.Fatal("expected command")
	}
	msg := cmd()
	m.Update(msg)

	if m.busy {
		t.Fatal("expected command to finish")
	}
	if len(prov.Calls) != 0 {
		t.Fatalf("provider calls = %d, want 0", len(prov.Calls))
	}
	if approvals != 1 {
		t.Fatalf("approvals = %d, want 1", approvals)
	}
	if got := len(m.ag.Transcript()); got != 0 {
		t.Fatalf("agent transcript length = %d, want 0", got)
	}
	if len(m.blocks) != 3 {
		t.Fatalf("expected tool call, result, and summary blocks, got %d", len(m.blocks))
	}
	tc, ok := m.blocks[0].(toolCallBlock)
	if !ok {
		t.Fatalf("expected toolCallBlock, got %T", m.blocks[0])
	}
	if tc.name != "bash" || tc.args["command"] != "echo hello" {
		t.Fatalf("unexpected tool call: %+v", tc)
	}
	tr, ok := m.blocks[1].(toolResultBlock)
	if !ok {
		t.Fatalf("expected toolResultBlock, got %T", m.blocks[1])
	}
	if tr.isError || tr.text != "echo hello" {
		t.Fatalf("unexpected tool result: %+v", tr)
	}
	rs, ok := m.blocks[2].(resultSummaryBlock)
	if !ok {
		t.Fatalf("expected resultSummaryBlock, got %T", m.blocks[2])
	}
	if rs.label != "Command complete" || rs.detail != "" {
		t.Fatalf("unexpected summary: %+v", rs)
	}
}

func TestBangCommand_ConciseModeKeepsRequestedCommandOutput(t *testing.T) {
	prov := &llmtest.FakeProvider{}
	ag := agent.New(agent.Config{
		Model:    "test",
		Provider: prov,
		Tools:    tools.NewRegistry(tuiEchoTool{}),
	})
	m := makeTestModel() // verbose defaults to false
	m.ag = ag
	m.ag.SetEventHandler(m.handleEvent)

	cmd := m.handleBangCommand("!echo hello")
	if cmd == nil {
		t.Fatal("expected command")
	}
	m.Update(cmd())

	if len(m.blocks) != 3 {
		t.Fatalf("expected tool call, result, and summary blocks, got %d: %+v", len(m.blocks), m.blocks)
	}
	tc, ok := m.blocks[0].(toolCallBlock)
	if !ok {
		t.Fatalf("expected toolCallBlock, got %T", m.blocks[0])
	}
	if tc.verbose {
		t.Fatal("expected concise tool call block")
	}
	if !strings.Contains(tc.render(80, nil), "Ran echo hello") {
		t.Fatalf("expected concise receipt, got %q", tc.render(80, nil))
	}
	tr, ok := m.blocks[1].(toolResultBlock)
	if !ok || tr.text != "echo hello" || tr.isError {
		t.Fatalf("expected successful command output, got %#v", m.blocks[1])
	}
	if _, ok := m.blocks[2].(resultSummaryBlock); !ok {
		t.Fatalf("expected resultSummaryBlock, got %T", m.blocks[2])
	}
}

func TestBangCommand_FailureMarksSummaryFailed(t *testing.T) {
	ag := agent.New(agent.Config{
		Model:    "test",
		Provider: &llmtest.FakeProvider{},
		Tools:    tools.NewRegistry(tuiFailTool{}),
	})
	m := makeTestModel()
	m.ag = ag
	m.ag.SetEventHandler(m.handleEvent)

	cmd := m.handleBangCommand("!false")
	if cmd == nil {
		t.Fatal("expected command")
	}
	m.Update(cmd())

	if len(m.blocks) != 2 {
		t.Fatalf("expected failed result and summary blocks, got %d: %+v", len(m.blocks), m.blocks)
	}
	result, ok := m.blocks[0].(toolResultBlock)
	if !ok || !result.isError {
		t.Fatalf("expected failed command result, got %#v", m.blocks[0])
	}
	summary, ok := m.blocks[1].(resultSummaryBlock)
	if !ok || !summary.failed || summary.label != "Command finished with issues" {
		t.Fatalf("failed command summary = %#v", m.blocks[1])
	}
}

func TestBangCommand_BusyIsUnavailable(t *testing.T) {
	m := makeTestModel()
	m.busy = true

	cmd := m.handleBangCommand("!git status")

	if cmd != nil {
		t.Fatal("busy ! should not start a command")
	}
	eb, ok := m.blocks[0].(errorBlock)
	if !ok {
		t.Fatalf("expected errorBlock, got %T", m.blocks[0])
	}
	if !strings.Contains(eb.err.Error(), "while a turn is running") {
		t.Fatalf("unexpected error: %v", eb.err)
	}
}
