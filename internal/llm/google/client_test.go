package google

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/x-thooh/thooh/internal/llm"
)

func newTestClient(srv *httptest.Server) *Client {
	return &Client{APIKey: "test-key", Endpoint: srv.URL, HTTP: srv.Client(), MaxRetries: 0, BaseDelay: time.Millisecond}
}

func TestNew_UsesAPIKeyFromEnvironment(t *testing.T) {
	t.Setenv("GOOGLE_API_KEY", "test-env-key")
	c, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if c.APIKey != "test-env-key" {
		t.Fatalf("APIKey = %q", c.APIKey)
	}
	if c.Name() != "google" {
		t.Fatalf("Name = %q", c.Name())
	}
}

func TestNew_MissingAPIKey(t *testing.T) {
	t.Setenv("GOOGLE_API_KEY", "")
	_, err := New()
	if err == nil {
		t.Fatal("expected missing GOOGLE_API_KEY error")
	}
	if !strings.Contains(err.Error(), "GOOGLE_API_KEY") {
		t.Fatalf("error should mention GOOGLE_API_KEY, got %v", err)
	}
	for _, want := range []string{
		"https://aistudio.google.com/app/apikey",
		"export GOOGLE_API_KEY=\"your-api-key\"",
		"thooh doctor",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}

func TestComplete_BuildsRequestWithSystemPromptMessagesAndTools(t *testing.T) {
	var captured request
	var path, key string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		key = r.Header.Get("x-goog-api-key")
		if r.URL.RawQuery != "" {
			t.Errorf("API key must not be placed in URL query: %q", r.URL.RawQuery)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("content-type = %q", got)
		}
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`))
	}))
	defer srv.Close()

	req := llm.Request{
		Model:     "gemini-test",
		System:    "you are thooh",
		MaxTokens: 123,
		Messages: []llm.Message{{Role: llm.RoleUser, Content: []llm.ContentBlock{
			{Type: "text", Text: "hello"},
			{Type: "image", Source: &llm.ImageSource{Type: "base64", MediaType: "image/png", Data: "aW1hZ2U="}},
		}}},
		Tools: []llm.ToolSpec{{Name: "bash", Description: "run shell", InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"cmd": map[string]any{"type": "string"}},
		}}},
	}
	if _, err := newTestClient(srv).Complete(context.Background(), req); err != nil {
		t.Fatalf("complete: %v", err)
	}

	if path != "/gemini-test:generateContent" {
		t.Fatalf("path = %q", path)
	}
	if key != "test-key" {
		t.Fatalf("api key header = %q", key)
	}
	if captured.SystemInstruction == nil || captured.SystemInstruction.Parts[0].Text != "you are thooh" {
		t.Fatalf("bad system instruction: %+v", captured.SystemInstruction)
	}
	if len(captured.Contents) != 1 || captured.Contents[0].Role != "user" || captured.Contents[0].Parts[0].Text != "hello" {
		t.Fatalf("bad contents: %+v", captured.Contents)
	}
	image := captured.Contents[0].Parts[1].InlineData
	if image == nil || image.MimeType != "image/png" || image.Data != "aW1hZ2U=" {
		t.Fatalf("bad inline image: %+v", image)
	}
	if captured.GenerationConfig == nil || captured.GenerationConfig.MaxOutputTokens != 123 {
		t.Fatalf("bad generation config: %+v", captured.GenerationConfig)
	}
	if len(captured.Tools) != 1 || len(captured.Tools[0].FunctionDeclarations) != 1 {
		t.Fatalf("bad tools: %+v", captured.Tools)
	}
	decl := captured.Tools[0].FunctionDeclarations[0]
	if decl.Name != "bash" || decl.Description != "run shell" || decl.Parameters["type"] != "object" {
		t.Fatalf("bad function declaration: %+v", decl)
	}
}

func TestComplete_ParsesTextResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":7,"candidatesTokenCount":2,"thoughtsTokenCount":3,"cachedContentTokenCount":4}}`))
	}))
	defer srv.Close()

	resp, err := newTestClient(srv).Complete(context.Background(), llm.Request{Model: "gemini-test"})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if resp.StopReason != "end_turn" || len(resp.Content) != 1 || resp.Content[0].Type != "text" || resp.Content[0].Text != "hi" {
		t.Fatalf("bad response: %+v", resp)
	}
	// promptTokenCount is 7 with 4 of it cached; llm.Usage partitions them, so
	// InputTokens carries only the uncached 3 and the total is still 7.
	if resp.Usage.InputTokens != 3 || resp.Usage.OutputTokens != 5 || resp.Usage.CacheReadTokens != 4 {
		t.Fatalf("bad usage: %+v", resp.Usage)
	}
	if got := resp.Usage.PromptTokens(); got != 7 {
		t.Fatalf("prompt tokens = %d, want 7", got)
	}
}

func TestComplete_ParsesToolCallResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"call_1","name":"bash","args":{"cmd":"ls"}}}]},"finishReason":"STOP"}]}`))
	}))
	defer srv.Close()

	resp, err := newTestClient(srv).Complete(context.Background(), llm.Request{Model: "gemini-test"})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if resp.StopReason != "tool_use" || len(resp.Content) != 1 || resp.Content[0].Type != "tool_use" {
		t.Fatalf("bad response: %+v", resp)
	}
	block := resp.Content[0]
	if block.ID != "call_1" || block.Name != "bash" || block.Input["cmd"] != "ls" {
		t.Fatalf("bad tool_use: %+v", block)
	}
}

// Google's adapter buffers the whole response, so OnDelta must never fire;
// otherwise the TUI would paint a streaming block that nothing ever replaces.
func TestCompleteWithoutStreamingNeverCallsOnDelta(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]},"finishReason":"STOP"}]}`))
	}))
	defer srv.Close()

	var deltas int
	resp, err := newTestClient(srv).Complete(context.Background(), llm.Request{
		Model:   "gemini-test",
		OnDelta: func(llm.Delta) { deltas++ },
	})
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if deltas != 0 {
		t.Fatalf("non-streaming adapter emitted %d deltas", deltas)
	}
	if len(resp.Content) == 0 {
		t.Fatal("empty response")
	}
}
