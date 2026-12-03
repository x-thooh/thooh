package tui

import (
	"strings"

	"charm.land/glamour/v2"
	"charm.land/lipgloss/v2"
)

// inputMaxRows caps how tall the input grows; beyond that the textarea
// scrolls internally.
const inputMaxRows = 8

// transcriptProgressGapHeight reserves breathing room between scrollable
// output and the fixed workflow/status area below it.
const transcriptProgressGapHeight = 1

const minimumTranscriptHeight = 1

// syncInputHeight re-runs layout when the textarea's (self-managed, soft-wrap
// aware) height has changed since the last frame, so the viewport resizes to
// make room. The textarea recalculates its own height on every edit because
// DynamicHeight is enabled; we only react to the result.
func (m *model) syncInputHeight() {
	if m.input.Height() != m.lastInputHeight {
		m.lastInputHeight = m.input.Height()
		m.layout()
	}
}

func (m *model) layout() {
	followOutput := m.viewport.AtBottom()
	previousOffset := m.viewport.YOffset()
	vpH := m.height - m.fixedChromeHeight()
	if vpH < minimumTranscriptHeight {
		vpH = minimumTranscriptHeight
	}
	m.viewport.SetWidth(m.width)
	m.viewport.SetHeight(vpH)
	// A shorter viewport otherwise looks manually scrolled even when it was
	// following the bottom before surrounding UI grew.
	if followOutput {
		m.viewport.GotoBottom()
	} else {
		m.viewport.SetYOffset(previousOffset)
	}
	m.input.SetWidth(m.width - 2)
	if m.md != nil && m.mdWidth != m.width-2 {
		// Re-create renderer at the new width so code blocks wrap nicely.
		// Use the cached style name — no re-probing the terminal here.
		if r, err := glamour.NewTermRenderer(
			glamour.WithStandardStyle(m.mdStyleName),
			glamour.WithWordWrap(m.width-2),
		); err == nil {
			m.md = r
			m.mdWidth = m.width - 2
		}
	}
}

func (m *model) statusLineHeight() int {
	return 1
}

func (m *model) fixedChromeHeight() int {
	return m.baseChromeHeight() + m.pickerPanelHeight()
}

func (m *model) baseChromeHeight() int {
	inputHeight := m.input.Height() + 2 // textarea body + top/bottom padding
	return inputHeight + transcriptProgressGapHeight + 3 + m.statusLineHeight()
}

func (m *model) pickerPanelHeight() int {
	return lipgloss.Height(m.inlinePickerView())
}

func (m *model) maxInlinePickerRows() int {
	return max(m.height-m.baseChromeHeight()-minimumTranscriptHeight, 0)
}

func (m *model) appendBlock(b block) {
	m.blocks = append(m.blocks, b)
	m.refreshViewport()
}

func (m *model) toggleLatestToolResultExpansion() bool {
	for i := len(m.blocks) - 1; i >= 0; i-- {
		b, ok := m.blocks[i].(toolResultBlock)
		if !ok || !b.isTruncated() {
			continue
		}
		b.expanded = !b.expanded
		m.blocks[i] = b
		m.invalidateRenderedFrom(i)
		m.refreshViewport()
		return true
	}
	return false
}

func (m *model) refreshViewport() {
	if m.width == 0 {
		return
	}
	followOutput := m.viewport.AtBottom()
	previousOffset := m.viewport.YOffset()
	if m.renderedWidth != m.width {
		m.rendered = m.rendered[:0]
		m.renderedWidth = m.width
	}
	if len(m.rendered) > len(m.blocks) {
		m.rendered = m.rendered[:len(m.blocks)]
	}
	var sb strings.Builder
	for i, b := range m.blocks {
		if i > 0 {
			sb.WriteString(blockSeparator(m.blocks[i-1], b))
		}
		if i < len(m.rendered) && !mutableBlock(b) {
			sb.WriteString(m.rendered[i])
		} else {
			out := b.render(m.width, m.md)
			if i < len(m.rendered) {
				m.rendered[i] = out
			} else {
				m.rendered = append(m.rendered, out)
			}
			sb.WriteString(out)
		}
		sb.WriteString("\n")
	}
	m.viewport.SetContent(sb.String())
	if followOutput {
		m.viewport.GotoBottom()
	} else {
		m.viewport.SetYOffset(previousOffset)
	}
}

// mutableBlock reports whether a block is updated in place after it is
// appended, which makes its cached rendering stale.
func mutableBlock(b block) bool {
	switch b.(type) {
	case *workflowBlock, *streamBlock:
		return true
	}
	return false
}

// blockIndex finds an appended block by identity, for callers that replace or
// drop one in place. It returns -1 when the block is no longer in the list.
func (m *model) blockIndex(b block) int {
	for i, candidate := range m.blocks {
		if candidate == b {
			return i
		}
	}
	return -1
}

// invalidateRenderedFrom drops cached renderings from index i onward. Callers
// that replace a value block in m.blocks use it before refreshing.
func (m *model) invalidateRenderedFrom(i int) {
	if i < len(m.rendered) {
		m.rendered = m.rendered[:i]
	}
}

func blockSeparator(previous, next block) string {
	previousTool, previousOK := previous.(toolCallBlock)
	nextTool, nextOK := next.(toolCallBlock)
	if previousOK && nextOK && !previousTool.verbose && !nextTool.verbose {
		return ""
	}
	return "\n"
}
