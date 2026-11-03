package tui

import (
	"fmt"
	"image/color"
	"sort"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/owainlewis/neo/internal/workflow"
)

// setDotColor swaps the spinner's foreground so the pulsing dot reflects
// the current state (thinking vs. tool-active). Called from Update on the
// transitions that actually change state.
func (m *model) setDotColor(c color.Color) {
	m.spin.Style = lipgloss.NewStyle().Foreground(c)
}

func (m *model) statusLine() string {
	if !m.busy {
		// Idle is intentionally quiet; input discovery lives in the splash.
		dot := lipgloss.NewStyle().Foreground(colDotReady).Render("●")
		return truncate(" "+dot+" "+styMuted.Render("ready"), max(m.width, 1))
	}

	elapsed := time.Since(m.busySince)

	fullHint := "↩ steer · ctrl+↩ queue · esc interrupt"
	compactHint := "esc interrupt"
	if m.approval != nil {
		fullHint = "esc to deny"
		compactHint = "esc deny"
	} else if m.queued != nil && m.turn.direct {
		fullHint = "next queued · esc interrupt"
		compactHint = "queued · esc interrupt"
	} else if m.queued != nil {
		fullHint = "next queued · ↩ steer · esc interrupt"
		compactHint = "queued · esc interrupt"
	} else if m.turn.direct {
		fullHint = "ctrl+↩ queue · esc interrupt"
	}
	activity := m.statusActivity()
	prefix := " " + m.spin.View() + " "
	timing := " · " + formatElapsedCompact(elapsed)
	minimumActivityWidth := 28
	if m.approval != nil {
		minimumActivityWidth = 16
	}
	hint := statusHintForWidth(m.width-lipgloss.Width(prefix)-lipgloss.Width(timing), fullHint, compactHint, minimumActivityWidth)
	suffix := timing
	if hint != "" {
		suffix += "   " + hint
	}
	activityWidth := max(m.width-lipgloss.Width(prefix)-lipgloss.Width(suffix), 1)
	line := prefix + styLabel.Render(truncate(activity, activityWidth)) + styDim.Render(suffix)
	return truncate(line, max(m.width, 1))
}

func statusHintForWidth(available int, full, compact string, minimumActivityWidth int) string {
	// Keep enough room for primary states such as "3 subagents in parallel".
	// Controls degrade from full to compact before useful activity disappears.
	if lipgloss.Width(full)+3+minimumActivityWidth <= available {
		return full
	}
	if lipgloss.Width(compact)+3+minimumActivityWidth <= available {
		return compact
	}
	return ""
}

func (m *model) statusActivity() string {
	parts := []string{}
	if m.turn.label != "" {
		parts = append(parts, m.turn.label)
	}
	if m.approval != nil {
		parts = append(parts, "Waiting for approval")
		return strings.Join(parts, " · ")
	}
	if workflow := m.workflowProgress(); workflow != "" {
		parts = append(parts, workflow)
	}
	if running := m.inflightTools(); len(running) > 1 {
		noun := "tools"
		if allAgents(running) {
			noun = "subagents"
		}
		parts = append(parts, fmt.Sprintf("%d %s in parallel", len(running), noun))
	} else if len(running) == 1 {
		parts = append(parts, capitalize(toolVerb(running[0].name, running[0].args)))
	}
	if len(parts) == 0 {
		if m.turn.tools > 0 {
			return "Reviewing results"
		}
		return "Understanding request"
	}
	return strings.Join(parts, " · ")
}

func allAgents(calls []*toolCallBlock) bool {
	for _, call := range calls {
		if call.name != "agent" {
			return false
		}
	}
	return len(calls) > 0
}

// trackToolCall records a started tool call so the status line can describe
// it and its receipt can carry an elapsed time.
func (m *model) trackToolCall(id string, tc *toolCallBlock) {
	if m.inflight == nil {
		m.inflight = map[string]*toolCallBlock{}
	}
	m.inflight[id] = tc
}

// finishToolCall removes and returns the tracked call, or nil if unknown.
func (m *model) finishToolCall(id string) *toolCallBlock {
	tc := m.inflight[id]
	delete(m.inflight, id)
	return tc
}

func (m *model) clearInflight() { m.inflight = nil }

// inflightTools lists running calls oldest first, so a single running call
// is described deterministically.
func (m *model) inflightTools() []*toolCallBlock {
	out := make([]*toolCallBlock, 0, len(m.inflight))
	for _, tc := range m.inflight {
		out = append(out, tc)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].startAt.Before(out[j].startAt) })
	return out
}

func (m *model) workflowProgress() string {
	if m.workflow == nil || len(m.workflow.items) == 0 {
		return ""
	}
	for i, item := range m.workflow.items {
		if item.Status == workflow.Running {
			return fmt.Sprintf("%d/%d %s", i+1, len(m.workflow.items), oneLine(item.Text))
		}
	}
	done, failed, skipped := workflowCounts(m.workflow.items)
	finished := done + failed + skipped
	if finished == len(m.workflow.items) {
		if failed > 0 {
			return fmt.Sprintf("%d/%d Plan finished · %d failed", finished, len(m.workflow.items), failed)
		}
		if skipped > 0 {
			return fmt.Sprintf("%d/%d Plan complete · %d skipped", finished, len(m.workflow.items), skipped)
		}
		return fmt.Sprintf("%d/%d Plan complete", finished, len(m.workflow.items))
	}
	title := strings.TrimSpace(m.workflow.title)
	if title == "" {
		title = "Plan"
	}
	return fmt.Sprintf("%d/%d %s", finished, len(m.workflow.items), oneLine(title))
}

func formatElapsedCompact(d time.Duration) string {
	seconds := int(d.Seconds())
	if seconds < 60 {
		return fmt.Sprintf("%ds", seconds)
	}
	return fmt.Sprintf("%dm %02ds", seconds/60, seconds%60)
}

func capitalize(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func formatElapsed(d time.Duration) string {
	if d > 0 && d < time.Second {
		return "<1s"
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	m := int(d / time.Minute)
	s := int(d/time.Second) % 60
	return fmt.Sprintf("%dm%02ds", m, s)
}

func (m *model) footerLine() string {
	left := m.cwd
	if m.branch != "" && m.branch != "no-git" {
		left += " · " + m.branch
	}
	right := backendLabel(m.providerTag, m.modelTag)
	line := left
	if right != "" {
		gap := m.width - lipgloss.Width(left) - lipgloss.Width(right)
		if gap > 0 {
			line += strings.Repeat(" ", gap) + right
		} else {
			line += "  " + right
		}
	}
	return styFooter.Render(truncate(line, max(m.width, 1)))
}
