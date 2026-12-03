package tui

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/x-thooh/thooh/internal/agent"
	"github.com/x-thooh/thooh/internal/llm"
	"github.com/x-thooh/thooh/internal/logx"
	"github.com/x-thooh/thooh/internal/tools"
)

func (m *model) handleEvent(e agent.Event) {
	switch e.Kind {
	case agent.EventParallelStart:
		// Each call in the group also arrives as its own tool_call event, so
		// the group announcement carries nothing the transcript needs.
	case agent.EventAssistantText:
		// The response's own block supersedes whatever streamed in as
		// progress, so the answer is never rendered twice.
		m.dropStreamText()
		if strings.TrimSpace(e.Text) != "" {
			m.appendBlock(textBlock{text: e.Text})
		}
	case agent.EventAssistantCommentary:
		m.dropStreamText()
		if strings.TrimSpace(e.Text) != "" {
			m.appendBlock(thinkingBlock{text: e.Text})
		}
	case agent.EventReasoningDelta:
		m.appendStreamText(&m.streamReasoning, true, e.Text)
	case agent.EventAssistantDelta:
		m.appendStreamText(&m.streamText, false, e.Text)
	case agent.EventStreamReset:
		// A retried request restreams from the beginning.
		m.resetStream()
	case agent.EventSteeringApplied:
		if len(m.pendingSteering) > 0 {
			m.pendingSteering = m.pendingSteering[1:]
		}
	case agent.EventToolCall:
		if e.Name == "workflow" {
			m.turn.workflow = true
			// The workflow tool mutates the checklist through workflowEventMsg;
			// don't show a duplicate generic tool card.
			break
		}
		m.turn.tools++
		m.noteWorkflowActivity(capitalize(toolVerb(e.Name, e.Args)))
		tc := &toolCallBlock{name: e.Name, args: e.Args, startAt: time.Now(), verbose: m.verbose}
		m.trackToolCall(e.ToolUseID, tc)
		if m.verbose {
			m.appendBlock(*tc)
		}
	case agent.EventToolResult:
		if e.Name == "workflow" {
			// Successful workflow calls are represented by the checklist, but
			// failures may not produce a workflow event and must remain visible.
			if e.IsError {
				m.turn.errors++
				m.appendBlock(toolResultBlock{name: e.Name, text: e.Text, isError: true})
			}
			break
		}
		elapsed := time.Duration(0)
		completed := m.finishToolCall(e.ToolUseID)
		if completed != nil {
			elapsed = time.Since(completed.startAt)
		}
		// The agent tool reports a failed child inside a successful result.
		failed := e.IsError || (e.Name == "agent" && !runStepOK(e.Text))
		if failed {
			m.turn.errors++
		}
		if !m.verbose && !failed && completed != nil {
			completed.elapsed = elapsed
			m.appendBlock(*completed)
		}
		// In concise mode, routine successful result bodies add no scannable
		// information beyond the compact receipt, so only failures render.
		// Direct ! commands are user-requested output, not intermediate agent
		// activity, and must remain visible in either mode.
		if m.verbose || failed || m.turn.direct {
			m.appendBlock(toolResultBlock{name: e.Name, text: e.Text, isError: failed, elapsed: elapsed})
		}
	case agent.EventError:
		// The same error comes back from Send and is rendered once from
		// sendResultMsg, which also knows whether it was a cancellation.
	case agent.EventMaxTurnsReached:
		m.appendBlock(maxTurnsBlock{limit: e.MaxTurns, label: m.turn.label})
	case agent.EventDone:
		m.clearInflight()
		m.finishStream()
	}
}

func (m *model) appendTranscript(messages []llm.Message) {
	failedToolUses := failedTranscriptToolUseOccurrences(messages)
	for messageIndex, msg := range messages {
		switch msg.Role {
		case llm.RoleUser:
			var toolResults []llm.ContentBlock
			var textParts []string
			if strings.TrimSpace(msg.DisplayText) != "" {
				textParts = append(textParts, msg.DisplayText)
			}
			for _, block := range msg.Content {
				switch block.Type {
				case "text":
					if strings.TrimSpace(msg.DisplayText) != "" {
						continue
					}
					if strings.TrimSpace(block.Text) != "" {
						textParts = append(textParts, block.Text)
					}
				case "image":
					textParts = append(textParts, "[image]")
				case "tool_result":
					toolResults = append(toolResults, block)
				}
			}
			if len(textParts) > 0 {
				m.blocks = append(m.blocks, userBlock{text: strings.Join(textParts, "\n")})
			}
			for _, block := range toolResults {
				if m.verbose || block.IsError {
					m.blocks = append(m.blocks, toolResultBlock{text: block.Content, isError: block.IsError})
				}
			}
		case llm.RoleAssistant:
			hasTools := hasTranscriptToolUse(msg.Content)
			for blockIndex, block := range msg.Content {
				switch block.Type {
				case "text":
					if strings.TrimSpace(block.Text) != "" {
						if hasTools {
							m.blocks = append(m.blocks, thinkingBlock{text: block.Text})
						} else {
							m.blocks = append(m.blocks, textBlock{text: block.Text})
						}
					}
				case "tool_use":
					occurrence := transcriptToolUseOccurrence{message: messageIndex, block: blockIndex}
					if !m.verbose && failedToolUses[occurrence] {
						continue
					}
					m.blocks = append(m.blocks, toolCallBlock{name: block.Name, args: block.Input, verbose: m.verbose})
				}
			}
		}
	}
	m.refreshViewport()
}

type transcriptToolUseOccurrence struct {
	message int
	block   int
}

func failedTranscriptToolUseOccurrences(messages []llm.Message) map[transcriptToolUseOccurrence]bool {
	failed := make(map[transcriptToolUseOccurrence]bool)
	pending := make(map[string][]transcriptToolUseOccurrence)
	for messageIndex, msg := range messages {
		for blockIndex, block := range msg.Content {
			switch block.Type {
			case "tool_use":
				occurrence := transcriptToolUseOccurrence{message: messageIndex, block: blockIndex}
				pending[block.ID] = append(pending[block.ID], occurrence)
			case "tool_result":
				queue := pending[block.ToolUseID]
				if len(queue) == 0 {
					continue
				}
				occurrence := queue[0]
				pending[block.ToolUseID] = queue[1:]
				if block.IsError {
					failed[occurrence] = true
				}
			}
		}
	}
	return failed
}

func hasTranscriptToolUse(content []llm.ContentBlock) bool {
	for _, block := range content {
		if block.Type == "tool_use" {
			return true
		}
	}
	return false
}

func (m *model) startSend(displayText, text string, images []string) tea.Cmd {
	ctx := tools.WithConversationGeneration(m.ctx, m.conversationGeneration)
	ctx, cancel := context.WithCancel(ctx)
	m.sendCancel = cancel
	logx.Debug("tui send start", "images", len(images), "text", logx.SafeString(text, 240))
	return func() tea.Msg {
		_, err := m.ag.SendWithDisplay(ctx, text, displayText, images)
		result := sendResultMsg{err: err}
		result.saveAttempted, result.saveErr = runPersistence(m.afterSend)
		return result
	}
}

func (m *model) persistSession() error {
	attempted, err := runPersistence(m.afterSend)
	if !attempted {
		return nil
	}
	m.recordPersistenceResult(err)
	return err
}

func (m *model) recordPersistenceResult(err error) {
	m.persistenceErr = err
}

func runPersistence(afterSend func() error) (bool, error) {
	if afterSend == nil {
		return false, nil
	}
	return true, afterSend()
}

func (m *model) startTool(name string, input map[string]any) tea.Cmd {
	ctx := tools.WithConversationGeneration(m.ctx, m.conversationGeneration)
	ctx, cancel := context.WithCancel(ctx)
	m.sendCancel = cancel
	logx.Debug("tui tool start", "name", name, "args", logx.SafeAny(input))
	return func() tea.Msg {
		m.ag.RunTool(ctx, name, input)
		return sendResultMsg{}
	}
}

// shortPaths renders attachment paths as just their base names for the inline
// notice, so a long absolute path doesn't blow out the line.
func shortPaths(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = filepath.Base(p)
	}
	return out
}

func refreshBranch() tea.Cmd {
	return func() tea.Msg {
		return branchMsg{branch: gitBranch()}
	}
}

func gitBranch() string {
	out, err := exec.Command("git", "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return "no-git"
	}
	return strings.TrimSpace(string(out))
}

// appendStreamText grows the block text is streaming into, creating it on the
// first chunk. A block is reusable only while it is the newest one: a retry
// clears it in place, but once a tool card was appended the response has moved
// on, and refilling the old block would paint this text above that card.
func (m *model) appendStreamText(target **streamBlock, muted bool, text string) {
	if text == "" {
		return
	}
	if *target != nil && m.blockIndex(*target) != len(m.blocks)-1 {
		*target = nil
	}
	if *target == nil {
		*target = &streamBlock{muted: muted}
		m.appendBlock(*target)
	}
	(*target).text += text
	if i := m.blockIndex(*target); i >= 0 {
		m.invalidateRenderedFrom(i)
	}
	m.refreshViewport()
}

// dropStreamText removes the answer text still streaming in, because the
// response's own block is about to replace it.
//
// It sweeps every answer stream block, not just the tracked one. One response
// can interleave text → reasoning → text: the kind switch opens a second answer
// block and moves the pointer to it, so dropping only the pointer would leave
// the first fragment on screen and render the answer twice.
func (m *model) dropStreamText() {
	m.streamText = nil
	kept := m.blocks[:0]
	first := -1
	for i, b := range m.blocks {
		if sb, ok := b.(*streamBlock); ok && !sb.muted {
			if first < 0 {
				first = i
			}
			continue
		}
		kept = append(kept, b)
	}
	if first < 0 {
		return
	}
	m.blocks = kept
	m.invalidateRenderedFrom(first)
	m.refreshViewport()
}

// finishStream ends the request without dropping what it streamed: a turn that
// fails mid-answer leaves the partial text as the only copy of it.
//
// Empty streamed blocks are swept by scanning the transcript, not by checking
// the two pointers. The pointers can miss one: reasoning is newest → reset
// clears it in place and keeps the pointer → something else is appended → the
// next reasoning delta redirects that same pointer to a new block, leaving the
// cleared one unreachable. It would then render as a single blank line.
func (m *model) finishStream() {
	m.streamText = nil
	m.streamReasoning = nil
	m.sealAnswerBlocks()
	m.sweepEmptyStreamBlocks()
}

// sealAnswerBlocks turns the answer fragments streamed during the turn just
// ended into permanent blocks.
//
// A cancelled or failed turn keeps its partial answer because that text is the
// only copy of it. Leaving it as a streamBlock would make the next turn's
// dropStreamText sweep it away — that function has to clear *all* answer
// fragments of the current turn (one response can interleave text → reasoning →
// text), and it cannot tell this turn's from the last one's. Sealing at the end
// of the turn removes the ambiguity: what survives to the next turn is plain
// content, not a streaming block.
func (m *model) sealAnswerBlocks() {
	first := -1
	for i, b := range m.blocks {
		sb, ok := b.(*streamBlock)
		if !ok || sb.muted || sb.text == "" {
			continue
		}
		m.blocks[i] = textBlock{text: sb.text}
		if first < 0 {
			first = i
		}
	}
	if first < 0 {
		return
	}
	m.invalidateRenderedFrom(first)
	m.refreshViewport()
}

func (m *model) sweepEmptyStreamBlocks() {
	kept := m.blocks[:0]
	first := -1
	for i, b := range m.blocks {
		if sb, ok := b.(*streamBlock); ok && sb.text == "" {
			if first < 0 {
				first = i
			}
			continue
		}
		kept = append(kept, b)
	}
	if first < 0 {
		return
	}
	m.blocks = kept
	m.invalidateRenderedFrom(first)
	m.refreshViewport()
}

// resetStream ends the streamed text of an attempt that is starting over. A
// retry of the same request clears the block in place, so the second attempt
// replaces the first instead of stacking under it. Once the transcript moved on
// (a tool card followed that reasoning), the block is history and stays where
// it happened; the next text opens a new block below it.
func (m *model) resetStream() {
	m.dropStreamText()
	if m.streamReasoning == nil {
		return
	}
	index := m.blockIndex(m.streamReasoning)
	if index != len(m.blocks)-1 {
		m.streamReasoning = nil
		return
	}
	m.streamReasoning.text = ""
	m.invalidateRenderedFrom(index)
	m.refreshViewport()
}
