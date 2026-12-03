package openai

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/x-thooh/thooh/internal/llm"
)

// maxStreamLineBytes bounds one SSE data line. Deltas are small; a line beyond
// this means the body is not the event stream we think it is.
const maxStreamLineBytes = 8 * 1024 * 1024

// decodeResponsesStream reassembles a Responses SSE stream into the same
// apiResponse the non-streaming endpoint returns, calling onDelta (when
// non-nil) with display text as it arrives.
//
// Content comes from the terminal "response.completed" event when it carries
// the output array (public API shape). The ChatGPT/Codex backend omits output
// from that event, so per-item "response.output_item.done" events are collected
// as a fallback.
//
// A gateway that ignores `stream: true` answers with one plain JSON body; the
// first line tells the two apart, so such a gateway keeps working.
func decodeResponsesStream(r io.Reader, onDelta func(llm.Delta)) (*apiResponse, error) {
	reader := bufio.NewReader(r)
	first, _ := reader.ReadString('\n')
	if !eventStreamLine(first) {
		raw, err := io.ReadAll(io.MultiReader(strings.NewReader(first), reader))
		if err != nil {
			return nil, fmt.Errorf("read: %w", err)
		}
		var out apiResponse
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, fmt.Errorf("decode: %w (body: %s)", err, string(raw))
		}
		return &out, nil
	}

	s := &streamDecoder{onDelta: onDelta}
	if err := s.line(first); err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(reader)
	sc.Buffer(make([]byte, 0, 64*1024), maxStreamLineBytes)
	for sc.Scan() {
		if err := s.line(sc.Text()); err != nil {
			return nil, err
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read stream: %w", err)
	}
	// A dropped connection ends in a clean EOF, so a missing terminal event is
	// the only signal that the response is partial. Without this check a
	// truncated stream would look like a normal end of turn.
	if s.completed == nil {
		return nil, fmt.Errorf("openai: stream ended before the response was complete")
	}
	if len(s.completed.Output) == 0 {
		s.completed.Output = s.items
	}
	return s.completed, nil
}

// eventStreamLine reports whether a line can only belong to an SSE frame. A
// JSON body starts with '{'.
func eventStreamLine(line string) bool {
	line = strings.TrimLeft(line, " ")
	if line == "" {
		return true // an opening heartbeat or blank separator
	}
	return strings.HasPrefix(line, "data:") || strings.HasPrefix(line, "event:") ||
		strings.HasPrefix(line, "id:") || strings.HasPrefix(line, "retry:") ||
		strings.HasPrefix(line, ":")
}

// streamDecoder holds what the events accumulated so far.
type streamDecoder struct {
	onDelta   func(llm.Delta)
	completed *apiResponse
	items     []outputItem
}

func (s *streamDecoder) line(line string) error {
	data, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
	if !ok {
		return nil // event:/id: lines and blank separators carry nothing we need
	}
	data = strings.TrimSpace(data)
	if data == "" || data == "[DONE]" {
		return nil
	}

	var ev struct {
		Type     string          `json:"type"`
		Response json.RawMessage `json:"response"`
		Item     json.RawMessage `json:"item"`
		Delta    string          `json:"delta"`
		Error    *responseError  `json:"error"`
		Message  string          `json:"message"`
	}
	if err := json.Unmarshal([]byte(data), &ev); err != nil {
		return nil // ignore malformed event lines
	}

	switch ev.Type {
	case "response.output_text.delta":
		s.emit(llm.DeltaText, ev.Delta)
	// Summary deltas are what reasoning models expose by default; the raw
	// reasoning_text variant appears when summaries are not requested.
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		s.emit(llm.DeltaReasoning, ev.Delta)
	case "response.output_item.done":
		// Each done event carries one fully-assembled output item; this is the
		// authoritative source of content on the Codex backend.
		var item outputItem
		if err := json.Unmarshal(ev.Item, &item); err == nil {
			item.Raw = append(item.Raw[:0], ev.Item...)
			s.items = append(s.items, item)
		}
	case "response.completed", "response.incomplete":
		var out apiResponse
		if err := json.Unmarshal(ev.Response, &out); err != nil {
			return fmt.Errorf("decode %s: %w", ev.Type, err)
		}
		s.completed = &out
	case "response.failed", "error":
		if ev.Error != nil && ev.Error.Message != "" {
			return fmt.Errorf("openai: %s", ev.Error.Message)
		}
		if ev.Message != "" {
			return fmt.Errorf("openai: %s", ev.Message)
		}
		// response.failed may nest the error inside the response object.
		if len(ev.Response) > 0 {
			var out apiResponse
			if err := json.Unmarshal(ev.Response, &out); err == nil && out.Error != nil {
				return fmt.Errorf("openai: %s", out.Error.Message)
			}
		}
		return fmt.Errorf("openai: request failed")
	}
	return nil
}

func (s *streamDecoder) emit(kind llm.DeltaKind, text string) {
	if s.onDelta != nil && text != "" {
		s.onDelta(llm.Delta{Kind: kind, Text: text})
	}
}
