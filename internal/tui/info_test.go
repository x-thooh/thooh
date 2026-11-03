package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/owainlewis/neo/internal/llm"
)

func TestHelpBlock_ListsHelpCommandAndKeys(t *testing.T) {
	m := makeTestModel()
	out := plain(helpBlock{commands: m.slashCommands()}.render(80, nil))
	for _, want := range []string{"/help", "!cmd", "send", "newline", "wheel/pgup/pgdn", "shift+drag", "ctrl+o", "quit"} {
		if !strings.Contains(out, want) {
			t.Errorf("/help missing %q: %s", want, out)
		}
	}
}

func keyPress(code rune) tea.KeyPressMsg {
	return tea.KeyPressMsg(tea.Key{Code: code})
}

type tuiEchoTool struct{}

func (tuiEchoTool) Name() string { return "bash" }

func (tuiEchoTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{Name: "bash", Description: "bash", InputSchema: map[string]any{"type": "object"}}
}

func (tuiEchoTool) Run(_ context.Context, in map[string]any) (string, error) {
	if s, ok := in["command"].(string); ok {
		return s, nil
	}
	return "", nil
}

type tuiFailTool struct{}

func (tuiFailTool) Name() string { return "bash" }

func (tuiFailTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{Name: "bash", Description: "bash", InputSchema: map[string]any{"type": "object"}}
}

func (tuiFailTool) Run(context.Context, map[string]any) (string, error) {
	return "exit 1", fmt.Errorf("exit status 1")
}
