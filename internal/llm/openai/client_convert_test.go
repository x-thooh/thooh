package openai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/x-thooh/thooh/internal/llm"
)

func TestComplete_ToolCallRoundTrip(t *testing.T) {
	var captured apiRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&captured)
		w.WriteHeader(200)
		w.Write([]byte(`{"status":"completed","output":[{"type":"function_call","id":"fc_1","call_id":"call_1","name":"bash","arguments":"{\"cmd\":\"ls\"}"}]}`))
	}))
	defer srv.Close()

	req := llm.Request{
		Model:  "m",
		System: "you are thooh",
		Tools: []llm.ToolSpec{{
			Name:        "bash",
			Description: "run a command",
			InputSchema: map[string]any{"type": "object"},
		}},
		Messages: []llm.Message{
			{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: "text", Text: "list files"}}},
		},
	}
	resp, err := newTestClient(srv).Complete(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}

	// Request translation: system -> instructions, one user message input item,
	// and one flat function tool.
	if captured.Instructions != "you are thooh" {
		t.Fatalf("instructions: got %q", captured.Instructions)
	}
	if len(captured.Input) != 1 || captured.Input[0].Type != "message" || captured.Input[0].Role != "user" {
		t.Fatalf("bad outgoing input: %+v", captured.Input)
	}
	if len(captured.Input[0].Content) != 1 || captured.Input[0].Content[0].Type != "input_text" {
		t.Fatalf("bad user content part: %+v", captured.Input[0].Content)
	}
	if len(captured.Tools) != 1 || captured.Tools[0].Name != "bash" || captured.Tools[0].Type != "function" {
		t.Fatalf("bad outgoing tools: %+v", captured.Tools)
	}
	if captured.Store {
		t.Fatalf("store must be false")
	}
	if len(captured.Include) != 1 || captured.Include[0] != "reasoning.encrypted_content" {
		t.Fatalf("encrypted reasoning include missing: %+v", captured.Include)
	}

	// Response translation: function_call -> tool_use, keyed by call_id.
	if resp.StopReason != "tool_use" {
		t.Fatalf("stop reason: got %q want tool_use", resp.StopReason)
	}
	if len(resp.Content) != 1 || resp.Content[0].Type != "tool_use" {
		t.Fatalf("bad content: %+v", resp.Content)
	}
	b := resp.Content[0]
	if b.ID != "call_1" || b.Name != "bash" || b.Input["cmd"] != "ls" {
		t.Fatalf("bad tool_use block: %+v", b)
	}
}

func TestToInput_ReplaysRawReasoningBeforeToolResult(t *testing.T) {
	reasoning := json.RawMessage(`{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"secret"}`)
	req := llm.Request{
		Messages: []llm.Message{
			{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
				{Type: "raw", Raw: reasoning},
				{Type: "tool_use", ID: "call_1", Name: "bash", Input: map[string]any{"cmd": "ls"}},
			}},
			{Role: llm.RoleUser, Content: []llm.ContentBlock{
				{Type: "tool_result", ToolUseID: "call_1", Content: "file.txt"},
			}},
		},
	}

	body, err := json.Marshal(apiRequest{Model: "m", Input: toInput(req), Store: false})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}

	var got struct {
		Input []json.RawMessage `json:"input"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}
	if len(got.Input) != 3 {
		t.Fatalf("expected 3 input items, got %d: %s", len(got.Input), body)
	}
	if string(got.Input[0]) != string(reasoning) {
		t.Fatalf("reasoning item was not replayed verbatim:\n got %s\nwant %s", got.Input[0], reasoning)
	}
}

func TestToInput_ReplaysEncryptedReasoningWithoutSummary(t *testing.T) {
	reasoning := json.RawMessage(`{"type":"reasoning","id":"rs_without_summary","encrypted_content":"secret"}`)
	items := toInput(llm.Request{Messages: []llm.Message{{
		Role: llm.RoleAssistant,
		Content: []llm.ContentBlock{{
			Type: "raw",
			Raw:  reasoning,
		}},
	}}})

	if len(items) != 1 || string(items[0].Raw) != string(reasoning) {
		t.Fatalf("encrypted reasoning without summary was not replayed: %+v", items)
	}
}

func TestToInput_SkipsUnencryptedReasoning(t *testing.T) {
	req := llm.Request{
		Messages: []llm.Message{
			{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
				{Type: "raw", Raw: json.RawMessage(`{"type":"reasoning","id":"rs_legacy"}`)},
				{Type: "tool_use", ID: "call_1", Name: "bash", Input: map[string]any{"cmd": "ls"}},
			}},
			{Role: llm.RoleUser, Content: []llm.ContentBlock{
				{Type: "tool_result", ToolUseID: "call_1", Content: "file.txt"},
			}},
		},
	}

	items := toInput(req)
	if len(items) != 2 {
		t.Fatalf("expected legacy reasoning to be skipped, got %d items: %+v", len(items), items)
	}
	if items[0].Type != "function_call" || items[0].CallID != "call_1" {
		t.Fatalf("tool call should remain after skipping reasoning: %+v", items[0])
	}
	if items[1].Type != "function_call_output" || items[1].CallID != "call_1" {
		t.Fatalf("tool result should remain after skipping reasoning: %+v", items[1])
	}
}

func TestToInput_SkipsForeignAndMalformedRawItems(t *testing.T) {
	req := llm.Request{
		Messages: []llm.Message{
			{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
				{Type: "raw", Raw: json.RawMessage(`{"type":"thinking","thinking":"anthropic-private"}`)},
				{Type: "raw", Raw: json.RawMessage(`{"thought":true,"thoughtSignature":"gemini-private"}`)},
				{Type: "raw", Raw: json.RawMessage(`{"type":"reasoning"`)},
				{Type: "raw", Raw: json.RawMessage(`{"type":"reasoning","summary":[],"encrypted_content":"secret"}`)},
				{Type: "raw", Raw: json.RawMessage(`{"type":"reasoning","id":"rs_null_summary","summary":null,"encrypted_content":"secret"}`)},
				{Type: "raw", Raw: json.RawMessage(`{"type":"reasoning","id":"rs_object_summary","summary":{},"encrypted_content":"secret"}`)},
				{Type: "raw", Raw: json.RawMessage(`{"type":"reasoning","id":123,"summary":[],"encrypted_content":"secret"}`)},
				{Type: "raw", Raw: json.RawMessage(`{"type":"reasoning","encrypted_content":123}`)},
				{Type: "text", Text: "I will check."},
				{Type: "tool_use", ID: "call_1", Name: "bash", Input: map[string]any{"cmd": "pwd"}},
			}},
			{Role: llm.RoleUser, Content: []llm.ContentBlock{
				{Type: "tool_result", ToolUseID: "call_1", Content: "/repo"},
			}},
		},
	}

	items := toInput(req)
	if len(items) != 3 {
		t.Fatalf("expected only provider-neutral history, got %d items: %+v", len(items), items)
	}
	if items[0].Type != "message" || len(items[0].Content) != 1 || items[0].Content[0].Text != "I will check." {
		t.Fatalf("assistant text was not preserved: %+v", items[0])
	}
	if items[1].Type != "function_call" || items[1].CallID != "call_1" {
		t.Fatalf("tool call was not preserved: %+v", items[1])
	}
	if items[2].Type != "function_call_output" || items[2].CallID != "call_1" || items[2].Output != "/repo" {
		t.Fatalf("tool result was not preserved: %+v", items[2])
	}
}

func TestToInput_PreservesAssistantItemOrder(t *testing.T) {
	req := llm.Request{
		Messages: []llm.Message{
			{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
				{Type: "text", Text: "I will check."},
				{Type: "tool_use", ID: "call_1", Name: "bash", Input: map[string]any{"cmd": "ls"}},
				{Type: "text", Text: "Done."},
			}},
			{Role: llm.RoleUser, Content: []llm.ContentBlock{
				{Type: "tool_result", ToolUseID: "call_1", Content: "file.txt"},
			}},
		},
	}

	items := toInput(req)
	if len(items) != 4 {
		t.Fatalf("expected 4 input items, got %d: %+v", len(items), items)
	}
	if items[0].Type != "message" || items[0].Content[0].Text != "I will check." {
		t.Fatalf("assistant preamble not first: %+v", items[0])
	}
	if items[1].Type != "function_call" || items[1].CallID != "call_1" {
		t.Fatalf("tool call not second: %+v", items[1])
	}
	if items[2].Type != "message" || items[2].Content[0].Text != "Done." {
		t.Fatalf("assistant follow-up not third: %+v", items[2])
	}
	if items[3].Type != "function_call_output" || items[3].CallID != "call_1" {
		t.Fatalf("tool result not fourth: %+v", items[3])
	}
}

func TestToInput_ToolUseAndResult(t *testing.T) {
	req := llm.Request{
		Messages: []llm.Message{
			{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
				{Type: "tool_use", ID: "call_1", Name: "bash", Input: map[string]any{"cmd": "ls"}},
			}},
			{Role: llm.RoleUser, Content: []llm.ContentBlock{
				{Type: "tool_result", ToolUseID: "call_1", Content: "file.txt"},
			}},
		},
	}
	items := toInput(req)
	if len(items) != 2 {
		t.Fatalf("expected 2 input items, got %d: %+v", len(items), items)
	}
	if items[0].Type != "function_call" || items[0].CallID != "call_1" || items[0].Name != "bash" {
		t.Fatalf("bad function_call item: %+v", items[0])
	}
	if items[0].Arguments != `{"cmd":"ls"}` {
		t.Fatalf("bad arguments: %q", items[0].Arguments)
	}
	if items[1].Type != "function_call_output" || items[1].CallID != "call_1" || items[1].Output != "file.txt" {
		t.Fatalf("bad function_call_output item: %+v", items[1])
	}
}

// TestToInput_EmptyToolOutputStillSerialized guards against the Responses API
// 400 "Missing required parameter: 'input[N].output'": a tool that produces no
// output must still emit an "output" field on its function_call_output item.
func TestToInput_EmptyToolOutputStillSerialized(t *testing.T) {
	req := llm.Request{Messages: []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{
			{Type: "tool_result", ToolUseID: "call_1", Content: ""},
		}},
	}}

	items := toInput(req)
	if len(items) != 1 || items[0].Type != "function_call_output" {
		t.Fatalf("want 1 function_call_output, got %+v", items)
	}
	b, err := json.Marshal(items[0])
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["output"]; !ok {
		t.Fatalf("function_call_output must include 'output' even when empty; got %s", b)
	}
}

func TestToInput_ImageBecomesInputImage(t *testing.T) {
	req := llm.Request{
		Messages: []llm.Message{
			{Role: llm.RoleUser, Content: []llm.ContentBlock{
				{Type: "image", Source: &llm.ImageSource{Type: "base64", MediaType: "image/png", Data: "QUJD"}},
				{Type: "text", Text: "what is this"},
			}},
		},
	}
	items := toInput(req)
	if len(items) != 1 || items[0].Type != "message" || len(items[0].Content) != 2 {
		t.Fatalf("bad image input: %+v", items)
	}
	if items[0].Content[0].Type != "input_image" || items[0].Content[0].ImageURL != "data:image/png;base64,QUJD" {
		t.Fatalf("bad image part: %+v", items[0].Content[0])
	}
}
