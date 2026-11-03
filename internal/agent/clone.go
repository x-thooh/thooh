package agent

import (
	"encoding/json"

	"github.com/owainlewis/neo/internal/llm"
)

func addUsage(a, b llm.Usage) llm.Usage {
	return llm.Usage{
		InputTokens:         a.InputTokens + b.InputTokens,
		OutputTokens:        a.OutputTokens + b.OutputTokens,
		CacheCreationTokens: a.CacheCreationTokens + b.CacheCreationTokens,
		CacheReadTokens:     a.CacheReadTokens + b.CacheReadTokens,
	}
}

func cloneMessages(in []llm.Message) []llm.Message {
	if len(in) == 0 {
		return nil
	}
	out := make([]llm.Message, len(in))
	for i, msg := range in {
		out[i].Role = msg.Role
		out[i].Content = cloneContentBlocks(msg.Content)
		out[i].DisplayText = msg.DisplayText
	}
	return out
}

func cloneContentBlocks(in []llm.ContentBlock) []llm.ContentBlock {
	if len(in) == 0 {
		return nil
	}
	out := make([]llm.ContentBlock, len(in))
	for i, block := range in {
		out[i] = cloneContentBlock(block)
	}
	return out
}

// cloneContentBlock isolates every mutable field. Raw is a byte slice and
// Source is a pointer, so copying the struct alone would leave both shared.
func cloneContentBlock(block llm.ContentBlock) llm.ContentBlock {
	out := block
	out.Input = cloneInput(block.Input)
	if block.Raw != nil {
		out.Raw = append(json.RawMessage(nil), block.Raw...)
	}
	if block.Source != nil {
		source := *block.Source
		out.Source = &source
	}
	return out
}

// cloneInput deep-copies a tool input so the copy shares nothing mutable with
// the original. Ownership of JSON-like values is the rule the transcript
// depends on: a provider response's input map ends up in the assistant message
// committed to the transcript, so anything handed the same map could corrupt a
// turn that has already happened.
func cloneInput(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneValue(v)
	}
	return out
}

// cloneValue copies the JSON value types a decoded tool input can contain.
// Everything else is immutable (strings, numbers, bools) or something a tool
// schema cannot produce, so it is returned as-is rather than reflected over.
// A recursive copy beats a JSON round trip here: it allocates only what the
// payload actually contains and cannot fail.
func cloneValue(v any) any {
	switch value := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(value))
		for k, elem := range value {
			out[k] = cloneValue(elem)
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, elem := range value {
			out[i] = cloneValue(elem)
		}
		return out
	default:
		return v
	}
}
