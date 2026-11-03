package main

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/owainlewis/neo/internal/agent"
	"github.com/owainlewis/neo/internal/auth"
	"github.com/owainlewis/neo/internal/compact"
	"github.com/owainlewis/neo/internal/config"
	"github.com/owainlewis/neo/internal/llm"
	"github.com/owainlewis/neo/internal/llm/llmtest"
	"github.com/owainlewis/neo/internal/llm/openai"
	"github.com/owainlewis/neo/internal/session"
)

func clearAdditionalProviderCredentials(t *testing.T) {
	t.Helper()
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("GOOGLE_API_KEY", "")
	t.Setenv("HOME", t.TempDir())
}

func TestSessionBackend_HonorsSavedModelForSameProvider(t *testing.T) {
	cfg := &config.Config{Provider: "openai", Model: "gpt-5.2"}
	meta := session.Metadata{Provider: "openai", Model: "gpt-5-mini"}
	provider, model := sessionBackend(cfg, meta, io.Discard)
	if provider != "openai" || model != "gpt-5-mini" {
		t.Fatalf("session backend = %s/%s, want openai/gpt-5-mini", provider, model)
	}
}

func TestSaveChatSession_NormalizesCodexAdapterProviderForResume(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	authStore := auth.NewStore(filepath.Join(home, ".neo", "auth.json"))
	if err := authStore.Set(auth.ProviderOpenAICodex, auth.Credentials{
		AccessToken: "subscription-token",
		ExpiresAt:   time.Now().Add(time.Hour),
		AccountID:   "account-1",
	}); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	store := session.NewStore(t.TempDir())
	sess, err := store.Create(ctx, session.Metadata{Model: "gpt-5-codex"})
	if err != nil {
		t.Fatal(err)
	}
	ag := agent.New(agent.Config{
		Provider: openai.NewCodex(nil),
		Model:    "gpt-5-codex",
	})
	if err := saveChatSession(ctx, store, sess, ag, "/workspace", ""); err != nil {
		t.Fatal(err)
	}

	loaded, err := store.Load(ctx, sess.Metadata.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := loaded.Metadata.Provider; got != "openai" {
		t.Fatalf("saved provider = %q, want stable provider ID openai", got)
	}
	if got := loaded.Metadata.OpenAIAuth; got != config.OpenAIAuthSubscription {
		t.Fatalf("saved OpenAI auth = %q, want subscription", got)
	}

	cfg := &config.Config{
		Provider:   "anthropic",
		Model:      "claude-opus-4-8",
		OpenAIAuth: config.OpenAIAuthSubscription,
	}
	var warnings bytes.Buffer
	provider, model := sessionBackend(cfg, loaded.Metadata, &warnings)
	if provider != "openai" || model != "gpt-5-codex" {
		t.Fatalf("session backend = %s/%s, want openai/gpt-5-codex", provider, model)
	}
	if warnings.Len() != 0 {
		t.Fatalf("resume warning = %q, want none", warnings.String())
	}
	resumed, err := chatSessionProvider(ctx, cfg, loaded, provider)
	if err != nil {
		t.Fatalf("resume provider: %v", err)
	}
	if got := resumed.Name(); got != "openai-codex" {
		t.Fatalf("resumed adapter = %q, want openai-codex", got)
	}

	t.Setenv("OPENAI_API_KEY", "sk-test")
	apiConfig := &config.Config{
		Provider:   "openai",
		Model:      "gpt-5.2",
		OpenAIAuth: config.OpenAIAuthAPIKey,
	}
	warnings.Reset()
	provider, model = sessionBackend(apiConfig, loaded.Metadata, &warnings)
	if provider != "openai" || model != "gpt-5.2" {
		t.Fatalf("changed-auth backend = %s/%s, want configured openai/gpt-5.2", provider, model)
	}
	if !strings.Contains(warnings.String(), "subscription does not match configured api_key") {
		t.Fatalf("changed-auth warning = %q", warnings.String())
	}
	resumed, err = chatSessionProvider(ctx, apiConfig, loaded, provider)
	if err != nil {
		t.Fatalf("API-key fallback provider: %v", err)
	}
	if got := resumed.Name(); got != "openai" {
		t.Fatalf("fallback adapter = %q, want openai", got)
	}
}

func TestSaveChatSession_PreservesOpenAIAPIProvider(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("OPENAI_API_KEY", "sk-test")
	ctx := context.Background()
	store := session.NewStore(t.TempDir())
	sess, err := store.Create(ctx, session.Metadata{Model: "gpt-5.2"})
	if err != nil {
		t.Fatal(err)
	}
	ag := agent.New(agent.Config{
		Provider: &openai.Client{},
		Model:    "gpt-5.2",
	})
	if err := saveChatSession(ctx, store, sess, ag, "/workspace", ""); err != nil {
		t.Fatal(err)
	}

	loaded, err := store.Load(ctx, sess.Metadata.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := loaded.Metadata.Provider; got != "openai" {
		t.Fatalf("saved API-key provider = %q, want openai", got)
	}
	if got := loaded.Metadata.Model; got != "gpt-5.2" {
		t.Fatalf("saved API-key model = %q, want gpt-5.2", got)
	}
	if got := loaded.Metadata.OpenAIAuth; got != config.OpenAIAuthAPIKey {
		t.Fatalf("saved OpenAI auth = %q, want api_key", got)
	}

	apiConfig := &config.Config{
		Provider:   "anthropic",
		Model:      "claude-opus-4-8",
		OpenAIAuth: config.OpenAIAuthAPIKey,
	}
	var warnings bytes.Buffer
	provider, model := sessionBackend(apiConfig, loaded.Metadata, &warnings)
	if provider != "openai" || model != "gpt-5.2" {
		t.Fatalf("session backend = %s/%s, want openai/gpt-5.2", provider, model)
	}
	if warnings.Len() != 0 {
		t.Fatalf("API-key resume warning = %q, want none", warnings.String())
	}
	resumed, err := chatSessionProvider(ctx, apiConfig, loaded, provider)
	if err != nil {
		t.Fatalf("resume API-key provider: %v", err)
	}
	if got := resumed.Name(); got != "openai" {
		t.Fatalf("resumed adapter = %q, want openai", got)
	}

	authStore := auth.NewStore(filepath.Join(home, ".neo", "auth.json"))
	if err := authStore.Set(auth.ProviderOpenAICodex, auth.Credentials{
		AccessToken: "subscription-token",
		ExpiresAt:   time.Now().Add(time.Hour),
		AccountID:   "account-1",
	}); err != nil {
		t.Fatal(err)
	}
	subscriptionConfig := &config.Config{
		Provider:   "openai",
		Model:      "gpt-5-codex",
		OpenAIAuth: config.OpenAIAuthSubscription,
	}
	warnings.Reset()
	provider, model = sessionBackend(subscriptionConfig, loaded.Metadata, &warnings)
	if provider != "openai" || model != "gpt-5-codex" {
		t.Fatalf("changed-auth backend = %s/%s, want configured openai/gpt-5-codex", provider, model)
	}
	if !strings.Contains(warnings.String(), "api_key does not match configured subscription") {
		t.Fatalf("changed-auth warning = %q", warnings.String())
	}
	resumed, err = chatSessionProvider(ctx, subscriptionConfig, loaded, provider)
	if err != nil {
		t.Fatalf("subscription fallback provider: %v", err)
	}
	if got := resumed.Name(); got != "openai-codex" {
		t.Fatalf("fallback adapter = %q, want openai-codex", got)
	}
}

func TestSaveChatSession_PersistsCompactionAndAnswerUsage(t *testing.T) {
	ctx := context.Background()
	store := session.NewStore(t.TempDir())
	sess, err := store.Create(ctx, session.Metadata{Model: "test-model"})
	if err != nil {
		t.Fatal(err)
	}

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
	ag := agent.New(agent.Config{
		Model:    "test-model",
		Provider: prov,
		Messages: messages,
		Compactor: compact.Summarizer{
			Provider:      prov,
			Model:         "test-model",
			TriggerTokens: 1,
			KeepRecent:    2,
		},
	})
	if _, err := ag.Send(ctx, "continue"); err != nil {
		t.Fatalf("send: %v", err)
	}
	if err := saveChatSession(ctx, store, sess, ag, "/workspace", ""); err != nil {
		t.Fatalf("save: %v", err)
	}

	loaded, err := store.Load(ctx, sess.Metadata.ID)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	want := llm.Usage{InputTokens: 11, OutputTokens: 22, CacheCreationTokens: 33, CacheReadTokens: 44}
	if loaded.Usage != want {
		t.Fatalf("persisted usage = %+v, want summary plus answer exactly once: %+v", loaded.Usage, want)
	}
}

func TestSessionBackend_InfersLegacyOpenAIAuthMode(t *testing.T) {
	tests := []struct {
		name           string
		metaProvider   string
		configuredAuth string
		wantModel      string
		wantWarning    bool
	}{
		{name: "Codex under subscription", metaProvider: "openai-codex", configuredAuth: config.OpenAIAuthSubscription, wantModel: "saved-model"},
		{name: "Codex under API key", metaProvider: "openai-codex", configuredAuth: config.OpenAIAuthAPIKey, wantModel: "configured-model", wantWarning: true},
		{name: "OpenAI under API key", metaProvider: "openai", configuredAuth: config.OpenAIAuthAPIKey, wantModel: "saved-model"},
		{name: "OpenAI under subscription", metaProvider: "openai", configuredAuth: config.OpenAIAuthSubscription, wantModel: "configured-model", wantWarning: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{Provider: "openai", Model: "configured-model", OpenAIAuth: tt.configuredAuth}
			meta := session.Metadata{Provider: tt.metaProvider, Model: "saved-model"}
			var warnings bytes.Buffer

			provider, model := sessionBackend(cfg, meta, &warnings)

			if provider != "openai" || model != tt.wantModel {
				t.Fatalf("session backend = %s/%s, want openai/%s", provider, model, tt.wantModel)
			}
			if got := warnings.Len() > 0; got != tt.wantWarning {
				t.Fatalf("warning present = %v, want %v: %q", got, tt.wantWarning, warnings.String())
			}
		})
	}
}

func TestSessionBackend_FallsBackWhenSavedProviderCredentialsAreMissing(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	cfg := &config.Config{Provider: "anthropic", Model: "claude-opus-4-8"}
	meta := session.Metadata{Provider: "openai", Model: "gpt-5-codex"}
	provider, model := sessionBackend(cfg, meta, io.Discard)
	if provider != "anthropic" || model != "claude-opus-4-8" {
		t.Fatalf("session backend = %s/%s, want anthropic/claude-opus-4-8", provider, model)
	}
}

func TestSessionBackend_RestoresSavedProviderWhenCredentialIsConfigured(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-test")
	cfg := &config.Config{Provider: "anthropic", Model: "claude-opus-4-8"}
	meta := session.Metadata{Provider: "openai", Model: "gpt-5.2"}
	provider, model := sessionBackend(cfg, meta, io.Discard)
	if provider != "openai" || model != "gpt-5.2" {
		t.Fatalf("session backend = %s/%s, want openai/gpt-5.2", provider, model)
	}
}

func TestSessionBackend_FallsBackForLegacySessionsWithoutProvider(t *testing.T) {
	// Sessions written before the provider field existed must not pin a model
	// that may belong to a different backend.
	cfg := &config.Config{Provider: "anthropic", Model: "claude-opus-4-8"}
	meta := session.Metadata{Model: "gpt-4o"}
	provider, model := sessionBackend(cfg, meta, io.Discard)
	if provider != "anthropic" || model != "claude-opus-4-8" {
		t.Fatalf("session backend = %s/%s, want anthropic/claude-opus-4-8", provider, model)
	}
}

func TestSaveChatSession_RecordsTheActiveAgent(t *testing.T) {
	ctx := context.Background()
	store := session.NewStore(t.TempDir())
	sess, err := store.Create(ctx, session.Metadata{Agent: "assistant"})
	if err != nil {
		t.Fatal(err)
	}
	ag := agent.New(agent.Config{Model: "m", Provider: &llmtest.FakeProvider{}})

	// Resuming under a different profile switches the session's agent.
	if err := saveChatSession(ctx, store, sess, ag, "/workspace", "reviewer"); err != nil {
		t.Fatal(err)
	}
	reloaded, err := store.Load(ctx, sess.Metadata.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Metadata.Agent != "reviewer" {
		t.Fatalf("agent = %q, want reviewer", reloaded.Metadata.Agent)
	}
}
