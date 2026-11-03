package tui

import (
	"strings"
	"testing"

	"github.com/owainlewis/neo/internal/agent"
	"github.com/owainlewis/neo/internal/llm"
	"github.com/owainlewis/neo/internal/llm/llmtest"
	"github.com/owainlewis/neo/internal/skills"
)

func TestSkillsAppearInHelpAndPicker(t *testing.T) {
	m := makeTestModel()
	m.skills = []skills.Skill{{Name: "review", Description: "review a diff", Body: "Review this."}}

	help := plain(helpBlock{commands: m.slashCommands()}.render(80, nil))
	if !strings.Contains(help, "/review") || !strings.Contains(help, "review a diff") {
		t.Fatalf("help missing skill command: %s", help)
	}

	m.input.SetValue("/r")
	m.updateSlashPicker()
	if len(m.picker.matches) != 1 || m.picker.matches[0].cmd != "/review" {
		t.Fatalf("expected /review picker match, got %+v", m.picker.matches)
	}
}

func TestBuiltInSkillsAppearInHelp(t *testing.T) {
	m := makeTestModel()
	m.skills = append(testSkills(t), skills.Skill{Name: "security", Description: "Review security", Body: "Inspect trust boundaries."})

	help := plain(helpBlock{commands: m.slashCommands()}.render(100, nil))
	for _, want := range []string{"/design", "/plan", "/build", "/review", "/security", "Review security"} {
		if !strings.Contains(help, want) {
			t.Fatalf("help missing %q:\n%s", want, help)
		}
	}
	if _, ok := m.slashSkill("/review"); !ok {
		t.Fatal("built-in review skill not resolved")
	}
}

func TestSkillSlashInvocationLabelsTurnAndPreservesVisibleTranscript(t *testing.T) {
	prov := &llmtest.FakeProvider{Responses: []llm.Response{llmtest.Text("done")}}
	m := makeTestModel()
	m.ag = agent.New(agent.Config{Model: "test", Provider: prov})
	m.skills = testSkills(t)

	cmd := m.handleSlashCommand("/review internal/tui")
	if cmd == nil {
		t.Fatal("expected skill command to start a send")
	}
	if got := plain(m.statusLine()); !strings.Contains(got, "Review") {
		t.Fatalf("active status missing phase: %q", got)
	}
	m.Update(cmd())

	got := prov.Calls[0].Messages[0].Content[0].Text
	if !strings.Contains(got, "[skill: review]") || !strings.Contains(got, "internal/tui") {
		t.Fatalf("provider prompt missing phase instructions or args:\n%s", got)
	}
	transcript := m.ag.Transcript()
	if transcript[0].DisplayText != "/review internal/tui" {
		t.Fatalf("visible transcript text = %q", transcript[0].DisplayText)
	}
	if rendered := plain(m.blocks[len(m.blocks)-1].render(80, nil)); !strings.Contains(rendered, "Review") {
		t.Fatalf("completion receipt missing phase: %q", rendered)
	}
}

func TestSkillLikeProseRemainsAnOrdinaryPrompt(t *testing.T) {
	prov := &llmtest.FakeProvider{Responses: []llm.Response{llmtest.Text("done")}}
	m := makeTestModel()
	m.ag = agent.New(agent.Config{Model: "test", Provider: prov})
	m.skills = testSkills(t)
	request := "Run design and plan phases for encrypted sessions"

	cmd := m.submitUserTurn(request, request, nil)
	if got := m.turn.label; got != "" {
		t.Fatalf("turn phase = %q, want no phase", got)
	}
	m.Update(cmd())

	got := prov.Calls[0].Messages[0].Content[0].Text
	if got != request {
		t.Fatalf("provider prompt = %q, want unchanged request", got)
	}
}

func TestSkillSlashInvocationExpandsBodyWithArguments(t *testing.T) {
	prov := &llmtest.FakeProvider{Responses: []llm.Response{llmtest.Text("done")}}
	m := makeTestModel()
	m.ag = agent.New(agent.Config{Model: "test", Provider: prov})
	m.skills = []skills.Skill{{Name: "review", Description: "review a diff", Body: "Review carefully."}}

	cmd := m.handleSlashCommand("/review internal/tui")
	if cmd == nil {
		t.Fatal("expected skill command to start a send")
	}
	m.Update(cmd())

	if len(prov.Calls) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(prov.Calls))
	}
	got := prov.Calls[0].Messages[len(prov.Calls[0].Messages)-1].Content[0].Text
	want := "[skill: review]\nReview carefully.\n\nArguments:\ninternal/tui"
	if got != want {
		t.Fatalf("sent prompt = %q", got)
	}
	if len(m.blocks) < 2 {
		t.Fatalf("expected visible command and notice blocks, got %d", len(m.blocks))
	}
	if _, ok := m.blocks[0].(userBlock); !ok {
		t.Fatalf("first block = %T, want userBlock", m.blocks[0])
	}
	foundNotice := false
	for _, b := range m.blocks {
		if nb, ok := b.(noticeBlock); ok && strings.Contains(nb.text, "applied skill: review") {
			foundNotice = true
		}
	}
	if !foundNotice {
		t.Fatalf("missing expansion notice: %+v", m.blocks)
	}
}

func TestSkillSlashInvocationDoesNotRescanExpandedBody(t *testing.T) {
	prov := &llmtest.FakeProvider{Responses: []llm.Response{llmtest.Text("done")}}
	m := makeTestModel()
	m.ag = agent.New(agent.Config{Model: "test", Provider: prov})
	m.skills = []skills.Skill{
		{Name: "review", Description: "review a diff", Body: "Mention $commit as an example."},
		{Name: "commit", Description: "write a commit", Body: "Commit instructions."},
	}

	cmd := m.handleSlashCommand("/review staged diff")
	if cmd == nil {
		t.Fatal("expected skill command to start a send")
	}
	m.Update(cmd())

	got := prov.Calls[0].Messages[len(prov.Calls[0].Messages)-1].Content[0].Text
	if strings.Contains(got, "Commit instructions.") {
		t.Fatalf("slash skill body should not be rescanned for skill refs, got:\n%s", got)
	}
	want := "[skill: review]\nMention $commit as an example.\n\nArguments:\nstaged diff"
	if got != want {
		t.Fatalf("sent prompt = %q, want %q", got, want)
	}
}

func TestSkillSlashCommandCannotOverrideBuiltInCommand(t *testing.T) {
	m := makeTestModel()
	m.skills = []skills.Skill{{Name: "help", Description: "custom help", Body: "not help"}}

	m.handleSlashCommand("/help")

	if len(m.blocks) != 1 {
		t.Fatalf("expected one help block, got %d", len(m.blocks))
	}
	if _, ok := m.blocks[0].(helpBlock); !ok {
		t.Fatalf("expected built-in help block, got %T", m.blocks[0])
	}
	if _, ok := m.slashSkill("/Help"); ok {
		t.Fatal("skill command should not override built-in names with different casing")
	}
	for _, c := range m.slashCommands() {
		if c.cmd == "/help" && c.desc == "custom help" {
			t.Fatal("skill command should not override built-in /help")
		}
	}
}

func TestSkillSlashCommandCanUseFormerMemoryCommandName(t *testing.T) {
	m := makeTestModel()
	m.skills = []skills.Skill{{Name: "memory", Description: "project context skill", Body: "read project context"}}

	help := plain(helpBlock{commands: m.slashCommands()}.render(80, nil))
	if !strings.Contains(help, "/memory") {
		t.Fatalf("help should advertise the memory skill: %s", help)
	}

	m.input.SetValue("/m")
	m.updateSlashPicker()
	found := false
	for _, match := range m.picker.matches {
		if match.cmd == "/memory" {
			found = true
		}
	}
	if !found {
		t.Fatalf("picker should advertise the memory skill: %+v", m.picker.matches)
	}
}
