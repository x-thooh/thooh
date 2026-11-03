package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"charm.land/glamour/v2"

	"github.com/owainlewis/neo/internal/agent"
)

func TestTextBlockRenderTrimsMarkdownEdgeNewlines(t *testing.T) {
	md, err := glamour.NewTermRenderer(
		glamour.WithStandardStyle("dark"),
		glamour.WithWordWrap(80),
	)
	if err != nil {
		t.Fatalf("new renderer: %v", err)
	}

	out := textBlock{text: "Assistant response"}.render(80, md)
	if strings.HasPrefix(out, "\n") {
		t.Fatalf("rendered text starts with a newline: %q", out)
	}
	if strings.HasSuffix(out, "\n") {
		t.Fatalf("rendered text ends with a newline: %q", out)
	}
	if !strings.Contains(plain(out), "Assistant response") {
		t.Fatalf("rendered text missing content: %q", out)
	}
}

func TestMaxTurnsBlockRenderShowsLimitAndContinuationHint(t *testing.T) {
	out := plain(maxTurnsBlock{limit: 50}.render(80, nil))
	if want := "Paused after 50 steps. Reply to continue."; !strings.Contains(out, want) {
		t.Fatalf("rendered block missing %q: %q", want, out)
	}
}

func TestApprovalBlockRenderShowsToolAndChoices(t *testing.T) {
	out := plain(approvalBlock{req: agent.ApprovalRequest{
		ToolName: "write_file",
		Args:     map[string]any{"path": "notes.md", "content": "new\ncontent"},
	}}.render(80, nil))

	if !strings.Contains(firstLine(out), "approval required") {
		t.Fatalf("approval prompt should stay on the first line, got:\n%s", out)
	}
	for _, want := range []string{"write notes.md", "2 lines", "keys: y/n select", "enter confirm", "esc deny"} {
		if !strings.Contains(out, want) {
			t.Fatalf("approval block missing %q:\n%s", want, out)
		}
	}
}

func TestToolResultBlockCanRenderCompactAndExpanded(t *testing.T) {
	text := numberedLines(15)

	compact := plain(toolResultBlock{text: text}.render(80, nil))
	if strings.Contains(compact, "line 14") {
		t.Fatalf("compact result should hide trailing output:\n%s", compact)
	}
	for _, want := range []string{"line 11", "+3 lines", "ctrl+o to expand"} {
		if !strings.Contains(compact, want) {
			t.Fatalf("compact result missing %q:\n%s", want, compact)
		}
	}

	expanded := plain(toolResultBlock{text: text, expanded: true}.render(80, nil))
	for _, want := range []string{"line 14", "expanded", "ctrl+o to collapse"} {
		if !strings.Contains(expanded, want) {
			t.Fatalf("expanded result missing %q:\n%s", want, expanded)
		}
	}

	short := plain(toolResultBlock{text: numberedLines(3)}.render(80, nil))
	if strings.Contains(short, "ctrl+o") {
		t.Fatalf("short result should not show expansion help:\n%s", short)
	}
}

func TestToolCallBlockRendersConciseReceiptByDefault(t *testing.T) {
	out := plain(toolCallBlock{
		name: "read_file", args: map[string]any{"path": "internal/tui/model.go"}, elapsed: 2 * time.Second,
	}.render(80, nil))
	if out != "· Read internal/tui/model.go  2s" {
		t.Fatalf("concise tool call render = %q, want a completed receipt", out)
	}
	if strings.Contains(out, "✓") {
		t.Fatalf("routine tool receipt should not render as a completed milestone: %q", out)
	}
}

func TestConsecutiveToolReceiptsRenderAsTightTimeline(t *testing.T) {
	read := toolCallBlock{name: "read_file", args: map[string]any{"path": "a.go"}}
	edit := toolCallBlock{name: "edit_file", args: map[string]any{"path": "a.go"}}
	if gap := blockSeparator(read, edit); gap != "" {
		t.Fatalf("consecutive tool receipt gap = %q, want tight timeline", gap)
	}
	if gap := blockSeparator(edit, textBlock{text: "Done."}); gap != "\n" {
		t.Fatalf("tool-to-response gap = %q, want semantic separation", gap)
	}
}

func TestSubsecondActivityUsesReadableElapsedTime(t *testing.T) {
	if got := formatElapsed(250 * time.Millisecond); got != "<1s" {
		t.Fatalf("formatElapsed(250ms) = %q, want <1s", got)
	}
}

func TestToolCallBlockRendersFullCardWhenVerbose(t *testing.T) {
	out := plain(toolCallBlock{name: "read_file", args: map[string]any{"path": "internal/tui/model.go"}, verbose: true}.render(80, nil))
	if !strings.Contains(out, "read internal/tui/model.go") {
		t.Fatalf("verbose tool call render missing card header: %q", out)
	}
	if strings.Contains(out, "Read internal/tui/model.go") {
		t.Fatalf("verbose render should not use the concise receipt: %q", out)
	}
}

func TestToolReceiptLineCoversRoutineTools(t *testing.T) {
	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"bash", map[string]any{"command": "npm test"}, "Ran npm test"},
		{"read_file", map[string]any{"path": "a.go"}, "Read a.go"},
		{"write_file", map[string]any{"path": "a.go"}, "Wrote a.go"},
		{"edit_file", map[string]any{"path": "a.go"}, "Edited a.go"},
		{"grep", map[string]any{"pattern": "TODO"}, "Searched TODO"},
		{"glob", map[string]any{"pattern": "**/*.go"}, "Matched **/*.go"},
	}
	for _, tc := range cases {
		if got := toolReceiptLine(tc.name, tc.args); got != tc.want {
			t.Fatalf("toolReceiptLine(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestToolEventsRenderSuccessfulResultsOnlyWhenVerbose(t *testing.T) {
	for _, tc := range []struct {
		name       string
		verbose    bool
		wantBlocks int
	}{
		{name: "concise", wantBlocks: 1},
		{name: "verbose", verbose: true, wantBlocks: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := makeTestModel()
			m.verbose = tc.verbose
			m.handleEvent(agent.Event{Kind: agent.EventToolCall, Name: "read_file", Args: map[string]any{"path": "main.go"}})
			m.handleEvent(agent.Event{Kind: agent.EventToolResult, Name: "read_file", Text: "package main"})

			if len(m.blocks) != tc.wantBlocks {
				t.Fatalf("blocks = %d, want %d: %#v", len(m.blocks), tc.wantBlocks, m.blocks)
			}
			call, ok := m.blocks[0].(toolCallBlock)
			if !ok || call.verbose != tc.verbose {
				t.Fatalf("tool call = %#v, want verbose=%v", m.blocks[0], tc.verbose)
			}
		})
	}
}

func numberedLines(n int) string {
	lines := make([]string, 0, n)
	for i := 0; i < n; i++ {
		lines = append(lines, fmt.Sprintf("line %02d", i))
	}
	return strings.Join(lines, "\n")
}

func renderPlainBlocks(m *model) string {
	var sb strings.Builder
	for _, b := range m.blocks {
		sb.WriteString(plain(b.render(m.width, nil)))
		sb.WriteString("\n")
	}
	return sb.String()
}
