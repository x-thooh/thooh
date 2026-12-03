package agent

import (
	"strings"

	"github.com/x-thooh/thooh/internal/llm"
)

// streamChunkBytes is how much streamed text is gathered before it becomes an
// event. Every event costs the consumer a transcript repaint, so a per-token
// event would repaint thousands of times per answer for no visible gain; a
// handful of characters per repaint already reads as live typing.
const streamChunkBytes = 64

// streamText turns provider deltas into progress events.
type streamText struct {
	emit func(Event)
	kind llm.DeltaKind
	text strings.Builder
}

// push adds one delta, flushing when the chunk is big enough or the model
// switched from reasoning to answer text.
func (s *streamText) push(d llm.Delta) {
	if d.Kind == llm.DeltaReset {
		s.text.Reset()
		s.emit(Event{Kind: EventStreamReset})
		return
	}
	if d.Kind != s.kind {
		s.flush()
		s.kind = d.Kind
	}
	s.text.WriteString(d.Text)
	if s.text.Len() >= streamChunkBytes {
		s.flush()
	}
}

// flush emits whatever text is buffered.
func (s *streamText) flush() {
	if s.text.Len() == 0 {
		return
	}
	kind := EventAssistantDelta
	if s.kind == llm.DeltaReasoning {
		kind = EventReasoningDelta
	}
	s.emit(Event{Kind: kind, Text: s.text.String()})
	s.text.Reset()
}
