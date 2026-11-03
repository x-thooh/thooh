package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/owainlewis/neo/internal/llm"
	"github.com/owainlewis/neo/internal/llm/llmtest"
	"github.com/owainlewis/neo/internal/tools"
)

func TestAgent_RestoresTranscriptFromConfig(t *testing.T) {
	prior := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: "text", Text: "first"}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: "text", Text: "first reply"}}},
	}
	prov := &llmtest.FakeProvider{Responses: []llm.Response{llmtest.Text("second reply")}}
	ag := New(Config{
		Model:    "test-model",
		Provider: prov,
		Tools:    tools.NewRegistry(),
		Messages: prior,
	})

	out, err := ag.Send(context.Background(), "second")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "second reply" {
		t.Fatalf("unexpected output: %q", out)
	}
	if got := len(prov.Calls[0].Messages); got != 3 {
		t.Fatalf("provider saw %d messages, want 3", got)
	}
	if got := prov.Calls[0].Messages[0].Content[0].Text; got != "first" {
		t.Fatalf("provider did not receive restored first message: %q", got)
	}
}

func TestAgent_TranscriptReturnsCopy(t *testing.T) {
	prov := &llmtest.FakeProvider{Responses: []llm.Response{llmtest.Text("hello")}}
	ag := newTestAgent(t, prov)
	if _, err := ag.Send(context.Background(), "hi"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	transcript := ag.Transcript()
	transcript[0].Content[0].Text = "mutated"
	if got := ag.Transcript()[0].Content[0].Text; got == "mutated" {
		t.Fatal("Transcript allowed caller to mutate agent state")
	}
}

func assertToolUseResultsPaired(t *testing.T, msgs []llm.Message) {
	t.Helper()
	pendingIDs := map[string]bool{}
	for _, m := range msgs {
		for _, b := range m.Content {
			switch b.Type {
			case "tool_use":
				pendingIDs[b.ID] = true
			case "tool_result":
				delete(pendingIDs, b.ToolUseID)
			}
		}
	}
	if len(pendingIDs) > 0 {
		ids := make([]string, 0, len(pendingIDs))
		for id := range pendingIDs {
			ids = append(ids, id)
		}
		t.Fatalf("transcript has unmatched tool_use IDs: %s", strings.Join(ids, ","))
	}
}

func TestToolCannotMutateTheTranscript(t *testing.T) {
	input := map[string]any{
		"opts":  map[string]any{"path": "real.go"},
		"paths": []any{"a.go", "b.go"},
	}
	provider := &llmtest.FakeProvider{Responses: []llm.Response{
		{
			Content:    []llm.ContentBlock{{Type: "tool_use", ID: "t1", Name: "mutate", Input: input}},
			StopReason: "tool_use",
		},
		llmtest.Text("done"),
	}}
	ag := New(Config{Model: "m", Provider: provider, Tools: tools.NewRegistry(mutatingTool{})})

	if _, err := ag.Send(context.Background(), "go"); err != nil {
		t.Fatalf("unexpected: %v", err)
	}

	for _, msg := range ag.Transcript() {
		for _, block := range msg.Content {
			if block.Type != "tool_use" {
				continue
			}
			opts, _ := block.Input["opts"].(map[string]any)
			if opts["path"] != "real.go" {
				t.Fatalf("nested map in the transcript was mutated: %+v", block.Input)
			}
			paths, _ := block.Input["paths"].([]any)
			if len(paths) == 0 || paths[0] != "a.go" {
				t.Fatalf("nested slice in the transcript was mutated: %+v", block.Input)
			}
		}
	}
	// The same must hold for what the next provider request carried.
	sent := provider.Calls[1].Messages
	for _, msg := range sent {
		for _, block := range msg.Content {
			if block.Type == "tool_use" {
				if opts, _ := block.Input["opts"].(map[string]any); opts["path"] != "real.go" {
					t.Fatalf("the follow-up request carried mutated input: %+v", block.Input)
				}
			}
		}
	}
}

func TestTranscriptCopyIsIsolated(t *testing.T) {
	provider := &llmtest.FakeProvider{Responses: []llm.Response{
		{
			Content: []llm.ContentBlock{{
				Type:   "tool_use",
				ID:     "t1",
				Name:   "echo",
				Input:  map[string]any{"opts": map[string]any{"k": "v"}},
				Raw:    json.RawMessage(`{"keep":1}`),
				Source: &llm.ImageSource{Type: "base64", MediaType: "image/png", Data: "abc"},
			}},
			StopReason: "tool_use",
		},
		llmtest.Text("done"),
	}}
	ag := New(Config{Model: "m", Provider: provider, Tools: tools.NewRegistry(echoTool{})})
	if _, err := ag.Send(context.Background(), "go"); err != nil {
		t.Fatalf("unexpected: %v", err)
	}

	// Mutate everything mutable in the returned copy.
	for _, msg := range ag.Transcript() {
		for _, block := range msg.Content {
			if opts, ok := block.Input["opts"].(map[string]any); ok {
				opts["k"] = "CLOBBERED"
			}
			if len(block.Raw) > 0 {
				block.Raw[0] = 'X'
			}
			if block.Source != nil {
				block.Source.Data = "CLOBBERED"
			}
		}
	}

	for _, msg := range ag.Transcript() {
		for _, block := range msg.Content {
			if opts, ok := block.Input["opts"].(map[string]any); ok && opts["k"] != "v" {
				t.Fatalf("agent state followed a mutated transcript copy: %+v", block.Input)
			}
			if len(block.Raw) > 0 && block.Raw[0] != '{' {
				t.Fatalf("raw replay bytes are shared: %s", block.Raw)
			}
			if block.Source != nil && block.Source.Data != "abc" {
				t.Fatalf("image source is shared: %+v", block.Source)
			}
		}
	}
}

func TestEventArgsAreIsolated(t *testing.T) {
	provider := &llmtest.FakeProvider{Responses: []llm.Response{
		{
			Content: []llm.ContentBlock{
				{Type: "tool_use", ID: "a", Name: "echo", Input: map[string]any{"opts": map[string]any{"k": "v"}}},
			},
			StopReason: "tool_use",
		},
		llmtest.Text("done"),
	}}
	ag := New(Config{
		Model:    "m",
		Provider: provider,
		Tools:    tools.NewRegistry(echoTool{}),
		OnEvent: func(e Event) {
			// A consumer mutating what it was handed must not reach the transcript.
			if opts, ok := e.Args["opts"].(map[string]any); ok {
				opts["k"] = "CLOBBERED"
			}
			for _, ref := range e.Calls {
				if opts, ok := ref.Args["opts"].(map[string]any); ok {
					opts["k"] = "CLOBBERED"
				}
			}
		},
	})
	if _, err := ag.Send(context.Background(), "go"); err != nil {
		t.Fatalf("unexpected: %v", err)
	}

	for _, msg := range ag.Transcript() {
		for _, block := range msg.Content {
			if opts, ok := block.Input["opts"].(map[string]any); ok && opts["k"] != "v" {
				t.Fatalf("an event consumer mutated the transcript: %+v", block.Input)
			}
		}
	}
}
