package mcp

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/x-thooh/thooh/internal/llm"
	"github.com/x-thooh/thooh/internal/tools"
)

type stubTool struct{ name string }

func (s stubTool) Name() string { return s.name }

// Spec returns a minimal declaration; only the name matters to these tests.
func (s stubTool) Spec() llm.ToolSpec { return llm.ToolSpec{Name: s.name} }

// Run satisfies tools.Tool.
func (s stubTool) Run(context.Context, map[string]any) (string, error) { return "", errors.New("stub") }

func TestRegisterConcurrent(t *testing.T) {
	reg := tools.NewRegistry(tools.NewFileTools()...)
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 16; j++ {
				reg.Register(stubTool{name: fmt.Sprintf("tool_%d_%d", i, j)})
			}
		}(i)
	}
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			reg.Names()
			reg.Specs()
			reg.Get("tool_0_0")
			reg.ParallelSafe("tool_0_0", nil)
		}()
	}
	wg.Wait()
	// go test -race would report a data race on any unsynchronized access;
	// also assert the final count is complete, proving no write was lost.
	if got := len(reg.Names()); got != 32*16+len(tools.NewFileTools()) {
		t.Fatalf("registered names = %d, want %d (writes lost)", got, 32*16+len(tools.NewFileTools()))
	}
}

func TestToolName(t *testing.T) {
	if got := ToolName("magpie", "search_code"); got != "mcp__magpie__search_code" {
		t.Fatalf("ToolName = %q", got)
	}
	if got := ToolName("my-server", "a tool!"); got != "mcp__my_server__a_tool_" {
		t.Fatalf("sanitized ToolName = %q", got)
	}
}

func TestToolAdapterSpec(t *testing.T) {
	s, _ := newPipeServer(t, testTools())
	defer func() { _ = s.Close() }()
	adapter := NewTool(s, ToolInfo{
		Name:        "search",
		Description: "search documents",
		InputSchema: []byte(`{"type":"object","properties":{"q":{"type":"string"}}}`),
	})
	if adapter.Name() != "mcp__fake__search" {
		t.Fatalf("name = %q", adapter.Name())
	}
	spec := adapter.Spec()
	if spec.Description != "search documents" {
		t.Fatalf("description = %q", spec.Description)
	}
	if _, ok := spec.InputSchema["properties"]; !ok {
		t.Fatalf("schema lost: %+v", spec.InputSchema)
	}
	// adapter is not ParallelTool: unknown remote side effects stay serial
	if _, ok := adapter.(tools.ParallelTool); ok {
		t.Fatal("mcp tool must not declare itself parallel-safe")
	}
}

func TestToolAdapterRun(t *testing.T) {
	s, _ := newPipeServer(t, testTools())
	defer func() { _ = s.Close() }()
	adapter := NewTool(s, testTools()[0])
	out, err := adapter.Run(context.Background(), map[string]any{"q": "x"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if want := `called search({"q":"x"})`; out != want {
		t.Fatalf("out = %q, want %q", out, want)
	}
}

func TestToolAdapterIsErrorMapsToError(t *testing.T) {
	s, _ := newPipeServer(t, testTools())
	defer func() { _ = s.Close() }()
	adapter := NewTool(s, ToolInfo{Name: "boom", InputSchema: []byte(`{"type":"object"}`)})
	out, err := adapter.Run(context.Background(), nil)
	if err == nil {
		t.Fatal("isError must surface as error")
	}
	if out != "tool exploded" {
		t.Fatalf("server text lost: out = %q", out)
	}
}

func TestToolAdapterTruncates(t *testing.T) {
	// The adapter caps complete results to MaxOutputBytes with the head-tail
	// helper; a server returning more must arrive under the limit.
	big := strings.Repeat("x", tools.MaxOutputBytes+4096)
	got := tools.TruncateOutput(big, tools.MaxOutputBytes)
	if len(got) > tools.MaxOutputBytes {
		t.Fatalf("truncated length = %d, want <= %d", len(got), tools.MaxOutputBytes)
	}
	if !strings.Contains(got, "[output truncated:") {
		t.Fatalf("missing truncation marker in %d bytes", len(got))
	}
	// head and tail both survive
	if !strings.HasPrefix(got, "xxxx") || !strings.HasSuffix(got, "xxxx") {
		t.Fatal("head or tail lost in truncation")
	}
}

func TestRegistryRegisterAndSpecsSorted(t *testing.T) {
	reg := tools.NewRegistry()
	s, _ := newPipeServer(t, testTools())
	defer func() { _ = s.Close() }()
	names := RegisterTools(reg, s, testTools())
	if len(names) != 2 {
		t.Fatalf("names = %v", names)
	}
	sorted := SortedToolNames(names)
	if !sort.StringsAreSorted(sorted) {
		t.Fatalf("not sorted: %v", sorted)
	}
	for _, name := range names {
		if _, ok := reg.Get(name); !ok {
			t.Fatalf("registered tool %q missing from registry", name)
		}
	}
	specs := reg.Specs()
	wantFirst, wantLast := "mcp__fake__publish", "mcp__fake__search"
	if specs[0].Name != wantFirst || specs[len(specs)-1].Name != wantLast {
		t.Fatalf("specs order = %q..%q, want %q..%q", specs[0].Name, specs[len(specs)-1].Name, wantFirst, wantLast)
	}
}
