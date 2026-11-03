package google

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/owainlewis/neo/internal/llm"
)

func TestComplete_SerializesToolResultContinuation(t *testing.T) {
	var captured request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&captured)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"done"}]}}]}`))
	}))
	defer srv.Close()

	req := llm.Request{Model: "gemini-test", Messages: []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: "tool_use", ID: "call_1", Name: "bash", Input: map[string]any{"cmd": "ls"}}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: "tool_result", ToolUseID: "call_1", Content: "file.txt"}}},
	}}
	if _, err := newTestClient(srv).Complete(context.Background(), req); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if len(captured.Contents) != 2 {
		t.Fatalf("contents = %d: %+v", len(captured.Contents), captured.Contents)
	}
	call := captured.Contents[0].Parts[0].FunctionCall
	if captured.Contents[0].Role != "model" || call == nil || call.ID != "call_1" || call.Name != "bash" || call.Args["cmd"] != "ls" {
		t.Fatalf("bad replayed function call: %+v", captured.Contents[0])
	}
	result := captured.Contents[1].Parts[0].FunctionResponse
	if captured.Contents[1].Role != "user" || result == nil || result.ID != "call_1" || result.Name != "bash" || result.Response["output"] != "file.txt" {
		t.Fatalf("bad function response: %+v", captured.Contents[1])
	}
}

func TestComplete_PreservesThoughtSignatureAcrossToolContinuation(t *testing.T) {
	var requests []request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var captured request
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
		}
		requests = append(requests, captured)
		w.WriteHeader(http.StatusOK)
		if len(requests) == 1 {
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"bash","args":{"cmd":"pwd"}},"thoughtSignature":"opaque-signature"}]},"finishReason":"STOP"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"done"}]},"finishReason":"STOP"}]}`))
	}))
	defer srv.Close()

	client := newTestClient(srv)
	first, err := client.Complete(context.Background(), llm.Request{Model: "gemini-test"})
	if err != nil {
		t.Fatalf("first complete: %v", err)
	}
	if len(first.Content) != 1 || first.Content[0].Type != "tool_use" || first.Content[0].ID != "bash" {
		t.Fatalf("bad tool response: %+v", first.Content)
	}
	if len(first.Content[0].Raw) == 0 {
		t.Fatal("tool call did not preserve its Gemini part")
	}

	messages := []llm.Message{
		{Role: llm.RoleAssistant, Content: first.Content},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: "tool_result", ToolUseID: first.Content[0].ID, Content: "/repo"}}},
	}
	if _, err := client.Complete(context.Background(), llm.Request{Model: "gemini-test", Messages: messages}); err != nil {
		t.Fatalf("continuation complete: %v", err)
	}

	call := requests[1].Contents[0].Parts[0]
	if call.ThoughtSignature != "opaque-signature" || call.FunctionCall == nil || call.FunctionCall.ID != "" {
		t.Fatalf("signature-bearing call was not replayed unchanged: %+v", call)
	}
	result := requests[1].Contents[1].Parts[0].FunctionResponse
	if result == nil || result.Name != "bash" || result.ID != "" || result.Response["output"] != "/repo" {
		t.Fatalf("function response did not retain the call's wire identity: %+v", result)
	}
}

func TestComplete_PreservesEmptySignaturePartWithoutShowingItAsText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"visible"},{"text":"","thoughtSignature":"tail-signature"}]},"finishReason":"STOP"}]}`))
	}))
	defer srv.Close()

	resp, err := newTestClient(srv).Complete(context.Background(), llm.Request{Model: "gemini-test"})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if len(resp.Content) != 2 || resp.Content[0].Type != "text" || resp.Content[0].Text != "visible" || resp.Content[1].Type != "raw" {
		t.Fatalf("unexpected content: %+v", resp.Content)
	}
	parts := toContents([]llm.Message{{Role: llm.RoleAssistant, Content: resp.Content}})[0].Parts
	if len(parts) != 2 || parts[1].ThoughtSignature != "tail-signature" || parts[1].Text != "" {
		t.Fatalf("empty signature part was not replayed: %+v", parts)
	}
}

func TestComplete_DoesNotExposeThoughtParts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"internal summary","thought":true,"thoughtSignature":"thought-signature"},{"text":"answer"}]},"finishReason":"STOP"}]}`))
	}))
	defer srv.Close()

	resp, err := newTestClient(srv).Complete(context.Background(), llm.Request{Model: "gemini-test"})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if len(resp.Content) != 2 || resp.Content[0].Type != "raw" || resp.Content[1].Text != "answer" {
		t.Fatalf("unexpected content: %+v", resp.Content)
	}
}

func TestComplete_AssignsUniqueInternalIDsToParallelCallsWithoutWireIDs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"read","args":{"path":"a"}}},{"functionCall":{"name":"read","args":{"path":"b"}}}]},"finishReason":"STOP"}]}`))
	}))
	defer srv.Close()

	resp, err := newTestClient(srv).Complete(context.Background(), llm.Request{Model: "gemini-test"})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if len(resp.Content) != 2 || resp.Content[0].ID != "read" || resp.Content[1].ID != "read_2" {
		t.Fatalf("parallel tool IDs are not unique: %+v", resp.Content)
	}
}

func TestComplete_PreservesAllParallelCallsAcrossContinuation(t *testing.T) {
	var requests []request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var captured request
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
		}
		requests = append(requests, captured)
		if len(requests) == 1 {
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"read","args":{"path":"a"}},"thoughtSignature":"parallel-signature"},{"functionCall":{"name":"read","args":{"path":"b"}}}]},"finishReason":"STOP"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"done"}]},"finishReason":"STOP"}]}`))
	}))
	defer srv.Close()

	client := newTestClient(srv)
	first, err := client.Complete(context.Background(), llm.Request{Model: "gemini-test"})
	if err != nil {
		t.Fatalf("first complete: %v", err)
	}
	if len(first.Content) != 2 || first.Content[0].ID != "read" || first.Content[1].ID != "read_2" {
		t.Fatalf("unexpected internal calls: %+v", first.Content)
	}
	if len(first.Content[0].Raw) == 0 || len(first.Content[1].Raw) == 0 {
		t.Fatalf("not all parallel calls preserved: %+v", first.Content)
	}

	messages := []llm.Message{
		{Role: llm.RoleAssistant, Content: first.Content},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{
			{Type: "tool_result", ToolUseID: first.Content[0].ID, Content: "A"},
			{Type: "tool_result", ToolUseID: first.Content[1].ID, Content: "B"},
		}},
	}
	if _, err := client.Complete(context.Background(), llm.Request{Model: "gemini-test", Messages: messages}); err != nil {
		t.Fatalf("continuation complete: %v", err)
	}

	modelParts := requests[1].Contents[0].Parts
	if len(modelParts) != 2 || modelParts[0].FunctionCall.ID != "" || modelParts[1].FunctionCall.ID != "" {
		t.Fatalf("parallel calls gained synthetic wire IDs: %+v", modelParts)
	}
	if modelParts[0].ThoughtSignature != "parallel-signature" || modelParts[1].ThoughtSignature != "" {
		t.Fatalf("parallel signatures moved between parts: %+v", modelParts)
	}
	if modelParts[0].FunctionCall.Args["path"] != "a" || modelParts[1].FunctionCall.Args["path"] != "b" {
		t.Fatalf("parallel call order changed: %+v", modelParts)
	}
	resultParts := requests[1].Contents[1].Parts
	if len(resultParts) != 2 || resultParts[0].FunctionResponse.ID != "" || resultParts[1].FunctionResponse.ID != "" {
		t.Fatalf("parallel results gained synthetic wire IDs: %+v", resultParts)
	}
	if resultParts[0].FunctionResponse.Response["output"] != "A" || resultParts[1].FunctionResponse.Response["output"] != "B" {
		t.Fatalf("parallel result order changed: %+v", resultParts)
	}
}
