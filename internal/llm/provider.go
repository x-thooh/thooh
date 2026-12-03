package llm

import (
	"context"
	"encoding/json"
)

// Role identifies who produced a message: the user, the assistant, or a tool result.
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// ContentBlock is one piece of a message: text, a tool call, a tool result, or an image.
type ContentBlock struct {
	Type      string         `json:"type"`
	Text      string         `json:"text,omitempty"`
	ID        string         `json:"id,omitempty"`
	Name      string         `json:"name,omitempty"`
	Input     map[string]any `json:"input,omitempty"`
	ToolUseID string         `json:"tool_use_id,omitempty"`
	Content   string         `json:"content,omitempty"`
	IsError   bool           `json:"is_error,omitempty"`
	// Raw preserves provider-specific content blocks that must be replayed in
	// later turns but are otherwise opaque to the core agent loop.
	Raw json.RawMessage `json:"raw,omitempty"`
	// Source carries image data for blocks of Type "image". It maps to
	// Anthropic's image source object (base64-encoded bytes + media type).
	Source *ImageSource `json:"source,omitempty"`
}

// ImageSource is the payload for an image content block. Today only base64
// inline data is supported (Type == "base64"); a URL variant can be added
// later without touching callers.
type ImageSource struct {
	Type      string `json:"type"`       // "base64"
	MediaType string `json:"media_type"` // e.g. "image/png"
	Data      string `json:"data"`       // base64-encoded bytes
}

// Message is one turn in the conversation, carrying its content blocks in order.
type Message struct {
	Role    Role           `json:"role"`
	Content []ContentBlock `json:"content"`
	// DisplayText preserves the user's visible invocation when Content contains
	// expanded named-prompt or skill instructions. Provider adapters ignore it;
	// sessions and transcript replay use it instead of exposing prompt bodies.
	DisplayText string `json:"display_text,omitempty"`
}

// ToolSpec describes a tool the model may call, including its JSON input schema.
type ToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"input_schema"`
}

// SystemBlock is one segment of a structured system prompt. Splitting the prompt
// into blocks lets a provider cache the stable prefix (Cache == true) while the
// dynamic tail (git status, project context) varies per session without evicting
// the cached entry. Providers without caching simply concatenate the text.
type SystemBlock struct {
	Text  string
	Cache bool // mark this block as a cache breakpoint (cache it and everything before it)
}

// Request is one completion request: model, system prompt, messages, and tools.
type Request struct {
	Model    string
	System   string
	Messages []Message
	Tools    []ToolSpec
	// SystemBlocks, when non-empty, supersedes System: it carries the system
	// prompt as ordered segments so a provider can place cache breakpoints. The
	// flattened text of SystemBlocks should match System.
	SystemBlocks []SystemBlock
	MaxTokens    int
	// OnDelta, when non-nil, receives display text as the response streams in.
	// It is a progress channel, not a result: the returned Response is still the
	// only authoritative one, so a provider that cannot stream simply never
	// calls it and a consumer that ignores it loses only live feedback. It runs
	// on the request goroutine and must not block.
	OnDelta func(Delta)
}

// DeltaKind separates reasoning from answer text so a consumer can show the
// model thinking without splicing it into the answer.
//
// A kind change inside one stream means the model switched phase: reasoning
// first, then the answer.
type DeltaKind string

const (
	DeltaText      DeltaKind = "text"
	DeltaReasoning DeltaKind = "reasoning"
	// DeltaReset tells the consumer to discard everything it showed for this
	// request: a retried attempt restreams the response from the beginning, so
	// the previous attempt's deltas are not a prefix of this one.
	DeltaReset DeltaKind = "reset"
)

// Delta is one streamed chunk of display text.
type Delta struct {
	Kind DeltaKind
	Text string
}

// Usage reports token accounting for a single completion. Cache fields are
// zero for providers that don't support prompt caching.
//
// The three prompt fields partition the prompt: they never overlap, so the
// total size of the prompt is InputTokens + CacheCreationTokens +
// CacheReadTokens, and each is billed at its own rate. Providers whose APIs
// report the cached counts as a subset of the total must subtract them before
// filling these in.
type Usage struct {
	InputTokens         int `json:"input_tokens"` // prompt tokens neither read from nor written to the cache
	OutputTokens        int `json:"output_tokens"`
	CacheCreationTokens int `json:"cache_creation_tokens"` // tokens written to the cache on this request
	CacheReadTokens     int `json:"cache_read_tokens"`     // tokens served from the cache on this request
}

// PromptTokens is the full size of the prompt the provider received.
func (u Usage) PromptTokens() int {
	return u.InputTokens + u.CacheCreationTokens + u.CacheReadTokens
}

// Response is a provider completion: content blocks, stop reason, and token usage.
type Response struct {
	Content    []ContentBlock
	StopReason string
	Usage      Usage
}

// Provider is the minimal surface every LLM backend implements.
type Provider interface {
	Name() string
	Complete(ctx context.Context, req Request) (*Response, error)
}

// MarshalToolInput renders a tool call's input for the wire. A nil or empty
// map becomes {} rather than null or nothing: every provider requires an
// object on a tool call, and a zero-argument call is a legal call.
func MarshalToolInput(input map[string]any) json.RawMessage {
	if len(input) == 0 {
		return json.RawMessage("{}")
	}
	b, err := json.Marshal(input)
	if err != nil {
		return json.RawMessage("{}")
	}
	return b
}
