package openai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/x-thooh/thooh/internal/llm"
	"github.com/x-thooh/thooh/internal/llm/retry"
)

func newTestClient(srv *httptest.Server) *Client {
	return &Client{
		APIKey:     "test",
		Endpoint:   srv.URL,
		HTTP:       srv.Client(),
		MaxRetries: 3,
		BaseDelay:  1 * time.Millisecond,
	}
}

func TestNewAPIKeyGuidance(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")

	_, err := New()
	if err == nil {
		t.Fatal("expected missing key error")
	}
	for _, want := range []string{
		"OPENAI_API_KEY",
		"https://platform.openai.com/api-keys",
		"export OPENAI_API_KEY=\"your-api-key\"",
		"thooh doctor",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}

func TestComplete_HappyPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer test" {
			t.Errorf("missing/incorrect auth header, got %q", got)
		}
		w.WriteHeader(200)
		w.Write([]byte(`{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hi"}]}],"usage":{"input_tokens":3,"output_tokens":1}}`))
	}))
	defer srv.Close()

	resp, err := newTestClient(srv).Complete(context.Background(), llm.Request{Model: "m"})
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if resp.StopReason != "end_turn" {
		t.Fatalf("stop reason: got %q want end_turn", resp.StopReason)
	}
	if len(resp.Content) != 1 || resp.Content[0].Type != "text" || resp.Content[0].Text != "hi" {
		t.Fatalf("bad content: %+v", resp.Content)
	}
	if resp.Usage.InputTokens != 3 || resp.Usage.OutputTokens != 1 {
		t.Fatalf("bad usage: %+v", resp.Usage)
	}
}

func TestComplete_RefusalIsReturnedAsText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"refusal","refusal":"I cannot help with that request."}]}]}`))
	}))
	defer srv.Close()

	resp, err := newTestClient(srv).Complete(context.Background(), llm.Request{Model: "m"})
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if resp.StopReason != "end_turn" {
		t.Fatalf("stop reason: got %q want end_turn", resp.StopReason)
	}
	if len(resp.Content) != 1 || resp.Content[0].Type != "text" || resp.Content[0].Text != "I cannot help with that request." {
		t.Fatalf("refusal was not surfaced as text: %+v", resp.Content)
	}
}

func TestComplete_RetriesOn5xxThenSucceeds(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		if n < 3 {
			w.WriteHeader(503)
			w.Write([]byte(`{"error":{"message":"overloaded"}}`))
			return
		}
		w.WriteHeader(200)
		w.Write([]byte(`{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`))
	}))
	defer srv.Close()

	resp, err := newTestClient(srv).Complete(context.Background(), llm.Request{Model: "m"})
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if len(resp.Content) != 1 || resp.Content[0].Text != "ok" {
		t.Fatalf("bad response after retries: %+v", resp)
	}
	if calls != 3 {
		t.Fatalf("expected 3 calls, got %d", calls)
	}
}

func TestSend_ReturnsRetryAfterHeader(t *testing.T) {
	when := time.Now().UTC().Add(5 * time.Second).Truncate(time.Second)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", when.Format(http.TimeFormat))
		w.WriteHeader(429)
		w.Write([]byte(`{"error":{"message":"slow down"}}`))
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

func TestComplete_4xxNoRetry(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(401)
		w.Write([]byte(`{"error":{"message":"bad key"}}`))
	}))
	defer srv.Close()

	_, err := newTestClient(srv).Complete(context.Background(), llm.Request{Model: "m"})
	if err == nil {
		t.Fatal("expected error on 401")
	}
	if calls != 1 {
		t.Fatalf("expected no retries on 4xx, got %d calls", calls)
	}
}

// DeltaReset means "restream from the beginning", which only a retry does.
// Emitting it on the first attempt would also wipe the previous round's
// reasoning inside one Send (a steer), because that block is still the newest
// one when the next round starts.
func TestComplete_EmitsResetOnlyOnRetry(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) == 1 {
			w.WriteHeader(503)
			w.Write([]byte(`{"error":{"message":"overloaded"}}`))
			return
		}
		w.WriteHeader(200)
		w.Write([]byte(`{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`))
	}))
	defer srv.Close()

	var resets int
	if _, err := newTestClient(srv).Complete(context.Background(), llm.Request{
		Model:   "m",
		OnDelta: func(d llm.Delta) {
			if d.Kind == llm.DeltaReset {
				resets++
			}
		},
	}); err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if resets != 1 {
		t.Fatalf("reset deltas = %d, want exactly 1 (the retry, not the first attempt)", resets)
	}
}

// No retry means no reset at all: the first attempt has nothing to discard.
func TestComplete_NoResetWhenFirstAttemptSucceeds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.Write([]byte(`{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`))
	}))
	defer srv.Close()

	var resets int
	if _, err := newTestClient(srv).Complete(context.Background(), llm.Request{
		Model:   "m",
		OnDelta: func(d llm.Delta) {
			if d.Kind == llm.DeltaReset {
				resets++
			}
		},
	}); err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if resets != 0 {
		t.Fatalf("reset deltas = %d, want 0 on a first-attempt success", resets)
	}
}
