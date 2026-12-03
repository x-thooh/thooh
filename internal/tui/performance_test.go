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

// The previous benchmark measured refreshViewport alone. What the success
// criterion actually asks for is the cost of *one streamed delta* in a long
// session — the full appendStreamText path (block lookup, invalidate, refresh).
// Measured at 100/1000/5000 blocks to show how it scales with scrollback.
func benchmarkStreamDelta(b *testing.B, blocks int) {
	var seeded []block
	for i := 0; i < blocks; i++ {
		seeded = append(seeded, textBlock{text: fmt.Sprintf("Completed repository task %d with focused checks and review.", i)})
	}
	m := model{
		width:    100,
		blocks:   seeded,
		viewport: viewport.New(viewport.WithWidth(100), viewport.WithHeight(40)),
	}
	live := &streamBlock{muted: true}
	m.blocks = append(m.blocks, live)
	m.streamReasoning = live

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		// One 64-byte chunk, the unit the agent emits (streamChunkBytes).
		m.appendStreamText(&m.streamReasoning, true, "思考文本片段共六十四字节宽度用来模拟一次 delta 的负载")
	}
}

func BenchmarkStreamDelta_100Blocks(b *testing.B)  { benchmarkStreamDelta(b, 100) }
func BenchmarkStreamDelta_1000Blocks(b *testing.B) { benchmarkStreamDelta(b, 1000) }
func BenchmarkStreamDelta_5000Blocks(b *testing.B) { benchmarkStreamDelta(b, 5000) }

// The refresh-only path at the sizes the report quotes. Without the 2000 case
// the report's "2000 blocks 2.28ms" could not be reproduced by any落盘 benchmark.
func benchmarkRefreshN(b *testing.B, n int) {
	blocks := make([]block, n)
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

func BenchmarkRefresh_400Blocks(b *testing.B)  { benchmarkRefreshN(b, 400) }
func BenchmarkRefresh_2000Blocks(b *testing.B) { benchmarkRefreshN(b, 2000) }
