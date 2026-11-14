package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/x-thooh/thooh/internal/llm"
	"github.com/x-thooh/thooh/internal/tools"
)

// Status is the state of one checklist item.
type Status string

const (
	Pending Status = "pending"
	Running Status = "running"
	Done    Status = "done"
	Failed  Status = "failed"
	Skipped Status = "skipped"
)

// Item is one step in the visible checklist.
type Item struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Status Status `json:"status,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// State is the checklist as shown to the user.
type State struct {
	Title string `json:"title,omitempty"`
	Items []Item `json:"items"`
}

// Event is one checklist mutation sent to the TUI.
type Event struct {
	Generation uint64 `json:"generation,omitempty"`
	Action     string `json:"action"`
	State      State  `json:"state,omitempty"`
	ID         string `json:"id,omitempty"`
	Detail     string `json:"detail,omitempty"`
}

// Tool exposes the checklist to the model through the tool registry.
type Tool struct {
	Events chan<- Event
}

// Name reports the tool name used in the registry and prompts.
func (Tool) Name() string { return "workflow" }

// Spec describes the workflow tool and its action/item schema.
func (Tool) Spec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        "workflow",
		Description: "Create or update the visible workflow checklist. Use for multi-step tasks; Thooh attaches tool and subagent activity automatically.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{
					"type": "string",
					"enum": []string{"create", "start", "complete", "fail", "skip", "clear"},
				},
				"title": map[string]any{"type": "string"},
				"items": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"id":   map[string]any{"type": "string"},
							"text": map[string]any{"type": "string"},
						},
						"required": []string{"id", "text"},
					},
				},
				"id":     map[string]any{"type": "string"},
				"detail": map[string]any{"type": "string"},
			},
			"required": []string{"action"},
		},
	}
}

// Run applies one action to the checklist and emits the new state.
func (t Tool) Run(ctx context.Context, input map[string]any) (string, error) {
	action := strings.TrimSpace(stringValue(input["action"]))
	if action == "" {
		return "", fmt.Errorf("workflow: missing action")
	}
	switch action {
	case "create", "start", "complete", "fail", "skip", "clear":
	default:
		return "", fmt.Errorf("workflow: unknown action %q", action)
	}
	ev := Event{
		Generation: tools.ConversationGenerationFrom(ctx),
		Action:     action,
		ID:         strings.TrimSpace(stringValue(input["id"])),
		Detail:     strings.TrimSpace(stringValue(input["detail"])),
	}
	if action == "create" {
		ev.State.Title = strings.TrimSpace(stringValue(input["title"]))
		items, err := parseItems(input["items"])
		if err != nil {
			return "", err
		}
		if len(items) == 0 {
			return "", fmt.Errorf("workflow create: provide at least one item")
		}
		ev.State.Items = items
	}
	if action != "create" && action != "clear" && ev.ID == "" {
		return "", fmt.Errorf("workflow %s: missing id", action)
	}
	if t.Events != nil {
		select {
		case t.Events <- ev:
		default:
		}
	}
	b, _ := json.Marshal(map[string]any{"ok": true, "action": action})
	return string(b), nil
}

func parseItems(v any) ([]Item, error) {
	raw, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("workflow create: items must be an array")
	}
	items := make([]Item, 0, len(raw))
	for i, rv := range raw {
		m, ok := rv.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("workflow create: item %d must be an object", i+1)
		}
		id := strings.TrimSpace(stringValue(m["id"]))
		text := strings.TrimSpace(stringValue(m["text"]))
		if id == "" || text == "" {
			return nil, fmt.Errorf("workflow create: item %d needs id and text", i+1)
		}
		items = append(items, Item{ID: id, Text: text, Status: Pending})
	}
	return items, nil
}

func stringValue(v any) string {
	s, _ := v.(string)
	return s
}
