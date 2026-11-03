package tui

import (
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/owainlewis/neo/internal/workflow"
)

func TestWorkflowBlockRenderShowsProgressAndCompletion(t *testing.T) {
	out := plain((&workflowBlock{
		title: "Plan",
		items: []workflow.Item{
			{ID: "1", Text: "Inspect", Status: workflow.Done},
			{ID: "2", Text: "Polish", Status: workflow.Done, Detail: "updated status line"},
		},
	}).render(80, nil))

	for _, want := range []string{"Plan  2/2 complete", "✓ Inspect", "updated status line"} {
		if !strings.Contains(out, want) {
			t.Fatalf("workflow render missing %q:\n%s", want, out)
		}
	}
}

func TestWorkflowBlockHeightIsStableAndRowsDoNotWrap(t *testing.T) {
	const width = 32
	block := &workflowBlock{
		title: "A deliberately long\nworkflow title",
		items: []workflow.Item{
			{ID: "1", Text: "Inspect a deliberately\nlong subsystem name", Status: workflow.Pending},
			{ID: "2", Text: "Implement", Status: workflow.Running, Detail: "Editing a/very/long/path/to/model.go"},
		},
	}

	assertStable := func(state string) {
		t.Helper()
		lines := strings.Split(block.render(width, nil), "\n")
		if len(lines) != 1+len(block.items) {
			t.Fatalf("%s workflow lines = %d, want %d:\n%s", state, len(lines), 1+len(block.items), plain(strings.Join(lines, "\n")))
		}
		for i, line := range lines {
			if got := lipgloss.Width(line); got > width {
				t.Fatalf("%s workflow line %d width = %d, want <= %d: %q", state, i, got, width, plain(line))
			}
		}
	}

	assertStable("running")
	block.items[0].Status = workflow.Done
	block.items[1].Status = workflow.Done
	assertStable("complete")
}

func TestStatusLineShowsOneLineOfRealActivity(t *testing.T) {
	m := makeTestModel()
	m.busy = true
	m.busySince = time.Now().Add(-4 * time.Second)
	m.trackToolCall("t", &toolCallBlock{name: "read_file", args: map[string]any{"path": "internal/tui/model.go"}})

	out := plain(m.statusLine())
	for _, want := range []string{"● Reading internal/tui/model.go · 4s", "↩ steer", "ctrl+↩ queue"} {
		if !strings.Contains(out, want) {
			t.Fatalf("status line missing %q: %q", want, out)
		}
	}

	m.clearInflight()
	out = plain(m.statusLine())
	if !strings.Contains(out, "Understanding request · 4s") || strings.Contains(out, "Reading") {
		t.Fatalf("generic working state should not invent activity: %q", out)
	}
}

func TestStatusLineCombinesWorkflowStepAndToolActivity(t *testing.T) {
	m := makeTestModel()
	m.width = 120
	m.busy = true
	m.busySince = time.Now().Add(-7 * time.Second)
	m.workflow = &workflowBlock{title: "Polish progress", items: []workflow.Item{
		{ID: "1", Text: "Inspect", Status: workflow.Done},
		{ID: "2", Text: "Refine progress UI", Status: workflow.Running},
		{ID: "3", Text: "Verify", Status: workflow.Pending},
	}}
	m.trackToolCall("t", &toolCallBlock{name: "edit_file", args: map[string]any{"path": "internal/tui/blocks.go"}})

	out := plain(m.statusLine())
	for _, want := range []string{"2/3 Refine progress UI", "Editing internal/tui/", "7s"} {
		if !strings.Contains(out, want) {
			t.Fatalf("status line missing %q: %q", want, out)
		}
	}
}

func TestStatusLinePreservesElapsedAndControlsWithLongActivity(t *testing.T) {
	m := makeTestModel()
	m.width = 80
	m.busy = true
	m.busySince = time.Now().Add(-9 * time.Second)
	m.workflow = &workflowBlock{items: []workflow.Item{
		{ID: "1", Text: "Implement a deliberately long workflow step description", Status: workflow.Running},
	}}
	m.trackToolCall("t", &toolCallBlock{name: "edit_file", args: map[string]any{
		"path": "a/very/long/path/to/internal/tui/progress_renderer.go",
	}})

	out := plain(m.statusLine())
	for _, want := range []string{"9s", "esc interrupt"} {
		if !strings.Contains(out, want) {
			t.Fatalf("long status line hid %q: %q", want, out)
		}
	}
	if got := len([]rune(out)); got > m.width {
		t.Fatalf("status width = %d, want <= %d: %q", got, m.width, out)
	}
}

func TestStatusLineKeepsApprovalControlWithWorkflow(t *testing.T) {
	m := makeTestModel()
	m.width = 64
	m.busy = true
	m.busySince = time.Now()
	m.workflow = &workflowBlock{items: []workflow.Item{{ID: "1", Text: "Inspect", Status: workflow.Running}}}
	m.approval = &approvalState{}

	out := plain(m.statusLine())
	for _, want := range []string{"Waiting for", "esc to deny"} {
		if !strings.Contains(out, want) {
			t.Fatalf("approval status missing %q: %q", want, out)
		}
	}
	if strings.Contains(out, "interrupt") {
		t.Fatalf("approval status advertises interrupt instead of deny: %q", out)
	}
}

func TestStatusIndicatorIsStaticAndVisible(t *testing.T) {
	if len(statusSpinner.Frames) != 1 {
		t.Fatalf("status indicator has %d frames, want 1", len(statusSpinner.Frames))
	}
	if strings.TrimSpace(statusSpinner.Frames[0]) == "" {
		t.Fatal("status indicator is blank")
	}
}

func TestStatusLineHeightTracksActivityDetail(t *testing.T) {
	m := makeTestModel()
	if got := m.statusLineHeight(); got != 1 {
		t.Fatalf("idle status height = %d, want 1", got)
	}
	m.busy = true
	if got := m.statusLineHeight(); got != 1 {
		t.Fatalf("generic working status height = %d, want 1", got)
	}
	m.trackToolCall("t", &toolCallBlock{name: "read_file"})
	if got := m.statusLineHeight(); got != 1 {
		t.Fatalf("activity status height = %d, want 1", got)
	}
}

func TestStatusLineUsesApprovalHintAndFitsNarrowWidth(t *testing.T) {
	m := makeTestModel()
	m.width = 80
	m.busy = true
	m.busySince = time.Now()
	m.trackToolCall("t", &toolCallBlock{
		name: "read_file",
		args: map[string]any{"path": "a/very/long/path/to/internal/tui/model.go"},
	})
	m.approval = &approvalState{}

	approvalLine := strings.Split(plain(m.statusLine()), "\n")[0]
	if !strings.Contains(approvalLine, "esc to deny") {
		t.Fatalf("approval status missing deny hint: %q", approvalLine)
	}
	if strings.Contains(approvalLine, "interrupt") {
		t.Fatalf("approval status advertises the wrong esc action: %q", approvalLine)
	}

	m.width = 24
	m.approval = nil
	lines := strings.Split(plain(m.statusLine()), "\n")
	if len(lines) != 1 {
		t.Fatalf("status lines = %d, want 1: %q", len(lines), lines)
	}
	for i, line := range lines {
		if got := len([]rune(line)); got > m.width {
			t.Fatalf("status line %d width = %d, want <= %d: %q", i, got, m.width, line)
		}
	}
}

func TestResultSummaryUsesWorkflowOutcome(t *testing.T) {
	m := makeTestModel()
	m.turn = turnStats{tools: 3, workflow: true}
	m.workflow = &workflowBlock{title: "Fix flaky tests", items: []workflow.Item{
		{ID: "1", Text: "Inspect", Status: workflow.Done},
		{ID: "2", Text: "Fix", Status: workflow.Done},
		{ID: "3", Text: "Verify", Status: workflow.Done},
	}}

	summary, ok := m.resultSummary(nil, 3*time.Second)
	if !ok || summary.failed || summary.label != "Fix flaky tests" || summary.detail != "3/3 verified" {
		t.Fatalf("workflow summary = %#v, ok=%v", summary, ok)
	}
	out := plain(summary.render(80, nil))
	for _, want := range []string{"✓ Fix flaky tests", "3/3 verified", "3s"} {
		if !strings.Contains(out, want) {
			t.Fatalf("rendered summary missing %q: %q", want, out)
		}
	}
}

func TestResultSummaryBlockStaysOnOneLine(t *testing.T) {
	const width = 32
	out := resultSummaryBlock{
		label:   "A deliberately long workflow title",
		detail:  "4/4 verified with a long explanation",
		elapsed: 2 * time.Second,
	}.render(width, nil)
	if got := lipgloss.Height(out); got != 1 {
		t.Fatalf("summary height = %d, want 1: %q", got, plain(out))
	}
	if got := lipgloss.Width(out); got > width {
		t.Fatalf("summary width = %d, want <= %d: %q", got, width, plain(out))
	}
}

func TestResultSummaryBlockRenderIsCompact(t *testing.T) {
	out := plain(resultSummaryBlock{label: "Done", detail: "2 tools", elapsed: 2 * time.Second}.render(80, nil))
	for _, want := range []string{"✓ Done", "2 tools", "2s"} {
		if !strings.Contains(out, want) {
			t.Fatalf("summary render missing %q: %q", want, out)
		}
	}
}
