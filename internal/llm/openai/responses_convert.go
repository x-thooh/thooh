package openai

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/x-thooh/thooh/internal/llm"
)

// --- translation: llm.Request -> Responses ----------------------------------

// systemText flattens the request's system prompt into the `instructions`
// field. The Responses API has a single instructions string rather than
// cache-breakpoint blocks, so SystemBlocks are concatenated.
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

// toInput converts thooh's content-block messages into Responses input items.
// Assistant tool_use blocks and user tool_result blocks become top-level
// function_call / function_call_output items; text and images become message
// items with the role-appropriate content parts.
func toInput(req llm.Request) []inputItem {
	out := make([]inputItem, 0, len(req.Messages))
	for _, m := range req.Messages {
		switch m.Role {
		case llm.RoleAssistant:
			var parts []contentPart
			flushMessage := func() {
				if len(parts) == 0 {
					return
				}
				out = append(out, inputItem{Type: "message", Role: "assistant", Content: parts})
				parts = nil
			}
			for _, b := range m.Content {
				switch b.Type {
				case "text":
					if b.Text != "" {
						parts = append(parts, contentPart{Type: "output_text", Text: b.Text})
					}
				case "tool_use":
					flushMessage()
					out = append(out, inputItem{
						Type:      "function_call",
						CallID:    b.ID,
						Name:      b.Name,
						Arguments: string(llm.MarshalToolInput(b.Input)),
					})
				case "raw":
					if len(b.Raw) > 0 && replayableRawItem(b.Raw) {
						flushMessage()
						out = append(out, inputItem{Type: "raw", Raw: b.Raw})
					}
				}
			}
			flushMessage()

		case llm.RoleUser, llm.RoleTool:
			// A user message may carry tool_result blocks (the agent records tool
			// outputs on a user-role message) and/or plain text and images.
			var parts []contentPart
			for _, b := range m.Content {
				switch b.Type {
				case "tool_result":
					out = append(out, inputItem{
						Type:   "function_call_output",
						CallID: b.ToolUseID,
						Output: b.Content,
					})
				case "text":
					if b.Text != "" {
						parts = append(parts, contentPart{Type: "input_text", Text: b.Text})
					}
				case "image":
					if b.Source != nil && b.Source.Data != "" {
						parts = append(parts, contentPart{
							Type:     "input_image",
							ImageURL: "data:" + b.Source.MediaType + ";base64," + b.Source.Data,
						})
					}
				}
			}
			if len(parts) > 0 {
				out = append(out, inputItem{Type: "message", Role: "user", Content: parts})
			}
		}
	}
	return out
}

func toAPITools(tools []llm.ToolSpec) []apiTool {
	if len(tools) == 0 {
		return nil
	}
	out := make([]apiTool, 0, len(tools))
	for _, t := range tools {
		out = append(out, apiTool{
			Type:        "function",
			Name:        t.Name,
			Description: t.Description,
			Parameters:  t.InputSchema,
		})
	}
	return out
}

// --- translation: Responses -> llm.Response ---------------------------------

func toResponse(out apiResponse) (*llm.Response, error) {
	if out.Error != nil {
		return nil, fmt.Errorf("openai: %s", out.Error.Message)
	}

	var content []llm.ContentBlock
	sawToolCall := false
	for _, item := range out.Output {
		switch item.Type {
		case "message":
			var text strings.Builder
			for _, p := range item.Content {
				switch p.Type {
				case "output_text":
					text.WriteString(p.Text)
				case "refusal":
					if p.Refusal != "" {
						text.WriteString(p.Refusal)
					} else {
						text.WriteString("The model refused to provide a response.")
					}
				}
			}
			if text.Len() > 0 {
				content = append(content, llm.ContentBlock{Type: "text", Text: text.String()})
			}
		case "function_call":
			sawToolCall = true
			input := map[string]any{}
			if item.Arguments != "" {
				if err := json.Unmarshal([]byte(item.Arguments), &input); err != nil {
					return nil, fmt.Errorf("openai: decode tool arguments for %s: %w", item.Name, err)
				}
			}
			content = append(content, llm.ContentBlock{
				Type:  "tool_use",
				ID:    item.CallID,
				Name:  item.Name,
				Input: input,
			})
		case "reasoning":
			if len(item.Raw) > 0 {
				content = append(content, llm.ContentBlock{Type: "raw", Raw: item.Raw})
			}
		}
		// Other item types are ignored: thooh only understands text and tools, plus
		// opaque reasoning items that must be replayed for stateless Responses API
		// conversations on reasoning models.
	}

	return &llm.Response{
		Content:    content,
		StopReason: stopReason(out, sawToolCall),
		Usage:      toUsage(out.Usage),
	}, nil
}

// stopReason normalizes the Responses status into thooh's stop-reason vocabulary
// (which mirrors Anthropic's). The agent loop keys off "tool_use".
func stopReason(out apiResponse, sawToolCall bool) string {
	if sawToolCall {
		return "tool_use"
	}
	if out.Status == "incomplete" && out.IncompleteDetails != nil &&
		out.IncompleteDetails.Reason == "max_output_tokens" {
		return "max_tokens"
	}
	return "end_turn"
}

func toUsage(u *responseUsage) llm.Usage {
	if u == nil {
		return llm.Usage{}
	}
	usage := llm.Usage{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens}
	if u.InputTokensDetails != nil {
		// The Responses API reports cached tokens as a subset of input_tokens.
		// llm.Usage partitions them, so take the cached count back out.
		usage.CacheReadTokens = u.InputTokensDetails.CachedTokens
		usage.InputTokens = max(0, usage.InputTokens-usage.CacheReadTokens)
	}
	return usage
}
