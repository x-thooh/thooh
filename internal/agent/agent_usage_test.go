package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/owainlewis/neo/internal/compact"
	"github.com/owainlewis/neo/internal/llm"
	"github.com/owainlewis/neo/internal/llm/llmtest"
	"github.com/owainlewis/neo/internal/tools"
)

func TestAgent_AccumulatesUsage(t *testing.T) {
	prov := &llmtest.FakeProvider{Responses: []llm.Response{
		{Content: []llm.ContentBlock{{Type: "text", Text: "one"}}, StopReason: "end_turn", Usage: llm.Usage{InputTokens: 1, OutputTokens: 2, CacheCreationTokens: 3, CacheReadTokens: 4}},
	}}
	ag := newTestAgent(t, prov)
	if _, err := ag.Send(context.Background(), "hi"); err != nil {
		t.Fatalf("send: %v", err)
	}
	want := llm.Usage{InputTokens: 1, OutputTokens: 2, CacheCreationTokens: 3, CacheReadTokens: 4}
	if got := ag.Usage(); got != want {
		t.Fatalf("usage = %+v, want %+v", got, want)
	}
}

func TestAgent_AccumulatesCompactionAndAnswerUsageExactlyOnce(t *testing.T) {
	summary := llmtest.Text("summary")
	summary.Usage = llm.Usage{InputTokens: 10, OutputTokens: 20, CacheCreationTokens: 30, CacheReadTokens: 40}
	answer := llmtest.Text("answer")
	answer.Usage = llm.Usage{InputTokens: 1, OutputTokens: 2, CacheCreationTokens: 3, CacheReadTokens: 4}
	prov := &llmtest.FakeProvider{Responses: []llm.Response{summary, answer}}

	messages := make([]llm.Message, 0, 10)
	for i := 0; i < 10; i++ {
		role := llm.RoleUser
		if i%2 == 1 {
			role = llm.RoleAssistant
		}
		messages = append(messages, llm.Message{Role: role, Content: []llm.ContentBlock{{Type: "text", Text: strings.Repeat("x", 400)}}})
	}
	ag := New(Config{
		Model:    "test-model",
		Provider: prov,
		Tools:    tools.NewRegistry(),
		Messages: messages,
		Compactor: compact.Summarizer{
			Provider:      prov,
			Model:         "test-model",
			TriggerTokens: 1,
			KeepRecent:    2,
		},
	})

	if _, err := ag.Send(context.Background(), "continue"); err != nil {
		t.Fatalf("send: %v", err)
	}
	want := llm.Usage{InputTokens: 11, OutputTokens: 22, CacheCreationTokens: 33, CacheReadTokens: 44}
	if got := ag.Usage(); got != want {
		t.Fatalf("usage = %+v, want summary plus answer exactly once: %+v", got, want)
	}
	if len(prov.Calls) != 2 {
		t.Fatalf("provider calls = %d, want summary and answer", len(prov.Calls))
	}
}

func TestAgent_CountsUsageFromUnusableCompactionResponse(t *testing.T) {
	response := llmtest.Text("")
	response.Usage = llm.Usage{InputTokens: 7, OutputTokens: 1}
	prov := &llmtest.FakeProvider{Responses: []llm.Response{response}}
	messages := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: "text", Text: strings.Repeat("x", 400)}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: "text", Text: strings.Repeat("x", 400)}}},
	}
	ag := New(Config{
		Model:    "test-model",
		Provider: prov,
		Messages: messages,
		Compactor: compact.Summarizer{
			Provider:      prov,
			Model:         "test-model",
			TriggerTokens: 1,
			KeepRecent:    1,
		},
	})

	if _, err := ag.Send(context.Background(), "continue"); err == nil {
		t.Fatal("expected unusable summary to fail the turn")
	}
	if got := ag.Usage(); got != response.Usage {
		t.Fatalf("usage = %+v, want failed compaction response usage %+v", got, response.Usage)
	}
}

func TestAgent_RestoresAndContinuesUsage(t *testing.T) {
	prov := &llmtest.FakeProvider{Responses: []llm.Response{
		{Content: []llm.ContentBlock{{Type: "text", Text: "next"}}, StopReason: "end_turn", Usage: llm.Usage{InputTokens: 1, OutputTokens: 2, CacheCreationTokens: 3, CacheReadTokens: 4}},
	}}
	ag := New(Config{
		Model:    "test-model",
		Provider: prov,
		Tools:    tools.NewRegistry(),
		Usage:    llm.Usage{InputTokens: 10, OutputTokens: 20, CacheCreationTokens: 30, CacheReadTokens: 40},
	})
	if got, want := ag.Usage(), (llm.Usage{InputTokens: 10, OutputTokens: 20, CacheCreationTokens: 30, CacheReadTokens: 40}); got != want {
		t.Fatalf("restored usage = %+v, want %+v", got, want)
	}
	if _, err := ag.Send(context.Background(), "hi"); err != nil {
		t.Fatalf("send: %v", err)
	}
	want := llm.Usage{InputTokens: 11, OutputTokens: 22, CacheCreationTokens: 33, CacheReadTokens: 44}
	if got := ag.Usage(); got != want {
		t.Fatalf("usage = %+v, want %+v", got, want)
	}
}

func TestAgent_ClearResetsUsage(t *testing.T) {
	ag := New(Config{
		Provider: &llmtest.FakeProvider{},
		Usage:    llm.Usage{InputTokens: 10, OutputTokens: 20, CacheCreationTokens: 30, CacheReadTokens: 40},
		Messages: []llm.Message{{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: "text", Text: "old"}}}},
	})
	ag.Clear()
	if len(ag.Transcript()) != 0 {
		t.Fatalf("clear left transcript: %#v", ag.Transcript())
	}
	if got := ag.Usage(); got != (llm.Usage{}) {
		t.Fatalf("clear left usage = %+v", got)
	}
}

func TestAgent_CompactorRunsBeforeProvider(t *testing.T) {
	prov := &llmtest.FakeProvider{Responses: []llm.Response{llmtest.Text("ok")}}
	comp := &countingCompactor{}
	ag := New(Config{
		Model:     "test-model",
		Provider:  prov,
		Tools:     tools.NewRegistry(),
		Compactor: comp,
	})
	if _, err := ag.Send(context.Background(), "hi"); err != nil {
		t.Fatalf("send: %v", err)
	}
	if comp.calls != 1 {
		t.Fatalf("compactor calls = %d, want 1", comp.calls)
	}
}

// The agent must feed the provider's reported prompt size back into the
// compactor. With prompt caching, InputTokens counts only the uncached
// remainder, so the cache fields have to be added back or a cached session
// would look tiny and never compact.
func TestCompactorReceivesReportedPromptSize(t *testing.T) {
	provider := &llmtest.FakeProvider{Responses: []llm.Response{
		{
			Content:    []llm.ContentBlock{{Type: "text", Text: "one"}},
			StopReason: "end_turn",
			Usage:      llm.Usage{InputTokens: 100, CacheReadTokens: 9000, CacheCreationTokens: 900},
		},
		llmtest.Text("two"),
	}}
	comp := &countingCompactor{}
	ag := New(Config{Model: "m", Provider: provider, Compactor: comp})

	if _, err := ag.Send(context.Background(), "first"); err != nil {
		t.Fatalf("first turn: %v", err)
	}
	if _, err := ag.Send(context.Background(), "second"); err != nil {
		t.Fatalf("second turn: %v", err)
	}

	want := []int{0, 10000}
	if len(comp.promptTokens) != len(want) {
		t.Fatalf("compactions = %v, want %v", comp.promptTokens, want)
	}
	for i, w := range want {
		if comp.promptTokens[i] != w {
			t.Fatalf("compaction %d saw %d prompt tokens, want %d (all: %v)", i, comp.promptTokens[i], w, comp.promptTokens)
		}
	}
}

// llm.Usage partitions the prompt across InputTokens, CacheReadTokens and
// CacheCreationTokens, so the compactor sees the same total whether a provider
// served the prompt from cache or not. Getting this wrong makes a well-cached
// session look tiny (Anthropic) or oversized (OpenAI, Google).

// llm.Usage partitions the prompt across InputTokens, CacheReadTokens and
// CacheCreationTokens, so the compactor sees the same total whether a provider
// served the prompt from cache or not. Getting this wrong makes a well-cached
// session look tiny (Anthropic) or oversized (OpenAI, Google).
func TestPromptTokensIsIndependentOfCaching(t *testing.T) {
	for _, tc := range []struct {
		name  string
		usage llm.Usage
	}{
		{"uncached", llm.Usage{InputTokens: 10000}},
		{"warm cache", llm.Usage{InputTokens: 100, CacheReadTokens: 9900}},
		{"cold cache", llm.Usage{InputTokens: 100, CacheCreationTokens: 9900}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.usage.PromptTokens(); got != 10000 {
				t.Fatalf("prompt tokens = %d, want 10000", got)
			}
		})
	}
}
