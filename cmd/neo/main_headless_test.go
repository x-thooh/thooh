package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/owainlewis/neo/internal/session"
)

func TestPrintSessionSearchResultsIncludesMetadataAndExcerpt(t *testing.T) {
	var out bytes.Buffer
	printSessionSearchResults(&out, []session.SearchResult{{
		Metadata: session.Metadata{
			ID:        "sess_1",
			UpdatedAt: time.Date(2026, 7, 5, 12, 0, 0, 0, time.Local),
			Model:     "test-model",
			CWD:       "/repo",
			Title:     "Bug fix",
		},
		Excerpt: "fixed the token bug",
	}})
	text := out.String()
	for _, want := range []string{"ID", "UPDATED", "MODEL", "CWD", "TITLE", "MATCH", "sess_1", "test-model", "/repo", "Bug fix", "fixed the token bug"} {
		if !strings.Contains(text, want) {
			t.Fatalf("search output missing %q:\n%s", want, text)
		}
	}
}

func TestParseHeadlessArgsDefaults(t *testing.T) {
	opts, prompt, err := parseHeadlessArgs([]string{"Review", "the", "repo"}, nil)
	if err != nil {
		t.Fatalf("parseHeadlessArgs returned error: %v", err)
	}
	if prompt != "Review the repo" {
		t.Fatalf("prompt = %q", prompt)
	}
	if opts.timeout != 10*time.Minute {
		t.Fatalf("timeout = %v, want 10m", opts.timeout)
	}
}

func TestParseHeadlessArgsRejectsRemovedPermissionFlag(t *testing.T) {
	for _, args := range [][]string{
		{"--permission", "readonly", "prompt"},
		{"prompt", "--permission", "readonly"},
		{"--permission=readonly", "prompt"},
		{"prompt", "-permission=readonly"},
	} {
		_, _, err := parseHeadlessArgs(args, nil)
		if err == nil || !strings.Contains(err.Error(), "--permission has been removed") {
			t.Fatalf("parseHeadlessArgs(%q) error = %v, want removed-option error", args, err)
		}
	}
}

func TestHeadlessRegistryIncludesWritableTools(t *testing.T) {
	names := newRegistry(t.TempDir(), t.TempDir()).Names()
	for _, want := range []string{"bash", "edit_file", "write_file"} {
		found := false
		for _, name := range names {
			if name == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("headless registry %v missing %q", names, want)
		}
	}
}

func TestHeadlessResultOmitsPermissionField(t *testing.T) {
	out, err := json.Marshal(headlessResult{OK: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "permission") {
		t.Fatalf("headless JSON still contains removed permission field: %s", out)
	}
}

func TestParseHeadlessArgsRequiresPrompt(t *testing.T) {
	_, _, err := parseHeadlessArgs([]string{"--json"}, nil)
	if err == nil {
		t.Fatal("expected missing prompt error")
	}
}

func TestParseHeadlessArgsReadsInjectedPipedInput(t *testing.T) {
	input, err := os.CreateTemp(t.TempDir(), "stdin")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = input.Close() })
	if _, err := input.WriteString("from stdin\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := input.Seek(0, 0); err != nil {
		t.Fatal(err)
	}

	_, prompt, err := parseHeadlessArgs(nil, input)
	if err != nil {
		t.Fatal(err)
	}
	if prompt != "from stdin" {
		t.Fatalf("prompt = %q, want piped stdin as the prompt", prompt)
	}

	if _, err := input.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	_, prompt, err = parseHeadlessArgs([]string{"from", "args", "-"}, input)
	if err != nil {
		t.Fatal(err)
	}
	if prompt != "from stdin from args" {
		t.Fatalf("prompt = %q, want piped stdin followed by arguments when - is given", prompt)
	}
}

// A prompt argument must not read stdin: a harness that keeps an idle pipe
// open would otherwise block forever.
func TestParseHeadlessArgsIgnoresStdinWhenPromptGiven(t *testing.T) {
	r, w := io.Pipe()
	t.Cleanup(func() { _ = w.Close() })
	done := make(chan struct{})
	var prompt string
	var err error
	go func() {
		defer close(done)
		_, prompt, err = parseHeadlessArgs([]string{"from", "args"}, r)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("parseHeadlessArgs blocked on an idle stdin pipe")
	}
	if err != nil {
		t.Fatal(err)
	}
	if prompt != "from args" {
		t.Fatalf("prompt = %q, want arguments only", prompt)
	}
}

func TestTakeAgentFlag(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     []string
		wantArgs []string
		wantName string
		wantErr  bool
	}{
		{name: "absent", args: []string{"run", "hello"}, wantArgs: []string{"run", "hello"}},
		{name: "equals form", args: []string{"--agent=reviewer"}, wantName: "reviewer"},
		{name: "space form", args: []string{"--agent", "reviewer"}, wantName: "reviewer"},
		{name: "single dash", args: []string{"-agent=reviewer"}, wantName: "reviewer"},
		{
			name:     "keeps other args in order",
			args:     []string{"run", "--agent=reviewer", "--json", "do the thing"},
			wantArgs: []string{"run", "--json", "do the thing"},
			wantName: "reviewer",
		},
		{name: "missing value", args: []string{"--agent"}, wantErr: true},
		{name: "empty value", args: []string{"--agent="}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args, name, err := takeAgentFlag(tc.args)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected: %v", err)
			}
			if name != tc.wantName {
				t.Fatalf("name = %q, want %q", name, tc.wantName)
			}
			if strings.Join(args, "|") != strings.Join(tc.wantArgs, "|") {
				t.Fatalf("args = %v, want %v", args, tc.wantArgs)
			}
		})
	}
}
