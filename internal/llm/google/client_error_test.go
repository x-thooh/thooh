package google

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/owainlewis/neo/internal/llm"
)

func TestComplete_UsesErrorFieldForFailedToolResult(t *testing.T) {
	parts := toContents([]llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: "tool_use", ID: "call_1", Name: "bash"}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: "tool_result", ToolUseID: "call_1", Content: "denied", IsError: true}}},
	})[1].Parts
	response := parts[0].FunctionResponse.Response
	if response["error"] != "denied" || response["output"] != nil {
		t.Fatalf("bad failed function response: %+v", response)
	}
}

func TestComplete_ReturnsNonStopFinishReasonAsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[]},"finishReason":"SAFETY"}]}`))
	}))
	defer srv.Close()

	_, err := newTestClient(srv).Complete(context.Background(), llm.Request{Model: "gemini-test"})
	if err == nil || !strings.Contains(err.Error(), "SAFETY") {
		t.Fatalf("expected SAFETY error, got %v", err)
	}
}

func TestComplete_ReturnsPromptBlockReason(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"promptFeedback":{"blockReason":"PROHIBITED_CONTENT"}}`))
	}))
	defer srv.Close()

	_, err := newTestClient(srv).Complete(context.Background(), llm.Request{Model: "gemini-test"})
	if err == nil || !strings.Contains(err.Error(), "PROHIBITED_CONTENT") {
		t.Fatalf("expected prompt block reason, got %v", err)
	}
}

func TestComplete_RetriesRequestTimeout(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts == 1 {
			http.Error(w, "timeout", http.StatusRequestTimeout)
			return
		}
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`))
	}))
	defer srv.Close()

	client := newTestClient(srv)
	client.MaxRetries = 1
	resp, err := client.Complete(context.Background(), llm.Request{Model: "gemini-test"})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if attempts != 2 || len(resp.Content) != 1 || resp.Content[0].Text != "ok" {
		t.Fatalf("retry result: attempts=%d response=%+v", attempts, resp)
	}
}

func TestComplete_RejectsUnsupportedImageBeforeSending(t *testing.T) {
	sent := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent = true
	}))
	defer srv.Close()

	_, err := newTestClient(srv).Complete(context.Background(), llm.Request{Messages: []llm.Message{{
		Role: llm.RoleUser,
		Content: []llm.ContentBlock{{
			Type:   "image",
			Source: &llm.ImageSource{Type: "base64", MediaType: "image/gif", Data: "R0lGODlh"},
		}},
	}}})
	if err == nil || !strings.Contains(err.Error(), "image/gif") {
		t.Fatalf("expected unsupported image error, got %v", err)
	}
	if sent {
		t.Fatal("unsupported image reached Gemini API")
	}
}

func TestToParts_DropsForeignRawBlocks(t *testing.T) {
	parts := toContents([]llm.Message{{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
		{Type: "raw", Raw: json.RawMessage(`{"type":"reasoning","encrypted_content":"secret"}`)},
		{Type: "text", Text: "answer"},
	}}})[0].Parts
	if len(parts) != 1 || parts[0].Text != "answer" {
		t.Fatalf("foreign raw block leaked into Gemini request: %+v", parts)
	}
}

// Gemini omits args on a zero-argument call. The raw part is replayed
// verbatim on continuation, so it must be normalized to {} there too:
// args is required and null is rejected.
func TestComplete_ReplaysZeroArgumentCallWithEmptyArgs(t *testing.T) {
	var captured request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&captured)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"call_1","name":"ls"}}]}}]}`))
	}))
	defer srv.Close()

	client := newTestClient(srv)
	first, err := client.Complete(context.Background(), llm.Request{Model: "gemini-test", Messages: []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: "text", Text: "list"}}},
	}})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	call := first.Content[0]
	if call.Type != "tool_use" || call.Input == nil {
		t.Fatalf("zero-argument call not normalized: %+v", call)
	}

	if _, err := client.Complete(context.Background(), llm.Request{Model: "gemini-test", Messages: []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: "text", Text: "list"}}},
		{Role: llm.RoleAssistant, Content: first.Content},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: "tool_result", ToolUseID: call.ID, Content: "a.txt"}}},
	}}); err != nil {
		t.Fatalf("continuation: %v", err)
	}
	raw, _ := json.Marshal(captured.Contents[1].Parts[0])
	if !strings.Contains(string(raw), `"args":{}`) {
		t.Fatalf("replayed zero-argument call = %s, want \"args\":{}", raw)
	}
}
