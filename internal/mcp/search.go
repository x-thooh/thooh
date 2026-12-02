package mcp

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/x-thooh/thooh/internal/llm"
	"github.com/x-thooh/thooh/internal/tools"
)

// defaultSearchLimit is how many tools one mcp_search loads when the model
// does not ask for more. Eight keeps the next provider declarations small
// while still offering a real choice.
const defaultSearchLimit = 8

// Cand is one search candidate: a tool on a specific server.
type Cand struct {
	Server *Server
	Info   ToolInfo
}

// searchHit scores one candidate against the query. Ranking rules, from
// strongest to weakest:
//   - exact: the query equals the tool's local name;
//   - cov: how many distinct query terms the tool matched anywhere;
//   - name: how many of those matched in the name, worth more than any
//     number of description mentions;
//   - desc: description-only matches, the weakest signal;
//   - idx: stable order, so ties keep server listing order.
type searchHit struct {
	cand  Cand
	exact bool
	cov   int
	name  int
	desc  int
	idx   int
}

// rankTools orders candidates for a query. A tool matching more of the
// query's terms beats one matching fewer, whatever the individual scores;
// among those, name hits outrank description hits. The design is deliberately
// tiny: tool collections here are in the hundreds, not millions, and the
// goal is one good search per turn, not a ranker to tune.
func rankTools(query string, cands []Cand) []searchHit {
	terms := tokenize(query)
	hits := make([]searchHit, 0, len(cands))
	for i, c := range cands {
		h := searchHit{cand: c, idx: i}
		if query != "" && strings.EqualFold(query, c.Info.Name) {
			h.exact = true
		}
		name := strings.ToLower(c.Info.Name)
		desc := strings.ToLower(c.Info.Description)
		for _, term := range terms {
			switch {
			case term == "":
				continue
			case strings.Contains(name, term):
				h.name++
				h.cov++
			case strings.Contains(desc, term):
				h.desc++
				h.cov++
			}
		}
		if h.exact || h.cov > 0 {
			hits = append(hits, h)
		}
	}
	sort.SliceStable(hits, func(a, b int) bool {
		ha, hb := hits[a], hits[b]
		switch {
		case ha.exact != hb.exact:
			return ha.exact
		case ha.cov != hb.cov:
			return ha.cov > hb.cov
		case ha.name != hb.name:
			return ha.name > hb.name
		case ha.desc != hb.desc:
			return ha.desc > hb.desc
		default:
			return ha.idx < hb.idx
		}
	})
	return hits
}

// tokenize splits a query into lowercase alphanumeric terms.
func tokenize(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !isNameRune(r)
	})
}

// SearchTool is the mcp_search discovery tool. One call lists the configured
// lazy servers' tools matching a query, registers the matches in the
// registry, and reports what became available. Loaded tools join the next
// provider request's declarations automatically because the loop reads the
// registry spec list every turn.
type SearchTool struct {
	servers []*Server
	reg     *tools.Registry
	// origins maps a registered full tool name to "server/tool" so a second
	// server whose sanitized name collides is skipped and reported instead of
	// silently replacing the first.
	origins map[string]string
}

// NewSearchTool builds the discovery tool for the lazily exposed servers.
func NewSearchTool(servers []*Server, reg *tools.Registry) *SearchTool {
	return &SearchTool{servers: servers, reg: reg, origins: map[string]string{}}
}

// Name returns the fixed registration name.
func (t *SearchTool) Name() string { return "mcp_search" }

// Spec declares mcp_search to providers.
func (t *SearchTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        "mcp_search",
		Description: "Discover tools exposed by MCP servers. Matching tools are loaded for the following calls; search once per need with a few descriptive words.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{"type": "string", "description": "Terms describing the capability, e.g. 'search code in repositories'."},
				"limit": map[string]any{"type": "number", "description": fmt.Sprintf("Maximum tools to load (default %d).", defaultSearchLimit)},
			},
			"required": []string{"query"},
		},
	}
}

// Run searches the lazy servers, registers matches, and reports the outcome.
// A server that cannot be connected is reported once in the result and
// skipped; one failed server does not fail the search.
func (t *SearchTool) Run(ctx context.Context, input map[string]any) (string, error) {
	query, ok := input["query"].(string)
	if !ok || strings.TrimSpace(query) == "" {
		return "", fmt.Errorf("mcp_search: input needs a non-empty query string")
	}
	limit := defaultSearchLimit
	if v, ok := input["limit"].(float64); ok && int(v) > 0 && int(v) < 64 {
		limit = int(v)
	}
	var cands []Cand
	var problems []string
	for _, s := range t.servers {
		infos, err := s.Tools(ctx)
		if err != nil {
			problems = append(problems, fmt.Sprintf("server %q unreachable: %v", s.Entry().Name, err))
			continue
		}
		for _, info := range infos {
			cands = append(cands, Cand{Server: s, Info: info})
		}
	}
	hits := rankTools(query, cands)
	if len(hits) > limit {
		hits = hits[:limit]
	}
	var loaded, conflicts []string
	for _, h := range hits {
		name := ToolName(h.cand.Server.Entry().Name, h.cand.Info.Name)
		origin := h.cand.Server.Entry().Name + "/" + h.cand.Info.Name
		if prev, dup := t.origins[name]; dup && prev != origin {
			conflicts = append(conflicts, fmt.Sprintf("skipped %s from %q: name collides with %q", name, h.cand.Server.Entry().Name, prev))
			continue
		}
		t.origins[name] = origin
		t.reg.Register(NewTool(h.cand.Server, h.cand.Info))
		desc := h.cand.Info.Description
		if desc == "" {
			desc = fmt.Sprintf("Tool %s of server %s.", h.cand.Info.Name, h.cand.Server.Entry().Name)
		}
		loaded = append(loaded, fmt.Sprintf("%s — %s", name, desc))
	}
	var b strings.Builder
	if len(loaded) > 0 {
		fmt.Fprintf(&b, "Loaded %d tool(s) for the following calls:\n", len(loaded))
		for _, l := range loaded {
			fmt.Fprintf(&b, "- %s\n", l)
		}
	} else {
		b.WriteString("No tools matched; rephrase the query or raise the limit.\n")
	}
	for _, c := range conflicts {
		fmt.Fprintf(&b, "%s\n", c)
	}
	for _, p := range problems {
		fmt.Fprintf(&b, "%s\n", p)
	}
	return strings.TrimRight(b.String(), "\n"), nil
}
