package main

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/x-thooh/thooh/internal/config"
	"github.com/x-thooh/thooh/internal/llm/google"
	"github.com/x-thooh/thooh/internal/llm/openrouter"
)

func TestModelChoices_OpenAISubscriptionOnlyListsSupportedCodexModel(t *testing.T) {
	clearAdditionalProviderCredentials(t)
	choices := modelChoices(context.Background(), &config.Config{
		Provider:   "openai",
		OpenAIAuth: config.OpenAIAuthSubscription,
	}, "openai", io.Discard)

	if len(choices) != 1 {
		t.Fatalf("subscription choices = %d, want 1: %#v", len(choices), choices)
	}
	if choices[0].ID != "gpt-6.1-sol" {
		t.Fatalf("subscription model = %q, want gpt-6.1-sol", choices[0].ID)
	}
}

func TestModelChoices_OpenAIAPIKeyDoesNotListCodexModels(t *testing.T) {
	clearAdditionalProviderCredentials(t)
	choices := modelChoices(context.Background(), &config.Config{
		Provider:   "openai",
		OpenAIAuth: config.OpenAIAuthAPIKey,
	}, "openai", io.Discard)

	for _, choice := range choices {
		if strings.Contains(choice.ID, "codex") {
			t.Fatalf("api-key model picker should not list Codex model %q", choice.ID)
		}
	}
}

func TestModelChoices_GoogleListsGeminiModels(t *testing.T) {
	clearAdditionalProviderCredentials(t)
	choices := modelChoices(context.Background(), &config.Config{Provider: "google"}, "google", io.Discard)
	if len(choices) == 0 {
		t.Fatal("expected google model choices")
	}
	if choices[0].ID != google.DefaultModel {
		t.Fatalf("first google choice = %q, want default %q", choices[0].ID, google.DefaultModel)
	}
	foundFlash := false
	for _, choice := range choices {
		if strings.HasPrefix(choice.ID, "gemini-") && strings.Contains(choice.ID, "flash") {
			foundFlash = true
		}
	}
	if !foundFlash {
		t.Fatalf("expected at least one Gemini Flash choice: %#v", choices)
	}
}

func TestUsageDocumentsGoogleProvider(t *testing.T) {
	for _, want := range []string{`"google"`, "GOOGLE_API_KEY"} {
		if !strings.Contains(usageText, want) {
			t.Fatalf("usage does not contain %q", want)
		}
	}
}

func TestPrintVersion(t *testing.T) {
	oldVersion := Version
	Version = "v1.2.3-test"
	t.Cleanup(func() { Version = oldVersion })

	var out bytes.Buffer
	printVersion(&out)

	if got, want := out.String(), "thooh version v1.2.3-test\n"; got != want {
		t.Fatalf("version output = %q, want %q", got, want)
	}
}

func TestUsageDocumentsVersionAliases(t *testing.T) {
	for _, want := range []string{"thooh version", "-v", "--version"} {
		if !strings.Contains(usageText, want) {
			t.Fatalf("usage does not contain %q", want)
		}
	}
}

func TestModelChoices_OpenRouterFallsBackWhenCatalogueUnavailable(t *testing.T) {
	clearAdditionalProviderCredentials(t)
	// Point the picker at an unroutable network so the live fetch fails fast;
	// the picker must still return the provider default rather than nothing.
	t.Setenv("OPENROUTER_API_KEY", "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already-cancelled context forces the fetch to fail immediately

	choices := modelChoices(ctx, &config.Config{Provider: "openrouter"}, "openrouter", io.Discard)
	if len(choices) == 0 {
		t.Fatal("expected a fallback openrouter model choice")
	}
	found := false
	for _, choice := range choices {
		if choice.ID == openrouter.DefaultModel {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("fallback choices missing default %q: %#v", openrouter.DefaultModel, choices)
	}
}

func TestModelChoices_OnlyListsActiveProvider(t *testing.T) {
	clearAdditionalProviderCredentials(t)
	t.Setenv("OPENAI_API_KEY", "sk-test")

	choices := modelChoices(context.Background(), &config.Config{Provider: "anthropic", Model: "claude-opus-4-8"}, "anthropic", io.Discard)
	for _, choice := range choices {
		if strings.HasPrefix(choice.ID, "gpt-") {
			t.Fatalf("picker exposed another provider model: %#v", choices)
		}
	}
}
