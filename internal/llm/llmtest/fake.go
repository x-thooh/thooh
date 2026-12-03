// Package llmtest provides test doubles for the llm.Provider interface.
package llmtest

import (
	"context"
	"fmt"

	"github.com/x-thooh/thooh/internal/llm"
)

// FakeProvider returns scripted responses in order. Useful for driving the
// agent through multi-turn scenarios in tests.
type FakeProvider struct {
	Responses []llm.Response
	Calls     []llm.Request
	idx       int
	// Deltas, when set, is played into req.OnDelta before the scripted response
	// is returned — the way a streaming provider behaves. It lets a test prove
	// the loop actually forwards provider deltas as agent events.
	Deltas []llm.Delta
}

// Name reports the provider name used in config and error messages.
func (f *FakeProvider) Name() string { return "fake" }

// Complete records the request and returns the next scripted response.
func (f *FakeProvider) Complete(_ context.Context, req llm.Request) (*llm.Response, error) {
	f.Calls = append(f.Calls, req)
	if req.OnDelta != nil {
		for _, d := range f.Deltas {
			req.OnDelta(d)
		}
	}
	if f.idx >= len(f.Responses) {
		return nil, fmt.Errorf("fake: no scripted response for call %d", f.idx+1)
	}
	r := f.Responses[f.idx]
	f.idx++
	return &r, nil
}

// Text builds a single-text-block response that ends the turn.
func Text(s string) llm.Response {
	return llm.Response{
		Content:    []llm.ContentBlock{{Type: "text", Text: s}},
		StopReason: "end_turn",
	}
}

// ToolUse builds a response with one tool_use block.
func ToolUse(id, name string, input map[string]any) llm.Response {
	return llm.Response{
		Content:    []llm.ContentBlock{{Type: "tool_use", ID: id, Name: name, Input: input}},
		StopReason: "tool_use",
	}
}
