package tui

import (
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/owainlewis/neo/internal/agent"
	"github.com/owainlewis/neo/internal/logx"
	"github.com/owainlewis/neo/internal/skills"
)

func (m *model) submitUserTurn(displayText, agentText string, images []string) tea.Cmd {
	return m.submitUserTurnWithSkillExpansion(displayText, agentText, images, true)
}

func (m *model) steerActiveTurn(displayText, agentText string) {
	sent, used := skills.Expand(agentText, m.skills)
	if m.steer == nil || !m.steer(sent) {
		m.appendBlock(errorBlock{err: fmt.Errorf("this operation cannot be steered; use ctrl+enter to queue a follow-up")})
		return
	}
	m.resetInput()
	m.appendBlock(userBlock{text: displayText})
	m.pendingSteering = append(m.pendingSteering, displayText)
	if len(used) > 0 {
		m.appendBlock(noticeBlock{text: "applied skill: " + strings.Join(used, ", ")})
	}
	m.appendBlock(noticeBlock{text: "steering current turn"})
}

func (m *model) queueFollowUp(displayText string) {
	if m.queued != nil {
		m.appendBlock(errorBlock{err: fmt.Errorf("a follow-up is already queued")})
		return
	}
	if strings.HasPrefix(displayText, "/") || strings.HasPrefix(displayText, "!") {
		m.appendBlock(errorBlock{err: fmt.Errorf("commands cannot be queued; wait for the turn to finish or use $skill in a chat message")})
		return
	}
	agentText, images := extractImagePaths(displayText)
	m.queued = &queuedTurn{displayText: displayText, agentText: agentText, images: images}
	m.resetInput()
	m.appendBlock(noticeBlock{text: "queued next: " + oneLine(displayText)})
}

func (m *model) restoreInput(texts ...string) {
	current := strings.TrimSpace(m.input.Value())
	if current != "" {
		texts = append(texts, current)
	}
	if len(texts) == 0 {
		return
	}
	m.input.SetValue(strings.Join(texts, "\n"))
	m.syncInputHeight()
	m.layout()
}

func (m *model) submitUserTurnWithSkillExpansion(displayText, agentText string, images []string, expandSkillRefs bool) tea.Cmd {
	// The previous turn's checklist stays in the transcript but stops being
	// the live one, so a new plan never inherits stale running items. Workflow
	// events travel on a buffered channel, so the generation advances per
	// turn: a late event from the previous turn is then ignored rather than
	// restored as the live plan.
	m.workflow = nil
	m.clearInflight()
	m.conversationGeneration++
	m.appendBlock(userBlock{text: displayText})
	if len(images) > 0 {
		m.appendBlock(noticeBlock{text: "attached image: " + strings.Join(shortPaths(images), ", ")})
	}
	sent := agentText
	if expandSkillRefs {
		var used []string
		sent, used = skills.Expand(agentText, m.skills)
		if len(used) > 0 {
			m.appendBlock(noticeBlock{text: "applied skill: " + strings.Join(used, ", ")})
		}
	}
	m.busy = true
	m.busySince = time.Now()
	m.turn = turnStats{}
	m.setDotColor(colDotThinking)
	return m.startSend(displayText, sent, images)
}

// handleSlashCommand parses slash commands. Called only when input begins
// with '/'.
func (m *model) handleSlashCommand(line string) tea.Cmd {
	parts := strings.Fields(line)
	cmd := parts[0]
	if m.busy && slashCommandRequiresIdle(cmd) {
		m.appendBlock(errorBlock{err: fmt.Errorf("%s is unavailable while a turn is running", cmd)})
		return nil
	}
	switch cmd {
	case "/help":
		m.appendBlock(helpBlock{commands: m.slashCommands()})
	case "/model":
		m.openModelBrowser()
	case "/clear":
		m.resetConversation()
		if err := m.persistSession(); err != nil {
			m.appendBlock(errorBlock{err: err})
		}
	case "/quit", "/exit":
		return m.quitNow()
	default:
		if sk, ok := m.slashSkill(cmd); ok {
			if m.busy {
				m.appendBlock(errorBlock{err: fmt.Errorf("%s is unavailable while a turn is running", cmd)})
				return nil
			}
			args := strings.TrimSpace(strings.TrimPrefix(line, cmd))
			expanded := skills.ExpandInvocation(sk, args)
			send := m.submitUserTurnWithSkillExpansion(line, expanded, nil, false)
			m.turn.label = skills.DisplayName(sk.Name)
			m.appendBlock(noticeBlock{text: "applied skill: " + sk.Name})
			return send
		}
		m.appendBlock(errorBlock{err: fmt.Errorf("unknown command: %s — try /help", cmd)})
	}
	return nil
}

// quitNow leaves immediately, whether or not a turn is running. It is the
// escape hatch for a turn that will not unwind: ctrl+c asks the turn to cancel
// and then waits for it, so a tool that ignores its context can leave the UI
// waiting. This does not wait.
//
// The session is saved on the way out, but a failed save does not block the
// exit — the user asked to leave.
func (m *model) quitNow() tea.Cmd {
	logx.Debug("tui quit command", "busy", m.busy)
	if m.sendCancel != nil {
		m.sendCancel()
		m.sendCancel = nil
	}
	if err := m.persistSession(); err != nil {
		m.appendBlock(errorBlock{err: fmt.Errorf("save session: %w", err)})
	}
	m.quitting = true
	return tea.Quit
}

func slashCommandRequiresIdle(cmd string) bool {
	switch cmd {
	case "/clear", "/model":
		return true
	default:
		return false
	}
}

func (m *model) updateInlinePickers() {
	m.updateSlashPicker()
	if m.picker.visible {
		m.hideFilePicker()
		return
	}
	m.updateFilePicker()
}

func (m *model) inlinePickerView() string {
	if out := m.slashPickerView(); out != "" {
		return out
	}
	return m.filePickerView()
}

// handleBangCommand parses !shell aliases. Called only when input begins with
// '!'. The command is intentionally not appended as a user chat message.
func (m *model) handleBangCommand(line string) tea.Cmd {
	command := strings.TrimSpace(strings.TrimPrefix(line, "!"))
	if command == "" {
		m.appendBlock(errorBlock{err: fmt.Errorf("type a shell command after !, for example !git status")})
		return nil
	}
	if m.busy {
		m.appendBlock(errorBlock{err: fmt.Errorf("! is unavailable while a turn is running")})
		return nil
	}
	m.busy = true
	m.busySince = time.Now()
	m.turn = turnStats{direct: true}
	m.setDotColor(colDotThinking)
	return m.startTool("bash", map[string]any{"command": command})
}

func (m *model) finishApproval(ok bool) {
	if m.approval == nil {
		return
	}
	m.approval.reply <- ok
	if ok {
		logx.Debug("tui approval answered", "tool", m.approval.req.ToolName, "approved", true)
		m.appendBlock(noticeBlock{text: "approved " + m.approval.req.ToolName})
	} else {
		logx.Debug("tui approval answered", "tool", m.approval.req.ToolName, "approved", false)
		m.appendBlock(noticeBlock{text: "denied " + m.approval.req.ToolName})
	}
	m.approval = nil
}

func (m *model) resultSummary(err error, elapsed time.Duration) (resultSummaryBlock, bool) {
	if !m.turn.direct && m.turn.tools == 0 && !m.turn.workflow && m.turn.label == "" {
		return resultSummaryBlock{}, false
	}
	maxTurns := errors.Is(err, agent.ErrMaxTurns)
	workflowDone, workflowFailed, workflowSkipped := 0, 0, 0
	workflowTotal := 0
	if m.workflow != nil {
		workflowDone, workflowFailed, workflowSkipped = workflowCounts(m.workflow.items)
		workflowTotal = len(m.workflow.items)
	}
	// Tool failures are intermediate warnings when the agent recovers and
	// completes the turn. Direct commands and failed workflow items are final
	// outcomes, so their receipts stay visibly incomplete.
	failed := !maxTurns && (err != nil || (m.turn.direct && m.turn.errors > 0) || workflowFailed > 0)
	skillLabel := strings.TrimSpace(m.turn.label)
	label := skillLabel
	if label == "" {
		label = "Done"
	}
	if maxTurns {
		if skillLabel != "" {
			label = skillLabel + " paused"
		} else {
			label = "Paused"
		}
	} else if m.turn.label == "" && m.workflow != nil && strings.TrimSpace(m.workflow.title) != "" {
		label = strings.TrimSpace(m.workflow.title)
	} else if m.turn.direct {
		label = "Command complete"
		if failed {
			label = "Command finished with issues"
		}
	} else if failed {
		if skillLabel != "" {
			label = skillLabel + " finished with issues"
		} else {
			label = "Finished with issues"
		}
	}

	parts := []string{}
	if workflowTotal > 0 {
		outcome := fmt.Sprintf("%d/%d complete", workflowDone, workflowTotal)
		if workflowDone == workflowTotal {
			outcome = fmt.Sprintf("%d/%d verified", workflowDone, workflowTotal)
		}
		parts = append(parts, outcome)
		if workflowFailed > 0 {
			parts = append(parts, fmt.Sprintf("%d failed", workflowFailed))
		}
		if workflowSkipped > 0 {
			parts = append(parts, fmt.Sprintf("%d skipped", workflowSkipped))
		}
	} else if m.turn.tools > 0 && !m.turn.direct {
		parts = append(parts, fmt.Sprintf("%d %s", m.turn.tools, plural("tool", m.turn.tools)))
	}
	if m.turn.errors > 0 && !failed {
		parts = append(parts, fmt.Sprintf("recovered from %d tool %s", m.turn.errors, plural("error", m.turn.errors)))
	}
	if maxTurns {
		parts = append(parts, "reply to continue")
	}
	return resultSummaryBlock{label: label, detail: strings.Join(parts, " · "), elapsed: elapsed, failed: failed}, true
}

func plural(word string, n int) string {
	if n == 1 {
		return word
	}
	return word + "s"
}
