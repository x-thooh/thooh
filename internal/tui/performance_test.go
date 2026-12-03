package tui

import (
	"fmt"
	"testing"

	"charm.land/bubbles/v2/viewport"

	"github.com/x-thooh/thooh/internal/workflow"
)

// BenchmarkWorkflowRender measures a representative pure TUI render path.
// Full terminal frames and markdown rendering remain informational because
// terminal width and renderer behavior vary by environment.
func BenchmarkWorkflowRender(b *testing.B) {
	statuses := []workflow.Status{workflow.Pending, workflow.Running, workflow.Done, workflow.Failed}
	items := make([]workflow.Item, 24)
	for i := range items {
		items[i] = workflow.Item{
			ID:     fmt.Sprintf("step-%d", i),
			Text:   fmt.Sprintf("Implement focused change %d", i),
			Status: statuses[i%len(statuses)],
			Detail: "internal/tui/model.go",
		}
	}
	block := workflowBlock{title: "Ship the change", items: items}
	b.ReportAllocs()

	for b.Loop() {
		if rendered := block.render(100, nil); len(rendered) == 0 {
			b.Fatal("empty workflow render")
		}
	}
}

func BenchmarkLargeTranscriptRefresh(b *testing.B) {
	blocks := make([]block, 400)
	for i := range blocks {
		blocks[i] = textBlock{text: fmt.Sprintf("Completed repository task %d with focused checks and review.", i)}
	}
	m := model{
		width:    100,
		blocks:   blocks,
		viewport: viewport.New(viewport.WithWidth(100), viewport.WithHeight(40)),
	}
	b.ReportAllocs()
	b.ResetTimer()

	for b.Loop() {
		m.refreshViewport()
	}
}

// BenchmarkStreamRefreshLargeTranscript pins the cost a streamed delta pays in
// a long session: every chunk repaints the whole transcript, so this number is
// what decides whether streaming stays responsive after a day of scrollback.
// Measured 0.52ms at 400 blocks, 2.3ms at 2000, 11.3ms at 10000.
func BenchmarkStreamRefreshLargeTranscript(b *testing.B) {
	blocks := make([]block, 10000)
	for i := range blocks {
		blocks[i] = textBlock{text: fmt.Sprintf("Completed repository task %d with focused checks and review.", i)}
	}
	m := model{
		width:    100,
		blocks:   blocks,
		viewport: viewport.New(viewport.WithWidth(100), viewport.WithHeight(40)),
	}
	b.ReportAllocs()
	b.ResetTimer()

	for b.Loop() {
		m.refreshViewport()
	}
}
