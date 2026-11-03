package openai

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/owainlewis/neo/internal/llm"
)

func TestToResponse_EmptyRefusalIsNotBlankSuccess(t *testing.T) {
	raw := []byte(`{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"refusal","refusal":""}]}]}`)
	var out apiResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}

	resp, err := toResponse(out)
	if err != nil {
		t.Fatalf("toResponse: %v", err)
	}
	if len(resp.Content) != 1 || resp.Content[0].Type != "text" || resp.Content[0].Text == "" {
		t.Fatalf("empty refusal became blank success: %+v", resp.Content)
	}
}

func TestToResponse_PreservesReasoningItems(t *testing.T) {
	raw := []byte(`{"status":"completed","output":[{"type":"reasoning","id":"rs_1","encrypted_content":"secret"},{"type":"function_call","call_id":"call_1","name":"bash","arguments":"{\"cmd\":\"ls\"}"}]}`)
	var out apiResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}

	resp, err := toResponse(out)
	if err != nil {
		t.Fatalf("toResponse: %v", err)
	}
	if len(resp.Content) != 2 {
		t.Fatalf("expected reasoning + tool use, got %+v", resp.Content)
	}
	if resp.Content[0].Type != "raw" || string(resp.Content[0].Raw) != `{"type":"reasoning","id":"rs_1","encrypted_content":"secret"}` {
		t.Fatalf("reasoning not preserved: %+v", resp.Content[0])
	}
	if resp.Content[1].Type != "tool_use" || resp.Content[1].ID != "call_1" {
		t.Fatalf("tool call not preserved: %+v", resp.Content[1])
	}
}

func TestParallelToolCallsAndResultsPreserveOrder(t *testing.T) {
	raw := []byte(`{"status":"completed","output":[{"type":"function_call","call_id":"call_a","name":"read","arguments":"{\"path\":\"a\"}"},{"type":"function_call","call_id":"call_b","name":"read","arguments":"{\"path\":\"b\"}"}]}`)
	var out apiResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	resp, err := toResponse(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Content) != 2 || resp.Content[0].ID != "call_a" || resp.Content[1].ID != "call_b" {
		t.Fatalf("parallel calls = %#v", resp.Content)
	}
	items := toInput(llm.Request{Messages: []llm.Message{
		{Role: llm.RoleAssistant, Content: resp.Content},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{
			{Type: "tool_result", ToolUseID: "call_a", Content: "A"},
			{Type: "tool_result", ToolUseID: "call_b", Content: "B"},
		}},
	}})
	if len(items) != 4 || items[0].CallID != "call_a" || items[1].CallID != "call_b" || items[2].CallID != "call_a" || items[3].CallID != "call_b" {
		t.Fatalf("parallel wire items = %#v", items)
	}
}

func TestSystemText_FlattensBlocks(t *testing.T) {
	req := llm.Request{SystemBlocks: []llm.SystemBlock{
		{Text: "stable", Cache: true},
		{Text: ""},
		{Text: "dynamic"},
	}}
	if got, want := systemText(req), "stable\n\ndynamic"; got != want {
		t.Fatalf("systemText: got %q want %q", got, want)
	}
}

func TestStopReason_MaxTokensAndCachedUsage(t *testing.T) {
	out := apiResponse{
		Status:            "incomplete",
		IncompleteDetails: &incomplete{Reason: "max_output_tokens"},
		Usage:             &responseUsage{InputTokens: 10, OutputTokens: 2},
	}
	out.Usage.InputTokensDetails = &struct {
		CachedTokens int `json:"cached_tokens"`
	}{CachedTokens: 7}

	resp, err := toResponse(out)
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if resp.StopReason != "max_tokens" {
		t.Fatalf("stop reason: got %q want max_tokens", resp.StopReason)
	}
	if resp.Usage.CacheReadTokens != 7 {
		t.Fatalf("cached tokens: got %d want 7", resp.Usage.CacheReadTokens)
	}
}

func TestToResponseRejectsMalformedToolArguments(t *testing.T) {
	_, err := toResponse(apiResponse{Output: []outputItem{{
		Type:      "function_call",
		CallID:    "call_1",
		Name:      "bash",
		Arguments: `{"command":`,
	}}})
	if err == nil {
		t.Fatal("expected malformed tool arguments to fail")
	}
	if !strings.Contains(err.Error(), "decode tool arguments") || !strings.Contains(err.Error(), "bash") {
		t.Fatalf("unexpected error: %v", err)
	}
}
