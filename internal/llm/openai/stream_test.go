package openai

import (
	"strings"
	"testing"

	"github.com/x-thooh/thooh/internal/llm"
)

const testSSEResponse = `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"9.9 更大"}]}],"usage":{"input_tokens":10,"output_tokens":2}}`

// The reasoning summary is the only reasoning text a consumer can display, and
// it must not be spliced into the answer.
func TestDecodeResponsesStreamEmitsReasoningThenTextDeltas(t *testing.T) {
	stream := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"status":"in_progress"}}`,
		``,
		`event: response.reasoning_summary_text.delta`,
		`data: {"type":"response.reasoning_summary_text.delta","delta":"9.9 是 9.90 "}`,
		``,
		`data: {"type":"response.reasoning_summary_text.delta","delta":"所以更大"}`,
		``,
		`data: {"type":"response.output_text.delta","delta":"9.9 更大"}`,
		``,
		`data: {"type":"response.completed","response":` + testSSEResponse + `}`,
		``,
	}, "\n")

	var got []llm.Delta
	out, err := decodeResponsesStream(strings.NewReader(stream), func(d llm.Delta) { got = append(got, d) })
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := []llm.Delta{
		{Kind: llm.DeltaReasoning, Text: "9.9 是 9.90 "},
		{Kind: llm.DeltaReasoning, Text: "所以更大"},
		{Kind: llm.DeltaText, Text: "9.9 更大"},
	}
	if len(got) != len(want) {
		t.Fatalf("deltas = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("delta %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if out == nil || len(out.Output) != 1 {
		t.Fatalf("assembled response = %#v", out)
	}
}

// A gateway that ignores stream:true answers with one JSON body; it must keep
// working rather than decoding as an empty event stream.
func TestDecodeResponsesStreamAcceptsPlainJSONBody(t *testing.T) {
	out, err := decodeResponsesStream(strings.NewReader(`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"hi"}]}]}`), nil)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Output) != 1 {
		t.Fatalf("output = %#v", out.Output)
	}
}

func TestDecodeResponsesStreamRejectsTruncatedStream(t *testing.T) {
	stream := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"half\"}\n"
	if _, err := decodeResponsesStream(strings.NewReader(stream), nil); err == nil {
		t.Fatal("expected an error for a stream without a terminal event")
	}
}

func TestDecodeResponsesStreamFallsBackToItemDone(t *testing.T) {
	stream := strings.Join([]string{
		`data: {"type":"response.output_item.done","item":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"from items"}]}}`,
		``,
		`data: {"type":"response.completed","response":{"status":"completed","output":[]}}`,
		``,
	}, "\n")
	out, err := decodeResponsesStream(strings.NewReader(stream), nil)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Output) != 1 || out.Output[0].Content[0].Text != "from items" {
		t.Fatalf("output = %#v", out.Output)
	}
}
