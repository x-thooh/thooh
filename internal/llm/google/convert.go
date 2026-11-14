package google

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/x-thooh/thooh/internal/llm"
)

func buildRequest(req llm.Request) request {
	out := request{Contents: toContents(req.Messages), Tools: toTools(req.Tools)}
	if system := systemText(req); system != "" {
		out.SystemInstruction = &content{Parts: []part{{Text: system}}}
	}
	if req.MaxTokens > 0 {
		out.GenerationConfig = &generationConfig{MaxOutputTokens: req.MaxTokens}
	}
	return out
}

func systemText(req llm.Request) string {
	if len(req.SystemBlocks) == 0 {
		return req.System
	}
	var b strings.Builder
	for _, blk := range req.SystemBlocks {
		if blk.Text == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(blk.Text)
	}
	return b.String()
}

func toContents(messages []llm.Message) []content {
	out := make([]content, 0, len(messages))
	toolRefs := map[string]toolRef{}
	for _, m := range messages {
		parts := toParts(m.Content, toolRefs)
		if len(parts) == 0 {
			continue
		}
		role := "user"
		if m.Role == llm.RoleAssistant {
			role = "model"
		}
		out = append(out, content{Role: role, Parts: parts})
	}
	return out
}

type toolRef struct {
	name   string
	wireID string
}

func toParts(blocks []llm.ContentBlock, toolRefs map[string]toolRef) []part {
	parts := make([]part, 0, len(blocks))
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if b.Text != "" {
				if p, ok := replayPart(b); ok && p.Text == b.Text {
					parts = append(parts, p)
				} else {
					parts = append(parts, part{Text: b.Text})
				}
			}
		case "image":
			if b.Source != nil && b.Source.Data != "" {
				parts = append(parts, part{InlineData: &inlineData{MimeType: b.Source.MediaType, Data: b.Source.Data}})
			}
		case "tool_use":
			wireID := b.ID
			if p, ok := replayPart(b); ok && p.FunctionCall != nil && p.FunctionCall.Name == b.Name {
				if p.FunctionCall.Args == nil {
					// Gemini omits args on a zero-argument call; args is
					// required on replay, so send {} rather than nothing.
					p = withEmptyArgs(p)
				}
				parts = append(parts, p)
				wireID = p.FunctionCall.ID
			} else {
				args := b.Input
				if args == nil {
					args = map[string]any{}
				}
				parts = append(parts, part{FunctionCall: &functionCall{ID: b.ID, Name: b.Name, Args: args}})
			}
			toolRefs[b.ID] = toolRef{name: b.Name, wireID: wireID}
		case "tool_result":
			name := b.Name
			wireID := b.ToolUseID
			if ref, ok := toolRefs[b.ToolUseID]; ok {
				if name == "" {
					name = ref.name
				}
				wireID = ref.wireID
			}
			if name == "" {
				name = b.ToolUseID
			}
			response := map[string]any{"output": b.Content}
			if b.IsError {
				response = map[string]any{"error": b.Content}
			}
			parts = append(parts, part{FunctionResponse: &functionResponse{ID: wireID, Name: name, Response: response}})
		case "raw":
			if p, ok := replayPart(b); ok {
				parts = append(parts, p)
			}
		}
	}
	return parts
}

// withEmptyArgs sets functionCall.args to {} on a preserved part. The raw
// bytes are patched rather than dropped so any opaque fields Gemini attached
// to the call are still replayed verbatim.
func withEmptyArgs(p part) part {
	p.FunctionCall.Args = map[string]any{}
	if len(p.Raw) == 0 {
		return p
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(p.Raw, &raw); err != nil {
		p.Raw = nil
		return p
	}
	var call map[string]json.RawMessage
	if err := json.Unmarshal(raw["functionCall"], &call); err != nil {
		p.Raw = nil
		return p
	}
	call["args"] = json.RawMessage("{}")
	callBytes, err := json.Marshal(call)
	if err != nil {
		p.Raw = nil
		return p
	}
	raw["functionCall"] = callBytes
	patched, err := json.Marshal(raw)
	if err != nil {
		p.Raw = nil
		return p
	}
	p.Raw = patched
	return p
}

// replayPart accepts Gemini thought metadata and raw function-call parts. The
// latter preserves unsigned calls in a parallel response without turning Thooh's
// synthetic internal IDs into Gemini wire IDs.
func replayPart(b llm.ContentBlock) (part, bool) {
	if len(b.Raw) == 0 {
		return part{}, false
	}
	var p part
	if err := json.Unmarshal(b.Raw, &p); err != nil {
		return part{}, false
	}
	if b.Type == "tool_use" && p.FunctionCall != nil {
		return p, true
	}
	if !p.Thought && p.ThoughtSignature == "" {
		return part{}, false
	}
	return p, true
}

func toTools(specs []llm.ToolSpec) []tool {
	if len(specs) == 0 {
		return nil
	}
	decls := make([]functionDeclaration, 0, len(specs))
	for _, s := range specs {
		decls = append(decls, functionDeclaration{Name: s.Name, Description: s.Description, Parameters: s.InputSchema})
	}
	return []tool{{FunctionDeclarations: decls}}
}

func toLLMResponse(out response) (*llm.Response, error) {
	if out.Error != nil {
		return nil, fmt.Errorf("google: %s", out.Error.Message)
	}
	if len(out.Candidates) == 0 {
		if out.PromptFeedback != nil && out.PromptFeedback.BlockReason != "" {
			return nil, fmt.Errorf("google: prompt blocked with %s", out.PromptFeedback.BlockReason)
		}
		return nil, fmt.Errorf("google: no candidates returned")
	}
	cand := out.Candidates[0]
	if cand.FinishReason != "" && cand.FinishReason != "STOP" && cand.FinishReason != "MAX_TOKENS" {
		if cand.FinishMessage != "" {
			return nil, fmt.Errorf("google: generation stopped with %s: %s", cand.FinishReason, cand.FinishMessage)
		}
		return nil, fmt.Errorf("google: generation stopped with %s", cand.FinishReason)
	}
	blocks := make([]llm.ContentBlock, 0, len(cand.Content.Parts))
	missingIDs := map[string]int{}
	for _, p := range cand.Content.Parts {
		raw := preservedPart(p)
		if p.Thought && p.FunctionCall == nil {
			blocks = append(blocks, llm.ContentBlock{Type: "raw", Raw: raw})
			continue
		}
		if p.Text != "" {
			blocks = append(blocks, llm.ContentBlock{Type: "text", Text: p.Text, Raw: raw})
		}
		if p.FunctionCall != nil {
			id := p.FunctionCall.ID
			if id == "" {
				missingIDs[p.FunctionCall.Name]++
				id = p.FunctionCall.Name
				if n := missingIDs[p.FunctionCall.Name]; n > 1 {
					id = fmt.Sprintf("%s_%d", id, n)
				}
			}
			input := p.FunctionCall.Args
			if input == nil {
				input = map[string]any{}
			}
			blocks = append(blocks, llm.ContentBlock{Type: "tool_use", ID: id, Name: p.FunctionCall.Name, Input: input, Raw: raw})
		}
		if p.Text == "" && p.FunctionCall == nil && len(raw) > 0 {
			blocks = append(blocks, llm.ContentBlock{Type: "raw", Raw: raw})
		}
	}
	resp := &llm.Response{Content: blocks, StopReason: stopReason(cand)}
	if out.Usage != nil {
		resp.Usage = llm.Usage{
			// promptTokenCount includes cachedContentTokenCount; llm.Usage
			// partitions them, so take the cached count back out.
			InputTokens:     max(0, out.Usage.PromptTokenCount-out.Usage.CachedTokenCount),
			OutputTokens:    out.Usage.CandidatesTokenCount + out.Usage.ThoughtsTokenCount,
			CacheReadTokens: out.Usage.CachedTokenCount,
		}
	}
	return resp, nil
}

func preservedPart(p part) json.RawMessage {
	if p.FunctionCall == nil && !p.Thought && p.ThoughtSignature == "" {
		return nil
	}
	return append(json.RawMessage(nil), p.Raw...)
}

func stopReason(c candidate) string {
	for _, p := range c.Content.Parts {
		if p.FunctionCall != nil {
			return "tool_use"
		}
	}
	if c.FinishReason == "MAX_TOKENS" {
		return "max_tokens"
	}
	return "end_turn"
}
