package tui

import (
	"strings"
	"testing"

	"github.com/x-thooh/thooh/internal/agent"
)

// The reasoning summary has no other home in the transcript, so a streamed
// thinking block has to survive the response that ends the request.
func TestStreamedReasoningSurvivesTheResponse(t *testing.T) {
	m := makeTestModel()
	m.handleEvent(agent.Event{Kind: agent.EventReasoningDelta, Text: "weighing "})
	m.handleEvent(agent.Event{Kind: agent.EventReasoningDelta, Text: "options"})
	m.handleEvent(agent.Event{Kind: agent.EventAssistantText, Text: "Done."})
	m.handleEvent(agent.Event{Kind: agent.EventDone})

	if len(m.blocks) != 2 {
		t.Fatalf("blocks = %d, want reasoning + answer: %#v", len(m.blocks), m.blocks)
	}
	reasoning, ok := m.blocks[0].(*streamBlock)
	if !ok || !reasoning.muted || reasoning.text != "weighing options" {
		t.Fatalf("reasoning block = %#v", m.blocks[0])
	}
	if answer, ok := m.blocks[1].(textBlock); !ok || answer.text != "Done." {
		t.Fatalf("answer block = %#v", m.blocks[1])
	}
}

// Streamed answer text is progress: the response's own block replaces it, so
// the answer must not appear twice.
func TestStreamedAnswerIsReplacedByTheFinalBlock(t *testing.T) {
	m := makeTestModel()
	m.handleEvent(agent.Event{Kind: agent.EventAssistantDelta, Text: "partial"})
	if len(m.blocks) != 1 {
		t.Fatalf("blocks = %d, want the streaming block", len(m.blocks))
	}
	m.handleEvent(agent.Event{Kind: agent.EventAssistantText, Text: "partial answer"})
	m.handleEvent(agent.Event{Kind: agent.EventDone})

	if len(m.blocks) != 1 {
		t.Fatalf("blocks = %d, want only the final block: %#v", len(m.blocks), m.blocks)
	}
	if answer, ok := m.blocks[0].(textBlock); !ok || answer.text != "partial answer" {
		t.Fatalf("answer block = %#v", m.blocks[0])
	}
	if m.streamText != nil {
		t.Fatal("streaming block pointer outlived the response")
	}
}

// A retried request restreams from the beginning; the first attempt's text must
// not stay glued in front of the second attempt's.
func TestStreamResetClearsRetriedText(t *testing.T) {
	m := makeTestModel()
	m.handleEvent(agent.Event{Kind: agent.EventReasoningDelta, Text: "first attempt"})
	m.handleEvent(agent.Event{Kind: agent.EventStreamReset})
	m.handleEvent(agent.Event{Kind: agent.EventReasoningDelta, Text: "second"})
	m.handleEvent(agent.Event{Kind: agent.EventDone})

	if len(m.blocks) != 1 {
		t.Fatalf("blocks = %d, want one reasoning block: %#v", len(m.blocks), m.blocks)
	}
	reasoning, ok := m.blocks[0].(*streamBlock)
	if !ok || reasoning.text != "second" {
		t.Fatalf("reasoning = %#v", m.blocks[0])
	}
}

// A turn that dies mid-answer keeps what streamed: those deltas are the only
// copy of that text.
func TestPartialStreamSurvivesAFailedTurn(t *testing.T) {
	m := makeTestModel()
	m.handleEvent(agent.Event{Kind: agent.EventAssistantDelta, Text: "half an ans"})
	m.finishStream()

	if len(m.blocks) != 1 {
		t.Fatalf("blocks = %d, want the partial text: %#v", len(m.blocks), m.blocks)
	}
	// The partial text may be a live streamBlock (mid-turn) or, after
	// finishStream, a sealed textBlock — what matters is that the text survives.
	var got string
	switch b := m.blocks[0].(type) {
	case *streamBlock:
		got = b.text
	case textBlock:
		got = b.text
	}
	if !strings.Contains(got, "half an ans") {
		t.Fatalf("partial text = %q", got)
	}
}

// A retry can come back without any reasoning text (the model answers straight
// away). Reset clears the old text but keeps the block, so the turn would end
// with an empty muted block that renders as a whole blank line.
func TestEmptyReasoningBlockIsDroppedWhenTheTurnEnds(t *testing.T) {
	m := makeTestModel()
	m.handleEvent(agent.Event{Kind: agent.EventReasoningDelta, Text: "first attempt"})
	m.handleEvent(agent.Event{Kind: agent.EventStreamReset})
	m.handleEvent(agent.Event{Kind: agent.EventAssistantText, Text: "answer"})
	m.handleEvent(agent.Event{Kind: agent.EventDone})
	m.handleEvent(agent.Event{Kind: agent.EventDone}) // sendResultMsg also calls finishStream

	for i, b := range m.blocks {
		if sb, ok := b.(*streamBlock); ok && sb.text == "" {
			t.Fatalf("block[%d] is an empty streamBlock: renders as a blank line", i)
		}
	}
	if len(m.blocks) != 1 {
		t.Fatalf("blocks = %d, want only the answer: %#v", len(m.blocks), m.blocks)
	}
}

// resetStream runs at the start of every provider attempt, including the first
// one, where no reasoning block exists yet. That early return must be a no-op
// rather than creating a block to clear.
func TestStreamResetBeforeAnyReasoningIsANoOp(t *testing.T) {
	m := makeTestModel()
	m.handleEvent(agent.Event{Kind: agent.EventStreamReset})

	if len(m.blocks) != 0 {
		t.Fatalf("blocks = %d, want none: reset must not create a block", len(m.blocks))
	}
	if m.streamReasoning != nil || m.streamText != nil {
		t.Fatal("reset created a streaming pointer out of nothing")
	}
}

// Empty deltas are not text: they must not create a block that renders blank.
func TestEmptyDeltaCreatesNoBlock(t *testing.T) {
	m := makeTestModel()
	m.handleEvent(agent.Event{Kind: agent.EventReasoningDelta, Text: ""})
	m.handleEvent(agent.Event{Kind: agent.EventAssistantDelta, Text: ""})

	if len(m.blocks) != 0 {
		t.Fatalf("blocks = %d, want none: an empty delta is not content", len(m.blocks))
	}
}

// A tool call sits between the two rounds of one Send, and no EventDone is
// emitted between them. The second round's reasoning must therefore open a new
// block: refilling the first round's block would paint it above the tool card it
// actually came after.
func TestReasoningAfterToolCallKeepsChronologicalOrder(t *testing.T) {
	m := makeTestModel()
	m.handleEvent(agent.Event{Kind: agent.EventReasoningDelta, Text: "round one"})
	m.handleEvent(agent.Event{Kind: agent.EventToolCall, Name: "bash", Args: map[string]any{"command": "echo hi"}})
	m.handleEvent(agent.Event{Kind: agent.EventToolResult, Name: "bash", Text: "hi"})
	m.handleEvent(agent.Event{Kind: agent.EventStreamReset})
	m.handleEvent(agent.Event{Kind: agent.EventReasoningDelta, Text: "round two"})

	var order []string
	for _, b := range m.blocks {
		switch v := b.(type) {
		case *streamBlock:
			order = append(order, v.text)
		default:
			order = append(order, "tool")
		}
	}
	if len(order) != 3 || order[0] != "round one" || order[1] != "tool" || order[2] != "round two" {
		t.Fatalf("block order = %v, want [round one tool round two]", order)
	}
}

// Answer text and reasoning are treated differently on purpose: a retried
// answer drops the stale progress block (the response's own block will replace
// it anyway), while reasoning is kept — it is the only copy and stays where it
// happened. This pins that asymmetry so a future cleanup cannot collapse them.
func TestResetDropsStaleAnswerButKeepsReasoning(t *testing.T) {
	m := makeTestModel()
	m.handleEvent(agent.Event{Kind: agent.EventReasoningDelta, Text: "round one thinking"})
	m.handleEvent(agent.Event{Kind: agent.EventToolCall, Name: "bash", Args: map[string]any{"command": "echo hi"}})
	m.handleEvent(agent.Event{Kind: agent.EventToolResult, Name: "bash", Text: "hi"})
	m.handleEvent(agent.Event{Kind: agent.EventAssistantDelta, Text: "stale answer"})
	m.handleEvent(agent.Event{Kind: agent.EventStreamReset})
	m.handleEvent(agent.Event{Kind: agent.EventAssistantDelta, Text: "fresh answer"})

	var streaming []string
	for _, b := range m.blocks {
		if sb, ok := b.(*streamBlock); ok {
			streaming = append(streaming, sb.text)
		}
	}
	want := []string{"round one thinking", "fresh answer"}
	if len(streaming) != len(want) {
		t.Fatalf("streaming blocks = %v, want %v", streaming, want)
	}
	for i := range want {
		if streaming[i] != want[i] {
			t.Fatalf("streaming block %d = %q, want %q", i, streaming[i], want[i])
		}
	}
}

// appendStreamText owns one invariant: a block may only be refilled while it is
// the newest one. Normal flows reach the same state through resetStream, so this
// exercises the guard directly — without it, a stale pointer would splice new
// text into an old position (above whatever was appended in between).
func TestAppendStreamTextStartsNewBlockWhenTargetIsStale(t *testing.T) {
	m := makeTestModel()
	m.handleEvent(agent.Event{Kind: agent.EventReasoningDelta, Text: "stale"})
	stale := m.streamReasoning
	if stale == nil {
		t.Fatal("expected a streaming block")
	}

	// Something else lands after it, so the pointer no longer names the newest
	// block; the next chunk must open a new one instead of refilling this.
	m.appendBlock(textBlock{text: "in between"})
	m.appendStreamText(&m.streamReasoning, true, "fresh")

	if len(m.blocks) != 3 {
		t.Fatalf("blocks = %d, want 3: %#v", len(m.blocks), m.blocks)
	}
	if got := stale.text; got != "stale" {
		t.Fatalf("stale block text = %q, want it untouched", got)
	}
	fresh, ok := m.blocks[2].(*streamBlock)
	if !ok || fresh == stale || fresh.text != "fresh" {
		t.Fatalf("block[2] = %#v, want a new block holding %q", m.blocks[2], "fresh")
	}
}

// The sequence that could orphan a cleared block: reasoning becomes the newest
// block, a reset clears it in place, something else is appended, and the next
// delta redirects the pointer to a new block. The cleared one must not survive
// as an empty block that renders as a blank line.
func TestResetThenAppendLeavesNoOrphanEmptyBlock(t *testing.T) {
	m := makeTestModel()
	m.handleEvent(agent.Event{Kind: agent.EventReasoningDelta, Text: "first"})
	m.handleEvent(agent.Event{Kind: agent.EventStreamReset})
	m.appendBlock(textBlock{text: "tool card"})
	m.handleEvent(agent.Event{Kind: agent.EventAssistantDelta, Text: "second"})
	m.finishStream()

	for i, b := range m.blocks {
		if sb, ok := b.(*streamBlock); ok && sb.text == "" {
			t.Fatalf("block[%d] is an orphan empty streamBlock: renders as a blank line", i)
		}
	}
}

// The same pointer can orphan a block that was cleared in place: reasoning is
// newest → reset clears it (pointer kept) → something else is appended → the
// next reasoning delta redirects the pointer to a new block. The cleared one is
// now unreachable by the pointers finishStream inspects, so it must be swept by
// scanning the transcript instead.
func TestOrphanedEmptyReasoningBlockIsSwept(t *testing.T) {
	m := makeTestModel()
	m.handleEvent(agent.Event{Kind: agent.EventReasoningDelta, Text: "first attempt"})
	m.handleEvent(agent.Event{Kind: agent.EventStreamReset})
	m.appendBlock(textBlock{text: "in between"})
	m.handleEvent(agent.Event{Kind: agent.EventReasoningDelta, Text: "second attempt"})
	m.finishStream()

	for i, b := range m.blocks {
		if sb, ok := b.(*streamBlock); ok && sb.text == "" {
			t.Fatalf("block[%d] is an orphaned empty streamBlock: renders as a blank line", i)
		}
	}
	// 清理后只剩中间那块文本与第二次思考：被清空的孤儿块应当已经消失。
	if len(m.blocks) != 2 {
		t.Fatalf("blocks = %d, want 2 (text, reasoning): %#v", len(m.blocks), m.blocks)
	}
	if _, ok := m.blocks[0].(textBlock); !ok {
		t.Fatalf("block[0] = %#v, want the in-between text block", m.blocks[0])
	}
	if sb, ok := m.blocks[1].(*streamBlock); !ok || sb.text != "second attempt" {
		t.Fatalf("block[1] = %#v, want the second attempt's reasoning", m.blocks[1])
	}
}

// One response can interleave answer and reasoning: text → reasoning → text.
// The final EventAssistantText replaces the answer, but only the tracked pointer
// is dropped — the earlier answer fragment (now a separate block, because the
// kind switch opened a new one) stays behind and the answer renders twice.
func TestInterleavedAnswerAndReasoningRendersAnswerOnce(t *testing.T) {
	m := makeTestModel()
	m.handleEvent(agent.Event{Kind: agent.EventAssistantDelta, Text: "FIRST"})
	m.handleEvent(agent.Event{Kind: agent.EventReasoningDelta, Text: "THINK"})
	m.handleEvent(agent.Event{Kind: agent.EventAssistantDelta, Text: "SECOND"})
	m.handleEvent(agent.Event{Kind: agent.EventAssistantText, Text: "FIRSTSECOND"})
	m.handleEvent(agent.Event{Kind: agent.EventDone})

	var answers []string
	for _, b := range m.blocks {
		if sb, ok := b.(*streamBlock); ok && !sb.muted {
			answers = append(answers, sb.text)
		}
	}
	if len(answers) != 0 {
		t.Fatalf("stale answer fragments left behind: %v (the answer is rendered twice)", answers)
	}
	if got := strings.Count(m.viewport.View(), "FIRST"); got != 1 {
		t.Fatalf("answer text rendered %d times, want exactly 1", got)
	}
}

// A cancelled or failed turn keeps its partial answer because that text is the
// only copy of it (finishStream's own contract). The next turn's final text must
// not sweep it away: dropStreamText may only remove the *current* turn's answer
// fragments, never a previous turn's leftover.
func TestCancelledTurnPartialAnswerSurvivesTheNextTurn(t *testing.T) {
	m := makeTestModel()
	m.handleEvent(agent.Event{Kind: agent.EventReasoningDelta, Text: "T1-think"})
	m.handleEvent(agent.Event{Kind: agent.EventAssistantDelta, Text: "T1-PARTIAL-ANSWER"})
	m.finishStream() // what sendResultMsg does on esc / provider failure

	m.handleEvent(agent.Event{Kind: agent.EventReasoningDelta, Text: "T2-think"})
	m.handleEvent(agent.Event{Kind: agent.EventAssistantDelta, Text: "T2-stream"})
	m.handleEvent(agent.Event{Kind: agent.EventAssistantText, Text: "T2-FINAL"})
	m.handleEvent(agent.Event{Kind: agent.EventDone})

	if got := strings.Count(m.viewport.View(), "T1-PARTIAL-ANSWER"); got != 1 {
		t.Fatalf("turn 1's partial answer rendered %d times, want exactly 1", got)
	}
	if got := strings.Count(m.viewport.View(), "T2-FINAL"); got != 1 {
		t.Fatalf("turn 2's answer rendered %d times, want exactly 1", got)
	}
}
