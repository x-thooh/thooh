package openai

import (
	"encoding/json"

	"github.com/x-thooh/thooh/internal/llm"
)

// DefaultModel is used when an API-key request carries no model.
const DefaultModel = "gpt-6.1-sol"

// --- wire types -------------------------------------------------------------

// apiRequest is the Responses API request body. Store is always false: thooh is
// stateless and replays the full transcript each turn, so there is nothing to
// persist server-side. Stream is set per-transport.
type apiRequest struct {
	Model           string      `json:"model"`
	Instructions    string      `json:"instructions,omitempty"`
	Input           []inputItem `json:"input"`
	Tools           []apiTool   `json:"tools,omitempty"`
	ToolChoice      string      `json:"tool_choice,omitempty"`
	MaxOutputTokens int         `json:"max_output_tokens,omitempty"`
	Include         []string    `json:"include,omitempty"`
	Store           bool        `json:"store"`
	Stream          bool        `json:"stream,omitempty"`
}

func buildAPIRequest(req llm.Request, model string, stream bool, toolChoice string, requireInstructions bool) apiRequest {
	instructions := systemText(req)
	if requireInstructions && instructions == "" {
		instructions = "You are a helpful assistant."
	}
	return apiRequest{
		Model:           model,
		Instructions:    instructions,
		Input:           toInput(req),
		Tools:           toAPITools(req.Tools),
		ToolChoice:      toolChoice,
		MaxOutputTokens: req.MaxTokens,
		Include:         []string{"reasoning.encrypted_content"},
		Store:           false,
		Stream:          stream,
	}
}

// inputItem is one entry in the Responses `input` array. Unlike Chat
// Completions, tool calls and their outputs are top-level items, not fields
// nested inside a message — hence the discriminated shape.
type inputItem struct {
	Type string `json:"type"` // "message" | "function_call" | "function_call_output" | provider-specific

	// Raw is an opaque provider-specific Responses item (for example,
	// reasoning). When present, it is marshaled verbatim so stateless
	// conversations can replay items the API requires but thooh does not interpret.
	Raw json.RawMessage `json:"-"`

	// type == "message"
	Role    string        `json:"role,omitempty"` // user | assistant
	Content []contentPart `json:"content,omitempty"`

	// type == "function_call"
	CallID    string `json:"call_id,omitempty"`
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"` // JSON-encoded string

	// type == "function_call_output"
	Output string `json:"output,omitempty"`
}

// contentPart is a piece of a message's content. User messages carry
// input_text/input_image; assistant messages carry output_text (echoed back
// from a prior turn).
type contentPart struct {
	Type     string `json:"type"` // input_text | output_text | input_image
	Text     string `json:"text,omitempty"`
	ImageURL string `json:"image_url,omitempty"` // input_image: a data: URL
}

// MarshalJSON replays a preserved item verbatim, or encodes the struct.
func (i inputItem) MarshalJSON() ([]byte, error) {
	if len(i.Raw) > 0 {
		return i.Raw, nil
	}
	type alias inputItem
	if i.Type == "function_call_output" {
		// The Responses API requires `output` on every function_call_output
		// item. The struct tag carries omitempty (so it stays absent on message
		// and function_call items), but a tool that produces no output would
		// then be dropped here and rejected with a 400
		// (missing_required_parameter: input[N].output). Emit it explicitly —
		// the shallower field shadows the embedded omitempty one.
		return json.Marshal(struct {
			alias
			Output string `json:"output"`
		}{alias(i), i.Output})
	}
	return json.Marshal(alias(i))
}

func replayableRawItem(raw json.RawMessage) bool {
	var meta struct {
		Type             string          `json:"type"`
		ID               string          `json:"id"`
		Summary          json.RawMessage `json:"summary"`
		EncryptedContent string          `json:"encrypted_content"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return false
	}
	if meta.Type != "reasoning" || meta.ID == "" || meta.EncryptedContent == "" {
		return false
	}
	if len(meta.Summary) == 0 {
		return true
	}
	var summary []json.RawMessage
	return json.Unmarshal(meta.Summary, &summary) == nil && summary != nil
}

// apiTool is a Responses tool. Note the flat shape (name/description/parameters
// at the top level), unlike Chat Completions which nests them under "function".
type apiTool struct {
	Type        string         `json:"type"` // always "function"
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

// apiResponse is the (non-streaming) Responses result, and is also the payload
// carried by the terminal "response.completed" streaming event — so the Codex
// client reuses this type and toResponse to assemble its blocking result.
type apiResponse struct {
	Status            string         `json:"status"`
	Output            []outputItem   `json:"output"`
	IncompleteDetails *incomplete    `json:"incomplete_details,omitempty"`
	Usage             *responseUsage `json:"usage,omitempty"`
	Error             *responseError `json:"error,omitempty"`
}

// UnmarshalJSON decodes the output items, keeping each item's raw JSON.
func (r *apiResponse) UnmarshalJSON(data []byte) error {
	type wire struct {
		Status            string            `json:"status"`
		Output            []json.RawMessage `json:"output"`
		IncompleteDetails *incomplete       `json:"incomplete_details,omitempty"`
		Usage             *responseUsage    `json:"usage,omitempty"`
		Error             *responseError    `json:"error,omitempty"`
	}
	var w wire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	r.Status = w.Status
	r.IncompleteDetails = w.IncompleteDetails
	r.Usage = w.Usage
	r.Error = w.Error
	r.Output = make([]outputItem, 0, len(w.Output))
	for _, raw := range w.Output {
		var item outputItem
		if err := json.Unmarshal(raw, &item); err != nil {
			return err
		}
		item.Raw = append(item.Raw[:0], raw...)
		r.Output = append(r.Output, item)
	}
	return nil
}

type incomplete struct {
	Reason string `json:"reason"`
}

type responseError struct {
	Message string `json:"message"`
}

type responseUsage struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	InputTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details,omitempty"`
}

// outputItem is one entry in the response `output` array.
type outputItem struct {
	Type    string          `json:"type"` // message | function_call | reasoning | ...
	Raw     json.RawMessage `json:"-"`
	Role    string          `json:"role"`
	Content []struct {
		Type    string `json:"type"` // output_text | refusal
		Text    string `json:"text"`
		Refusal string `json:"refusal"`
	} `json:"content"`

	// type == "function_call"
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}
