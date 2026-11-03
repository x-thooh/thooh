package anthropic

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/owainlewis/neo/internal/llm"
	"github.com/owainlewis/neo/internal/llm/retry"
)

// sseResponse renders a finished response as the event stream the Messages API
// sends, so tests can keep describing responses by their final shape.
func sseResponse(blocks []llm.ContentBlock, stopReason string, usage *apiUsage) string {
	var b strings.Builder
	start := map[string]any{"type": "message_start", "message": map[string]any{}}
	if usage != nil {
		start["message"] = map[string]any{"usage": usage}
	}
	writeEvent(&b, start)
	for i, blk := range blocks {
		// The API opens a block empty and fills it with deltas; only the
		// envelope (type, id, name) is present at content_block_start.
		input, full := blk.Input, blk.Text
		blk.Input, blk.Text = nil, ""
		writeEvent(&b, map[string]any{"type": "content_block_start", "index": i, "content_block": blk})
		blk.Text = full
		if blk.Type == "text" {
			// Split the text so the test exercises delta accumulation rather
			// than a single whole-value event.
			for _, chunk := range splitHalf(blk.Text) {
				writeEvent(&b, map[string]any{"type": "content_block_delta", "index": i,
					"delta": map[string]any{"type": "text_delta", "text": chunk}})
			}
		}
		if blk.Type == "tool_use" && input != nil {
			raw, _ := json.Marshal(input)
			for _, chunk := range splitHalf(string(raw)) {
				writeEvent(&b, map[string]any{"type": "content_block_delta", "index": i,
					"delta": map[string]any{"type": "input_json_delta", "partial_json": chunk}})
			}
		}
		writeEvent(&b, map[string]any{"type": "content_block_stop", "index": i})
	}
	delta := map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stopReason}}
	if usage != nil {
		delta["usage"] = map[string]any{"output_tokens": usage.OutputTokens}
	}
	writeEvent(&b, delta)
	writeEvent(&b, map[string]any{"type": "message_stop"})
	return b.String()
}

func writeEvent(b *strings.Builder, payload map[string]any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	fmt.Fprintf(b, "event: %s\ndata: %s\n\n", payload["type"], raw)
}

func splitHalf(s string) []string {
	if len(s) < 2 {
		return []string{s}
	}
	return []string{s[:len(s)/2], s[len(s)/2:]}
}

func text(s string) string {
	return sseResponse([]llm.ContentBlock{{Type: "text", Text: s}}, "end_turn", nil)
}

func newTestClient(srv *httptest.Server) *Client {
	return &Client{
		APIKey:     "test",
		Endpoint:   srv.URL,
		Version:    defaultVersion,
		HTTP:       srv.Client(),
		MaxRetries: 3,
		BaseDelay:  1 * time.Millisecond,
	}
}

func TestNewAPIKeyGuidance(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")

	_, err := New()
	if err == nil {
		t.Fatal("expected missing key error")
	}
	for _, want := range []string{
		"ANTHROPIC_API_KEY",
		"https://console.anthropic.com/settings/keys",
		"export ANTHROPIC_API_KEY=\"your-api-key\"",
		"neo doctor",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}

func TestComplete_HappyPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("x-api-key"); got != "test" {
			t.Errorf("missing api key header, got %q", got)
		}
		w.WriteHeader(200)
		w.Write([]byte(text("hi")))
	}))
	defer srv.Close()

	resp, err := newTestClient(srv).Complete(context.Background(), llm.Request{Model: "m"})
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if resp.StopReason != "end_turn" || len(resp.Content) != 1 || resp.Content[0].Text != "hi" {
		t.Fatalf("bad response: %+v", resp)
	}
}

func TestComplete_PreservesParallelCallsAndOrderedResults(t *testing.T) {
	var got apiRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(sseResponse([]llm.ContentBlock{
			{Type: "tool_use", ID: "call_a", Name: "read", Input: map[string]any{"path": "a"}},
			{Type: "tool_use", ID: "call_b", Name: "read", Input: map[string]any{"path": "b"}},
		}, "tool_use", nil)))
	}))
	defer srv.Close()

	client := newTestClient(srv)
	first, err := client.Complete(context.Background(), llm.Request{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Content) != 2 || first.Content[0].ID != "call_a" || first.Content[1].ID != "call_b" {
		t.Fatalf("parallel calls = %#v", first.Content)
	}
	_, err = client.Complete(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{
		{Role: llm.RoleAssistant, Content: first.Content},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{
			{Type: "tool_result", ToolUseID: "call_a", Content: "A"},
			{Type: "tool_result", ToolUseID: "call_b", Content: "B"},
		}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	results := got.Messages[1].Content
	if len(results) != 2 || results[0].ToolUseID != "call_a" || results[1].ToolUseID != "call_b" {
		t.Fatalf("parallel results = %#v", results)
	}
}

func TestComplete_RetriesOn5xxThenSucceeds(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		if n < 3 {
			w.WriteHeader(503)
			w.Write([]byte("overloaded"))
			return
		}
		w.WriteHeader(200)
		w.Write([]byte(text("ok")))
	}))
	defer srv.Close()

	resp, err := newTestClient(srv).Complete(context.Background(), llm.Request{Model: "m"})
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if got := atomic.LoadInt32(&calls); got != 3 {
		t.Fatalf("expected 3 attempts, got %d", got)
	}
	if resp.Content[0].Text != "ok" {
		t.Fatalf("bad response: %+v", resp)
	}
}

func TestComplete_RetriesOn429(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		if n == 1 {
			w.WriteHeader(429)
			w.Write([]byte(`{"retry_after":0}`))
			return
		}
		w.WriteHeader(200)
		w.Write([]byte(text("ok")))
	}))
	defer srv.Close()

	if _, err := newTestClient(srv).Complete(context.Background(), llm.Request{Model: "m"}); err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("expected 2 attempts, got %d", got)
	}
}

func TestComplete_RetryAfterHeaderOverridesBodyHint(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		if n == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
			w.Write([]byte(`{"retry_after":30}`))
			return
		}
		w.WriteHeader(200)
		w.Write([]byte(text("ok")))
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := newTestClient(srv).Complete(ctx, llm.Request{Model: "m"}); err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("expected 2 attempts, got %d", got)
	}
}

func TestSend_ReturnsRetryAfterHeader(t *testing.T) {
	when := time.Now().UTC().Add(5 * time.Second).Truncate(time.Second)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", when.Format(http.TimeFormat))
		w.WriteHeader(429)
		w.Write([]byte("slow down"))
	}))
	defer srv.Close()

	resp, err := newTestClient(srv).send(context.Background(), []byte(`{}`))
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	defer resp.Body.Close()
	retryAfter := retry.ParseRetryAfterHeader(resp.Header.Get("Retry-After"), time.Now())
	if !retryAfter.Present {
		t.Fatal("expected Retry-After header")
	}
	if retryAfter.Delay <= 0 || retryAfter.Delay > 5*time.Second {
		t.Fatalf("delay = %s, want within HTTP-date window", retryAfter.Delay)
	}
}

func TestComplete_DoesNotRetry4xxClientErrors(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(400)
		w.Write([]byte(`{"error":{"type":"invalid","message":"bad input"}}`))
	}))
	defer srv.Close()

	_, err := newTestClient(srv).Complete(context.Background(), llm.Request{Model: "m"})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "400") {
		t.Fatalf("expected 400 in error, got %v", err)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("expected 1 attempt, got %d", got)
	}
}

func TestComplete_GivesUpAfterMaxRetries(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(503)
	}))
	defer srv.Close()

	c := newTestClient(srv)
	c.MaxRetries = 2
	_, err := c.Complete(context.Background(), llm.Request{Model: "m"})
	if err == nil {
		t.Fatal("expected error")
	}
	if got := atomic.LoadInt32(&calls); got != 3 { // attempt 0 + 2 retries
		t.Fatalf("expected 3 attempts, got %d", got)
	}
}
