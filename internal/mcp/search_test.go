package mcp

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/x-thooh/thooh/internal/tools"
)

func cand(name, desc string, idx int) Cand {
	return Cand{
		Server: NewServer(entryFor("srv")),
		Info:   ToolInfo{Name: name, Description: desc, InputSchema: []byte(`{"type":"object"}`)},
	}
}

var errFakeDial = errors.New("dial refused")

func names(hits []searchHit) []string {
	out := make([]string, 0, len(hits))
	for _, h := range hits {
		out = append(out, h.cand.Info.Name)
	}
	return out
}

func TestRankExactNameFirst(t *testing.T) {
	hits := rankTools("publish", []Cand{
		cand("search", "publish and manage publications", 0),
		cand("publish", "push an artifact out", 1),
		cand("logs", "read publish logs of releases", 2),
	})
	if got := names(hits); got[0] != "publish" {
		t.Fatalf("exact name not first: %v", got)
	}
}

func TestRankCoverageBeatsSingleHit(t *testing.T) {
	// window matches both query terms in its description; peek only one.
	hits := rankTools("log window", []Cand{
		cand("peek", "inspect a window frame", 0),
		cand("window", "tail service logs in a live window", 1),
	})
	if got := names(hits); got[0] != "window" {
		t.Fatalf("two-term coverage should win: %v", got)
	}
}

func TestRankNameHitBeatsDescriptionHits(t *testing.T) {
	// the name matches one term; the other tool only mentions it in prose.
	hits := rankTools("screenshot", []Cand{
		cand("capture", "take a screenshot of many screens, screenshot galleries included", 0),
		cand("screenshot", "capture the display", 1),
	})
	if got := names(hits); got[0] != "screenshot" {
		t.Fatalf("name hit should outweigh description hits: %v", got)
	}
}

func TestRankStableOrderOnTies(t *testing.T) {
	cands := []Cand{
		cand("alpha", "search things", 0),
		cand("beta", "search stuff", 1),
	}
	hits := rankTools("search", cands)
	if got := names(hits); got[0] != "alpha" || got[1] != "beta" {
		t.Fatalf("ties must keep listing order: %v", got)
	}
}

func TestRankDropsUnmatched(t *testing.T) {
	hits := rankTools("database", []Cand{
		cand("search", "search code", 0),
		cand("query_db", "run sql against the database", 1),
	})
	if len(hits) != 1 || hits[0].cand.Info.Name != "query_db" {
		t.Fatalf("unmatched tool not dropped: %+v", hits)
	}
}

func TestTokenizeLowercasesAndSplits(t *testing.T) {
	got := tokenize("Search-Code, in Repos!")
	want := []string{"search", "code", "in", "repos"}
	if len(got) != len(want) {
		t.Fatalf("tokenize = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("tokenize = %v, want %v", got, want)
		}
	}
}

func TestSearchToolLoadsIntoRegistry(t *testing.T) {
	reg := tools.NewRegistry()
	s, _ := newPipeServer(t, testTools())
	defer func() { _ = s.Close() }()
	st := NewSearchTool([]*Server{s}, reg)
	out, err := st.Run(context.Background(), map[string]any{"query": "search documents"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(out, "Loaded 1 tool(s)") || !strings.Contains(out, "mcp__fake__search") {
		t.Fatalf("output = %q", out)
	}
	if _, ok := reg.Get("mcp__fake__search"); !ok {
		t.Fatal("matched tool not registered")
	}
	// search again: already-loaded tool is refreshed, not duplicated
	if _, err := st.Run(context.Background(), map[string]any{"query": "search documents"}); err != nil {
		t.Fatalf("Run again: %v", err)
	}
	if got := len(reg.Names()); got != 1 {
		t.Fatalf("registry has %d tools, want 1", got)
	}
}

func TestSearchToolUnreachableServerReported(t *testing.T) {
	reg := tools.NewRegistry()
	broken := NewServer(entryFor("broken"))
	broken.dial = func(Entry) (transport, error) { return nil, errFakeDial }
	st := NewSearchTool([]*Server{broken}, reg)
	out, err := st.Run(context.Background(), map[string]any{"query": "anything"})
	if err != nil {
		t.Fatalf("one dead server must not fail the search: %v", err)
	}
	if !strings.Contains(out, `server "broken" unreachable`) {
		t.Fatalf("missing unreachable report: %q", out)
	}
	if !strings.Contains(out, "No tools matched") {
		t.Fatalf("expected no-match line: %q", out)
	}
}

func TestSearchToolRejectsEmptyQuery(t *testing.T) {
	st := NewSearchTool(nil, tools.NewRegistry())
	if _, err := st.Run(context.Background(), map[string]any{"query": "  "}); err == nil {
		t.Fatal("empty query must error")
	}
}

func TestSearchToolLimit(t *testing.T) {
	reg := tools.NewRegistry()
	s, _ := newPipeServer(t, testTools())
	defer func() { _ = s.Close() }()
	st := NewSearchTool([]*Server{s}, reg)
	out, err := st.Run(context.Background(), map[string]any{"query": "search publish documents artifact", "limit": 1.0})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(out, "Loaded 1 tool(s)") {
		t.Fatalf("limit not applied: %q", out)
	}
}

func TestSearchToolConflictSkipped(t *testing.T) {
	reg := tools.NewRegistry()
	// two servers whose names sanitize to the same prefix, both exposing "get"
	a, _ := newPipeServer(t, []ToolInfo{{Name: "get", InputSchema: []byte(`{"type":"object"}`)}})
	defer func() { _ = a.Close() }()
	b, _ := newPipeServer(t, []ToolInfo{{Name: "get", InputSchema: []byte(`{"type":"object"}`)}})
	defer func() { _ = b.Close() }()
	a.entry.Name = "my-server"
	b.entry.Name = "my_server"
	st := NewSearchTool([]*Server{a, b}, reg)
	out, err := st.Run(context.Background(), map[string]any{"query": "get"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(out, "name collides") {
		t.Fatalf("conflict not reported: %q", out)
	}
	if got := len(reg.Names()); got != 1 {
		t.Fatalf("registry has %d tools after conflict, want 1", got)
	}
}
