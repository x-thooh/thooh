package anthropic

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/x-thooh/thooh/internal/llm"
)

func TestComplete_SystemBlocksCarryCacheControl(t *testing.T) {
	var captured struct {
		System []struct {
			Type         string         `json:"type"`
			Text         string         `json:"text"`
			CacheControl map[string]any `json:"cache_control"`
		} `json:"system"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.WriteHeader(200)
		w.Write([]byte(text("ok")))
	}))
	defer srv.Close()

	_, err := newTestClient(srv).Complete(context.Background(), llm.Request{
		Model: "m",
		SystemBlocks: []llm.SystemBlock{
			{Text: "static base", Cache: true},
			{Text: "dynamic tail"},
		},
	})
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if len(captured.System) != 2 {
		t.Fatalf("expected 2 system blocks, got %d", len(captured.System))
	}
	if captured.System[0].Text != "static base" || captured.System[0].CacheControl["type"] != "ephemeral" {
		t.Fatalf("first block should be cached static base: %+v", captured.System[0])
	}
	if captured.System[1].CacheControl != nil {
		t.Fatalf("second block should not be cached: %+v", captured.System[1])
	}
}

func TestComplete_FallsBackToSystemString(t *testing.T) {
	var captured struct {
		System string `json:"system"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.WriteHeader(200)
		w.Write([]byte(text("ok")))
	}))
	defer srv.Close()

	_, err := newTestClient(srv).Complete(context.Background(), llm.Request{
		Model:  "m",
		System: "plain prompt",
	})
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if captured.System != "plain prompt" {
		t.Fatalf("expected plain system string, got %q", captured.System)
	}
}

func TestComplete_ParsesCacheUsage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.Write([]byte(sseResponse([]llm.ContentBlock{{Type: "text", Text: "ok"}}, "end_turn",
			&apiUsage{InputTokens: 5, OutputTokens: 7, CacheCreationInputTokens: 100, CacheReadInputTokens: 200})))
	}))
	defer srv.Close()

	resp, err := newTestClient(srv).Complete(context.Background(), llm.Request{Model: "m"})
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	want := llm.Usage{InputTokens: 5, OutputTokens: 7, CacheCreationTokens: 100, CacheReadTokens: 200}
	if resp.Usage != want {
		t.Fatalf("usage = %+v, want %+v", resp.Usage, want)
	}
}

func TestComplete_StripsForeignRawBlocksFromMessages(t *testing.T) {
	var captured struct {
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type string          `json:"type"`
				Raw  json.RawMessage `json:"raw"`
			} `json:"content"`
		} `json:"messages"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.WriteHeader(200)
		w.Write([]byte(text("ok")))
	}))
	defer srv.Close()

	// A transcript resumed from a Gemini session: neutral text and tool blocks
	// carry opaque Gemini replay metadata, plus a raw-only thought block. The
	// neutral history must survive without any foreign wire data.
	_, err := newTestClient(srv).Complete(context.Background(), llm.Request{
		Model: "m",
		Messages: []llm.Message{
			{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: "text", Text: "hi"}}},
			{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
				{Type: "raw", Raw: json.RawMessage(`{"thought":true,"thoughtSignature":"private"}`)},
				{Type: "text", Text: "hello", Raw: json.RawMessage(`{"text":"hello","thoughtSignature":"text-signature"}`)},
				{Type: "tool_use", ID: "call_1", Name: "read", Input: map[string]any{"path": "README.md"}, Raw: json.RawMessage(`{"functionCall":{"name":"read","args":{"path":"README.md"}},"thoughtSignature":"tool-signature"}`)},
			}},
			{Role: llm.RoleUser, Content: []llm.ContentBlock{
				{Type: "tool_result", ToolUseID: "call_1", Content: "Thooh"},
			}},
			{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{
				Type: "raw", Raw: json.RawMessage(`{"thought":true,"thoughtSignature":"tail"}`),
			}}},
		},
	})
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if len(captured.Messages) != 3 {
		t.Fatalf("messages sent = %d, want 3 (raw-only message dropped)", len(captured.Messages))
	}
	for _, m := range captured.Messages {
		for _, b := range m.Content {
			if b.Type == "raw" || len(b.Raw) > 0 {
				t.Fatalf("foreign raw data leaked into the Anthropic request: %+v", b)
			}
		}
	}
	if got := captured.Messages[1].Content; len(got) != 2 || got[0].Type != "text" || got[1].Type != "tool_use" {
		t.Fatalf("provider-neutral assistant history was not preserved: %+v", got)
	}
	if got := captured.Messages[2].Content; len(got) != 1 || got[0].Type != "tool_result" {
		t.Fatalf("provider-neutral tool result was not preserved: %+v", got)
	}
}

func TestComplete_MaxTokens(t *testing.T) {
	for _, tc := range []struct {
		name    string
		request int
		want    int
	}{
		{"defaults when unset", 0, defaultMaxTokens},
		{"honors an explicit value", 4096, 4096},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var captured struct {
				MaxTokens int `json:"max_tokens"`
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
					t.Errorf("decode request: %v", err)
				}
				w.WriteHeader(200)
				w.Write([]byte(text("ok")))
			}))
			defer srv.Close()

			_, err := newTestClient(srv).Complete(context.Background(), llm.Request{
				Model:     "m",
				MaxTokens: tc.request,
			})
			if err != nil {
				t.Fatalf("unexpected: %v", err)
			}
			if captured.MaxTokens != tc.want {
				t.Fatalf("max_tokens = %d, want %d", captured.MaxTokens, tc.want)
			}
		})
	}
}

func TestComplete_CachesTheConversationPrefix(t *testing.T) {
	transcript := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: "text", Text: "first"}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: "tool_use", ID: "t1", Name: "bash"}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{
			{Type: "tool_result", ToolUseID: "t1", Content: "out"},
			{Type: "text", Text: "keep going"},
		}},
	}

	for _, tc := range []struct {
		name         string
		systemBlocks []llm.SystemBlock
		wantCached   bool
	}{
		{"caching enabled", []llm.SystemBlock{{Text: "base", Cache: true}, {Text: "tail"}}, true},
		{"caching disabled", []llm.SystemBlock{{Text: "base"}, {Text: "tail"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var captured struct {
				Messages []struct {
					Content []struct {
						Type         string         `json:"type"`
						CacheControl map[string]any `json:"cache_control"`
					} `json:"content"`
				} `json:"messages"`
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
					t.Errorf("decode request: %v", err)
				}
				w.WriteHeader(200)
				w.Write([]byte(text("ok")))
			}))
			defer srv.Close()

			_, err := newTestClient(srv).Complete(context.Background(), llm.Request{
				Model:        "m",
				SystemBlocks: tc.systemBlocks,
				Messages:     transcript,
			})
			if err != nil {
				t.Fatalf("unexpected: %v", err)
			}

			var marked []string
			for _, m := range captured.Messages {
				for _, b := range m.Content {
					if b.CacheControl != nil {
						marked = append(marked, b.Type)
					}
				}
			}
			if !tc.wantCached {
				if len(marked) != 0 {
					t.Fatalf("caching disabled but blocks were marked: %v", marked)
				}
				return
			}
			// Exactly one breakpoint, on the final block of the final message.
			if len(marked) != 1 || marked[0] != "text" {
				t.Fatalf("breakpoints = %v, want one on the last block", marked)
			}
			last := captured.Messages[len(captured.Messages)-1].Content
			if last[len(last)-1].CacheControl["type"] != "ephemeral" {
				t.Fatalf("last block not marked ephemeral: %+v", last)
			}
		})
	}
}
