package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/owainlewis/neo/internal/agent"
	"github.com/owainlewis/neo/internal/llm"
)

func TestRecoveredToolFailureRendersAndSummaryIsDone(t *testing.T) {
	m := makeTestModel()
	m.handleEvent(agent.Event{Kind: agent.EventToolCall, Name: "bash", Args: map[string]any{"command": "false"}})
	m.handleEvent(agent.Event{Kind: agent.EventToolResult, Name: "bash", Text: "exit 1", IsError: true})

	if len(m.blocks) != 1 {
		t.Fatalf("blocks = %d, want only failure without a success receipt: %#v", len(m.blocks), m.blocks)
	}
	result, ok := m.blocks[0].(toolResultBlock)
	if !ok || !result.isError || result.text != "exit 1" {
		t.Fatalf("failure result = %#v", m.blocks[0])
	}
	summary, ok := m.resultSummary(nil, time.Second)
	if !ok || summary.failed || summary.label != "Done" {
		t.Fatalf("recovered tool failure summary = %#v, ok=%v", summary, ok)
	}
}

func TestRecoveredWorkflowToolFailureRendersAndSummaryIsDone(t *testing.T) {
	m := makeTestModel()
	m.handleEvent(agent.Event{Kind: agent.EventToolCall, Name: "workflow", Args: map[string]any{"action": "create"}})
	m.handleEvent(agent.Event{Kind: agent.EventToolResult, Name: "workflow", Text: "invalid workflow action", IsError: true})

	if len(m.blocks) != 1 {
		t.Fatalf("blocks = %d, want workflow failure: %#v", len(m.blocks), m.blocks)
	}
	result, ok := m.blocks[0].(toolResultBlock)
	if !ok || !result.isError || result.text != "invalid workflow action" {
		t.Fatalf("workflow failure = %#v", m.blocks[0])
	}
	if m.turn.errors != 1 {
		t.Fatalf("turn errors = %d, want 1", m.turn.errors)
	}
	summary, ok := m.resultSummary(nil, time.Second)
	if !ok || summary.failed || summary.label != "Done" {
		t.Fatalf("recovered workflow failure summary = %#v, ok=%v", summary, ok)
	}
}

func TestUnrecoveredTurnFailureKeepsErrorBlock(t *testing.T) {
	m := makeTestModel()
	m.turn = turnStats{tools: 1, errors: 1}

	m.Update(sendResultMsg{err: fmt.Errorf("provider failed")})

	if len(m.blocks) != 1 {
		t.Fatalf("blocks = %d, want unrecovered error", len(m.blocks))
	}
	if block, ok := m.blocks[0].(errorBlock); !ok || block.err.Error() != "provider failed" {
		t.Fatalf("unrecovered turn block = %#v", m.blocks[0])
	}
}

func TestTranscriptReplayRespectsOutputModeAndKeepsFailures(t *testing.T) {
	messages := []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: "tool_use", ID: "read-1", Name: "read_file", Input: map[string]any{"path": "main.go"}}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: "tool_result", ToolUseID: "read-1", Content: "package main"}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: "tool_use", ID: "bash-1", Name: "bash", Input: map[string]any{"command": "false"}}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: "tool_result", ToolUseID: "bash-1", Content: "exit 1", IsError: true}}},
	}

	concise := makeTestModel()
	concise.appendTranscript(messages)
	if len(concise.blocks) != 2 {
		t.Fatalf("concise replay blocks = %d, want successful call and failure: %#v", len(concise.blocks), concise.blocks)
	}
	if result, ok := concise.blocks[1].(toolResultBlock); !ok || !result.isError {
		t.Fatalf("concise replay did not preserve failure: %#v", concise.blocks[1])
	}
	for _, block := range concise.blocks {
		if got := plain(block.render(80, nil)); strings.Contains(got, "· Ran false") {
			t.Fatalf("concise replay marked failed tool successful: %q", got)
		}
	}

	verbose := makeTestModel()
	verbose.verbose = true
	verbose.appendTranscript(messages)
	if len(verbose.blocks) != 4 {
		t.Fatalf("verbose replay blocks = %d, want calls and results: %#v", len(verbose.blocks), verbose.blocks)
	}
	for _, index := range []int{0, 2} {
		call, ok := verbose.blocks[index].(toolCallBlock)
		if !ok || !call.verbose {
			t.Fatalf("verbose replay call at %d = %#v", index, verbose.blocks[index])
		}
	}
}

func TestTranscriptReplayPairsRepeatedAndEmptyToolIDsByOccurrence(t *testing.T) {
	tests := []struct {
		name     string
		messages []llm.Message
		want     []string
		reject   string
	}{
		{
			name: "repeated synthesized ID",
			messages: []llm.Message{
				{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: "tool_use", ID: "bash", Name: "bash", Input: map[string]any{"command": "true"}}}},
				{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: "tool_result", ToolUseID: "bash", Content: ""}}},
				{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: "tool_use", ID: "bash", Name: "bash", Input: map[string]any{"command": "false"}}}},
				{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: "tool_result", ToolUseID: "bash", Content: "exit 1", IsError: true}}},
			},
			want:   []string{"· Ran true", "exit 1"},
			reject: "· Ran false",
		},
		{
			name: "legacy empty ID",
			messages: []llm.Message{
				{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: "tool_use", Name: "bash", Input: map[string]any{"command": "false"}}}},
				{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: "tool_result", Content: "exit 1", IsError: true}}},
			},
			want:   []string{"exit 1"},
			reject: "· Ran false",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := makeTestModel()
			m.appendTranscript(tc.messages)
			var rendered strings.Builder
			for _, block := range m.blocks {
				rendered.WriteString(plain(block.render(80, nil)))
				rendered.WriteByte('\n')
			}
			got := rendered.String()
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Fatalf("replay missing %q:\n%s", want, got)
				}
			}
			if strings.Contains(got, tc.reject) {
				t.Fatalf("replay contains %q:\n%s", tc.reject, got)
			}
		})
	}
}

func TestToolPreambleRendersAsQuietCommentaryLiveAndOnReplay(t *testing.T) {
	m := makeTestModel()
	m.handleEvent(agent.Event{Kind: agent.EventAssistantCommentary, Text: "I’ll inspect the load path first."})
	if len(m.blocks) != 1 {
		t.Fatalf("live blocks = %d, want 1", len(m.blocks))
	}
	if _, ok := m.blocks[0].(thinkingBlock); !ok {
		t.Fatalf("live commentary block = %T, want thinkingBlock", m.blocks[0])
	}
	if got := strings.TrimSpace(plain(m.blocks[0].render(80, nil))); got != "I’ll inspect the load path first." {
		t.Fatalf("live commentary render = %q", got)
	}
	if raw := m.blocks[0].render(80, nil); strings.Contains(raw, "\x1b[3m") {
		t.Fatalf("commentary should not use terminal italics: %q", raw)
	}

	replay := makeTestModel()
	replay.appendTranscript([]llm.Message{{
		Role: llm.RoleAssistant,
		Content: []llm.ContentBlock{
			{Type: "text", Text: "I’ll inspect the load path first."},
			{Type: "tool_use", Name: "read_file", Input: map[string]any{"path": "store.go"}},
		},
	}})
	if len(replay.blocks) != 2 {
		t.Fatalf("replay blocks = %d, want commentary and receipt", len(replay.blocks))
	}
	if _, ok := replay.blocks[0].(thinkingBlock); !ok {
		t.Fatalf("replayed commentary block = %T, want thinkingBlock", replay.blocks[0])
	}
}

func TestToggleLatestToolResultExpansionPreservesBlockOrder(t *testing.T) {
	m := makeTestModel()
	m.blocks = []block{
		textBlock{text: "before"},
		toolResultBlock{text: numberedLines(15)},
		textBlock{text: "after"},
	}

	if !m.toggleLatestToolResultExpansion() {
		t.Fatal("expected truncated tool result to toggle")
	}
	out := renderPlainBlocks(m)
	before := strings.Index(out, "before")
	last := strings.Index(out, "line 14")
	after := strings.Index(out, "after")
	if before < 0 || last < 0 || after < 0 || before >= last || last >= after {
		t.Fatalf("expanded output should stay between neighboring blocks:\n%s", out)
	}

	if !m.toggleLatestToolResultExpansion() {
		t.Fatal("expected expanded tool result to collapse")
	}
	collapsed := renderPlainBlocks(m)
	if strings.Contains(collapsed, "line 14") {
		t.Fatalf("collapsed output should hide trailing output:\n%s", collapsed)
	}
}

func TestToggleLatestToolResultExpansionIgnoresShortResults(t *testing.T) {
	m := makeTestModel()
	m.blocks = []block{toolResultBlock{text: numberedLines(3)}}
	if m.toggleLatestToolResultExpansion() {
		t.Fatal("short result should not toggle")
	}
}
