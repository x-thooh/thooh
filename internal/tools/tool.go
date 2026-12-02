package tools

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"github.com/x-thooh/thooh/internal/llm"
)

// MaxOutputBytes bounds what a single tool call contributes to the transcript,
// roughly 16k tokens. It is the one place that decides how much context a tool
// may spend: tools truncate or refuse at this size so the agent's final cap
// never has to fire.
const MaxOutputBytes = 64 * 1024

// Tool is the interface every model-callable tool implements.
type Tool interface {
	Name() string
	Spec() llm.ToolSpec
	Run(ctx context.Context, input map[string]any) (string, error)
}

// ParallelTool is an optional capability for tools that are safe to execute
// alongside other parallel-safe calls from the same model response. Tools
// that do not implement it are always serial. The model never controls this
// decision.
type ParallelTool interface {
	ParallelSafe(input map[string]any) bool
}

// Registry holds the tools available in one session, keyed by name. Its
// methods are safe for concurrent use: the agent loop reads specs while a
// discovery tool registers lazily loaded MCP tools mid-session.
type Registry struct {
	mu    sync.RWMutex
	tools map[string]Tool
}

// NewFileTools builds the filesystem tools that share one view of what the
// agent has read. Each agent gets its own set, so a subagent's reads never
// satisfy the coordinator's edits.
func NewFileTools() []Tool {
	state := newFileState()
	return []Tool{ReadFile{State: state}, WriteFile{State: state}, EditFile{State: state}}
}

// NewRegistry returns a registry containing the given tools.
func NewRegistry(ts ...Tool) *Registry {
	r := &Registry{tools: map[string]Tool{}}
	for _, t := range ts {
		r.tools[t.Name()] = t
	}
	return r
}

// Register adds or replaces one tool by name. It is safe for concurrent use
// with Get, Specs, and execution lookups, so lazily discovered tools can
// join a live registry between provider turns.
func (r *Registry) Register(t Tool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tools[t.Name()] = t
}

// Get returns the tool registered under name.
func (r *Registry) Get(name string) (Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

// ParallelSafe reports the tool's runtime-owned concurrency classification.
// Unknown and unclassified tools fail closed to serial execution.
func (r *Registry) ParallelSafe(name string, input map[string]any) bool {
	t, ok := r.Get(name)
	if !ok {
		return false
	}
	p, ok := t.(ParallelTool)
	return ok && p.ParallelSafe(input)
}

// Specs returns every tool spec, sorted by name.
func (r *Registry) Specs() []llm.ToolSpec {
	names := r.Names()
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]llm.ToolSpec, 0, len(names))
	for _, name := range names {
		out = append(out, r.tools[name].Spec())
	}
	return out
}

// Names returns the registered tool names, sorted.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.tools))
	for name := range r.tools {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Filter returns a registry restricted to names; unknown names are ignored.
func (r *Registry) Filter(names []string) *Registry {
	if len(names) == 0 {
		return r
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := &Registry{tools: map[string]Tool{}}
	for _, n := range names {
		if t, ok := r.tools[n]; ok {
			out.tools[n] = t
		}
	}
	return out
}

func mustString(input map[string]any, key string) (string, error) {
	v, ok := input[key]
	if !ok {
		return "", fmt.Errorf("missing required input: %s", key)
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("input %s must be a string", key)
	}
	return s, nil
}

func optString(input map[string]any, key string) string {
	v, ok := input[key]
	if !ok {
		return ""
	}
	s, _ := v.(string)
	return s
}

// optInt accepts JSON numbers (float64), ints, or numeric strings; returns 0
// if absent or unparseable.
func optInt(input map[string]any, key string) int {
	v, ok := input[key]
	if !ok {
		return 0
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	}
	return 0
}
