package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/x-thooh/thooh/internal/auth"
	"github.com/x-thooh/thooh/internal/compact"
	"github.com/x-thooh/thooh/internal/config"
	"github.com/x-thooh/thooh/internal/llm/llmtest"
	"github.com/x-thooh/thooh/internal/profile"
	"github.com/x-thooh/thooh/internal/session"
)

func TestChatSessionProvider_RejectsExpiredSubscriptionCredentialOnResume(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	store := auth.NewStore(filepath.Join(home, ".thooh", "auth.json"))
	if err := store.Set(auth.ProviderOpenAICodex, auth.Credentials{
		AccessToken: "expired",
		ExpiresAt:   time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	_, err := chatSessionProvider(context.Background(), &config.Config{OpenAIAuth: config.OpenAIAuthSubscription}, &session.Session{}, "openai")
	if err == nil || !strings.Contains(err.Error(), "session expired") {
		t.Fatalf("checkedProvider error = %v, want expired credential error", err)
	}
}

func TestDoctorCredentialCheckFailsWhenEnvCredentialMissing(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	got := doctorCredentialCheck(&config.Config{Provider: "anthropic"})
	if got.Status != doctorFail {
		t.Fatalf("status = %s, want fail", got.Status)
	}
	if !strings.Contains(got.Detail, "ANTHROPIC_API_KEY") {
		t.Fatalf("detail should name missing env var, got %q", got.Detail)
	}
}

func TestDoctorCredentialCheckDoesNotPrintSecretValue(t *testing.T) {
	const secret = "sk-test-secret"
	t.Setenv("OPENAI_API_KEY", secret)
	got := doctorCredentialCheck(&config.Config{Provider: "openai", OpenAIAuth: config.OpenAIAuthAPIKey})
	if got.Status != doctorPass {
		t.Fatalf("status = %s, want pass (%s)", got.Status, got.Detail)
	}
	if strings.Contains(got.Detail, secret) {
		t.Fatalf("doctor detail exposed secret: %q", got.Detail)
	}
	if !strings.Contains(got.Detail, "OPENAI_API_KEY") {
		t.Fatalf("detail should name credential source, got %q", got.Detail)
	}
}

func TestDoctorProviderCheckRejectsUnknownProvider(t *testing.T) {
	got := doctorProviderCheck(&config.Config{Provider: "wat"})
	if got.Status != doctorFail {
		t.Fatalf("status = %s, want fail", got.Status)
	}
}

func TestDoctorChecksContinueAfterConfigFailure(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	t.Setenv("HOME", t.TempDir())
	if err := os.WriteFile(filepath.Join(root, "thooh.yaml"), []byte("permissions: [invalid\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	checks := doctorChecks()
	want := []string{"config", "provider", "credentials", "model", "sessions", "ripgrep", "git", "workspace"}
	if len(checks) != len(want) {
		t.Fatalf("checks = %d, want %d: %#v", len(checks), len(want), checks)
	}
	for i, name := range want {
		if checks[i].Name != name {
			t.Fatalf("check %d = %s, want %s", i, checks[i].Name, name)
		}
	}
	if checks[0].Status != doctorFail {
		t.Fatalf("config status = %s, want fail", checks[0].Status)
	}
	for _, check := range checks[1:4] {
		if check.Status != doctorWarn || !strings.Contains(check.Detail, "skipped: config failed to load") {
			t.Fatalf("%s check = %s/%q, want skipped warning", check.Name, check.Status, check.Detail)
		}
	}
}

func TestChatSystem_IgnoresProjectMemoryFile(t *testing.T) {
	root := t.TempDir()
	cwd := filepath.Join(root, "pkg")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "memory.md"), []byte("must not enter the prompt\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	system, blocks := chatSystem(&config.Config{}, cwd, nil, profile.Profile{}, chatRegistry(), io.Discard)

	if n := blocksContaining(blocks, "# Project instructions"); n != 0 {
		t.Fatalf("project instruction blocks = %d, want 0", n)
	}
	if strings.Contains(system, "must not enter the prompt") {
		t.Fatal("memory.md should not enter the system prompt")
	}
}

func TestChatCompactorUsesContextWindowOverride(t *testing.T) {
	got := chatCompactor(&llmtest.FakeProvider{}, "m", &config.Config{
		Compaction: config.Compaction{ContextWindowTokens: 1_000_000},
	})
	s, ok := got.(compact.Summarizer)
	if !ok {
		t.Fatalf("compactor = %T, want compact.Summarizer", got)
	}
	if s.TriggerTokens != 700_000 {
		t.Fatalf("trigger tokens = %d, want 700000", s.TriggerTokens)
	}
}

func TestChatSystem_AgentProfileReplacesTheBuiltInPrompt(t *testing.T) {
	cwd := t.TempDir()
	agentProfile := profile.Profile{Name: "assistant", Body: "You are a calm personal assistant."}

	system, blocks := chatSystem(&config.Config{}, cwd, nil, agentProfile, chatRegistry(), io.Discard)

	if !strings.Contains(system, agentProfile.Body) {
		t.Fatalf("profile body missing:\n%s", system)
	}
	if strings.Contains(system, "You are thooh, a coding agent") {
		t.Fatalf("the built-in prompt must be replaced, not appended:\n%s", system)
	}
	// Everything after the base block still composes.
	if !strings.Contains(system, "# Environment") {
		t.Fatalf("environment section missing:\n%s", system)
	}
	if len(blocks) == 0 || !blocks[0].Cache {
		t.Fatalf("the profile belongs in the cacheable base block: %+v", blocks)
	}
}

func TestChatSystem_NoProfileKeepsTheCodingPrompt(t *testing.T) {
	system, _ := chatSystem(&config.Config{}, t.TempDir(), nil, profile.Profile{}, chatRegistry(), io.Discard)
	if !strings.Contains(system, "You are thooh, a coding agent") {
		t.Fatalf("default prompt changed:\n%s", system)
	}
}

func TestDoctorCredentialCheck_GatewayNeedsNoKey(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")

	cfg := &config.Config{
		Provider:      "openai",
		OpenAIAuth:    config.OpenAIAuthAPIKey,
		OpenAIBaseURL: "http://127.0.0.1:3425/v1",
	}
	got := doctorCredentialCheck(cfg)
	if got.Status != doctorPass {
		t.Fatalf("status = %s, want pass (%s)", got.Status, got.Detail)
	}
	if !strings.Contains(got.Detail, "OPENAI_API_KEY") {
		t.Fatalf("detail should name the optional key, got %q", got.Detail)
	}
}

func TestDoctorCredentialCheck_DirectOpenAIStillNeedsKey(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")

	got := doctorCredentialCheck(&config.Config{Provider: "openai", OpenAIAuth: config.OpenAIAuthAPIKey})
	if got.Status != doctorFail {
		t.Fatalf("status = %s, want fail (%s)", got.Status, got.Detail)
	}
}

func TestProviderCredentialPresent_GatewayNeedsNoKey(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")

	gateway := &config.Config{Provider: "openai", OpenAIBaseURL: "http://127.0.0.1:3425/v1"}
	if !providerCredentialPresent(gateway, "openai") {
		t.Fatal("unauthenticated gateway should count as configured")
	}
	if providerCredentialPresent(&config.Config{Provider: "openai"}, "openai") {
		t.Fatal("direct OpenAI without a key should not count as configured")
	}
}
