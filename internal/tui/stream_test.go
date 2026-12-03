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
	if got := m.blocks[0].(*streamBlock).text; !strings.Contains(got, "half an ans") {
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
