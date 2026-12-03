package agent

import (
	"strings"
	"testing"

	"github.com/x-thooh/thooh/internal/llm"
)

func collectDeltas(deltas ...llm.Delta) ([]Event, *streamText) {
	var got []Event
	s := &streamText{emit: func(e Event) { got = append(got, e) }}
	for _, d := range deltas {
		s.push(d)
	}
	s.flush()
	return got, s
}

func TestStreamTextFlushesOnKindChange(t *testing.T) {
	got, _ := collectDeltas(
		llm.Delta{Kind: llm.DeltaReasoning, Text: "thinking"},
		llm.Delta{Kind: llm.DeltaText, Text: "answer"},
	)
	want := []Event{
		{Kind: EventReasoningDelta, Text: "thinking"},
		{Kind: EventAssistantDelta, Text: "answer"},
	}
	if len(got) != len(want) {
		t.Fatalf("events = %+v, want %+v", got, want)
	}
	for i := range want {
		// Event carries a map of tool args, so compare the fields under test.
		if got[i].Kind != want[i].Kind || got[i].Text != want[i].Text {
			t.Fatalf("event %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// One event per token would repaint the transcript per token, so a burst of
// same-kind deltas has to arrive as chunks.
func TestStreamTextCoalescesUntilTheChunkIsBigEnough(t *testing.T) {
	token := strings.Repeat("a", 10)
	if streamChunkBytes/len(token) < 3 {
		t.Fatalf("chunk threshold %d is too small for this test", streamChunkBytes)
	}
	got, _ := collectDeltas(
		llm.Delta{Kind: llm.DeltaText, Text: token},
		llm.Delta{Kind: llm.DeltaText, Text: token},
		llm.Delta{Kind: llm.DeltaText, Text: token},
	)
	if len(got) != 1 {
		t.Fatalf("events = %+v, want one coalesced chunk", got)
	}
	if got[0].Text != token+token+token {
		t.Fatalf("chunk = %q", got[0].Text)
	}
}

func TestStreamTextResetDropsPendingText(t *testing.T) {
	got, _ := collectDeltas(
		llm.Delta{Kind: llm.DeltaText, Text: "attempt one"},
		llm.Delta{Kind: llm.DeltaReset},
		llm.Delta{Kind: llm.DeltaText, Text: "attempt two"},
	)
	want := []Event{
		{Kind: EventStreamReset},
		{Kind: EventAssistantDelta, Text: "attempt two"},
	}
	if len(got) != len(want) {
		t.Fatalf("events = %+v, want %+v", got, want)
	}
	for i := range want {
		// Event carries a map of tool args, so compare the fields under test.
		if got[i].Kind != want[i].Kind || got[i].Text != want[i].Text {
			t.Fatalf("event %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}
