package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/x-thooh/thooh/internal/llm"
	"github.com/x-thooh/thooh/internal/logx"
	"github.com/x-thooh/thooh/internal/tools"
)

func (a *Agent) run(ctx context.Context) (string, error) {
	var finalText strings.Builder
	for turn := 0; turn < a.cfg.MaxTurns; turn++ {
		provider, model, compactor := a.backend()
		logx.Debug("agent turn start",
			"turn", turn+1,
			"max_turns", a.cfg.MaxTurns,
			"messages", len(a.messages),
			"provider", provider.Name(),
			"model", model,
		)
		compaction, err := compactor.Compact(ctx, a.messages, a.promptTokens)
		a.usage = addUsage(a.usage, compaction.Usage)
		if err != nil {
			logx.Debug("agent compaction error", "turn", turn+1, "error", err.Error())
			a.emit(Event{Kind: EventError, Err: err})
			return "", err
		}
		a.messages = compaction.Messages
		stream := &streamText{emit: a.emit}
		resp, err := provider.Complete(ctx, llm.Request{
			Model:        model,
			System:       a.cfg.System,
			SystemBlocks: a.cfg.SystemBlocks,
			Messages:     a.messages,
			Tools:        a.cfg.Tools.Specs(),
			OnDelta:      stream.push,
		})
		stream.flush()
		if err != nil {
			logx.Debug("agent provider error", "turn", turn+1, "error", err.Error())
			a.emit(Event{Kind: EventError, Err: err})
			return "", err
		}
		a.usage = addUsage(a.usage, resp.Usage)
		a.promptTokens = resp.Usage.PromptTokens()
		logx.Debug("agent provider response",
			"turn", turn+1,
			"stop_reason", resp.StopReason,
			"content_blocks", len(resp.Content),
			"usage", resp.Usage,
		)

		// Build the assistant message and any matching tool_results, but do not
		// commit either to the transcript until both are ready. This guarantees
		// the transcript never contains a tool_use without its tool_result, even
		// if a tool panics or an early return is added later.
		assistantMsg := llm.Message{Role: llm.RoleAssistant, Content: resp.Content}
		if !knownStopReason(resp.StopReason) {
			a.appendSafeAssistantMessage(resp.Content)
			a.processResponseText(resp.Content, &finalText)
			err := fmt.Errorf("%w %q from %s", ErrUnexpectedStopReason, resp.StopReason, provider.Name())
			logx.Debug("agent unexpected stop reason", "turn", turn+1, "stop_reason", resp.StopReason)
			a.emit(Event{Kind: EventError, Err: err})
			return strings.TrimSpace(finalText.String()), err
		}
		if resp.StopReason == "refusal" {
			a.appendSafeAssistantMessage(resp.Content)
			a.processResponseText(resp.Content, &finalText)
			if err := ctx.Err(); err != nil {
				logx.Debug("agent turn canceled after provider refusal", "turn", turn+1, "error", err.Error())
				a.emit(Event{Kind: EventError, Err: err})
				return strings.TrimSpace(finalText.String()), err
			}
			steering, closed := a.takeSteering(true)
			if !closed {
				content := a.appendSteering(nil, steering)
				a.messages = append(a.messages, llm.Message{Role: llm.RoleUser, Content: content})
				continue
			}
			logx.Debug("agent turn refused", "turn", turn+1)
			a.emit(Event{Kind: EventDone})
			return strings.TrimSpace(finalText.String()), nil
		}
		if resp.StopReason == "tool_use" && !hasToolUse(resp.Content) {
			// Nothing to execute means nothing to reply with, so the next
			// request would be identical and the loop would spin to MaxTurns.
			// An adapter bug or an unfamiliar provider dialect should fail
			// closed after one call, not burn 500.
			a.appendSafeAssistantMessage(resp.Content)
			a.processResponseText(resp.Content, &finalText)
			err := fmt.Errorf("%w (from %s)", ErrMissingToolCall, provider.Name())
			logx.Debug("agent tool_use stop with no tool call", "turn", turn+1)
			a.emit(Event{Kind: EventError, Err: err})
			return strings.TrimSpace(finalText.String()), err
		}
		if resp.StopReason == "model_context_window_exceeded" {
			a.appendSafeAssistantMessage(resp.Content)
			a.processResponseText(resp.Content, &finalText)
			logx.Debug("agent model context window exceeded", "turn", turn+1)
			a.emit(Event{Kind: EventError, Err: ErrContextWindowExceeded})
			return strings.TrimSpace(finalText.String()), ErrContextWindowExceeded
		}
		toolResults, steering := a.processResponseContent(ctx, resp.Content, &finalText)

		a.messages = append(a.messages, assistantMsg)
		if len(toolResults) > 0 {
			if err := ctx.Err(); err != nil {
				a.messages = append(a.messages, llm.Message{Role: llm.RoleUser, Content: toolResults})
				logx.Debug("agent turn canceled after tool results", "turn", turn+1, "error", err.Error())
				a.emit(Event{Kind: EventError, Err: err})
				return strings.TrimSpace(finalText.String()), err
			}
			if len(steering) == 0 {
				steering, _ = a.takeSteering(false)
			}
			toolResults = a.appendSteering(toolResults, steering)
			a.messages = append(a.messages, llm.Message{Role: llm.RoleUser, Content: toolResults})
			continue
		}

		if resp.StopReason == "end_turn" || resp.StopReason == "stop_sequence" || resp.StopReason == "" {
			if err := ctx.Err(); err != nil {
				logx.Debug("agent turn canceled after provider response", "turn", turn+1, "error", err.Error())
				a.emit(Event{Kind: EventError, Err: err})
				return strings.TrimSpace(finalText.String()), err
			}
			steering, closed := a.takeSteering(true)
			if !closed {
				content := a.appendSteering(nil, steering)
				a.messages = append(a.messages, llm.Message{Role: llm.RoleUser, Content: content})
				continue
			}
			logx.Debug("agent turn complete", "turn", turn+1, "stop_reason", resp.StopReason)
			a.emit(Event{Kind: EventDone})
			return strings.TrimSpace(finalText.String()), nil
		}
		if resp.StopReason == "max_tokens" {
			logx.Debug("agent max output tokens", "turn", turn+1)
			a.emit(Event{Kind: EventError, Err: ErrMaxOutputTokens})
			return strings.TrimSpace(finalText.String()), ErrMaxOutputTokens
		}
		if resp.StopReason == "pause_turn" {
			if err := ctx.Err(); err != nil {
				logx.Debug("agent turn canceled while paused", "turn", turn+1, "error", err.Error())
				a.emit(Event{Kind: EventError, Err: err})
				return strings.TrimSpace(finalText.String()), err
			}
			logx.Debug("agent provider requested continuation", "turn", turn+1)
			continue
		}
	}
	logx.Debug("agent max turns reached", "max_turns", a.cfg.MaxTurns)
	a.emit(Event{Kind: EventMaxTurnsReached, MaxTurns: a.cfg.MaxTurns, Err: ErrMaxTurns})
	return strings.TrimSpace(finalText.String()), ErrMaxTurns
}

func knownStopReason(reason string) bool {
	switch reason {
	case "", "end_turn", "stop_sequence", "tool_use", "max_tokens", "refusal", "pause_turn", "model_context_window_exceeded":
		return true
	default:
		return false
	}
}

// appendSafeAssistantMessage records the non-tool content of a terminal or
// rejected response. Tool calls are excluded because these branches do not run
// them, and persisting an unmatched tool_use would make the next request invalid.
func (a *Agent) appendSafeAssistantMessage(content []llm.ContentBlock) {
	safe := make([]llm.ContentBlock, 0, len(content))
	for _, block := range content {
		if block.Type != "tool_use" {
			safe = append(safe, block)
		}
	}
	if len(safe) == 0 {
		return
	}
	a.messages = append(a.messages, llm.Message{Role: llm.RoleAssistant, Content: safe})
}

func skippedToolResults(content []llm.ContentBlock, reason string) []llm.ContentBlock {
	var results []llm.ContentBlock
	for _, block := range content {
		if block.Type != "tool_use" {
			continue
		}
		results = append(results, llm.ContentBlock{
			Type:      "tool_result",
			ToolUseID: block.ID,
			Content:   reason,
			IsError:   true,
		})
	}
	return results
}

type preparedToolCall struct {
	block            llm.ContentBlock
	tool             tools.Tool
	approvalRequired bool
	lookupErr        string
	groupID          string
	groupSize        int
	groupPos         int
}

type toolOutcome struct {
	text    string
	isError bool
}

func (a *Agent) processResponseContent(ctx context.Context, content []llm.ContentBlock, finalText *strings.Builder) ([]llm.ContentBlock, []string) {
	var results []llm.ContentBlock
	hasTools := hasToolUse(content)
	for i := 0; i < len(content); {
		block := content[i]
		if block.Type == "text" {
			a.appendResponseText(block.Text, hasTools, finalText)
			i++
			continue
		}
		if block.Type != "tool_use" {
			i++
			continue
		}

		if reason, steering := a.executionStop(ctx); reason != "" {
			results = append(results, skippedToolResults(content[i:], reason)...)
			return results, steering
		}

		if !a.cfg.Tools.ParallelSafe(block.Name, block.Input) {
			result := a.executeSerialBlock(ctx, block)
			results = append(results, result)
			i++
			if reason, steering := a.executionStop(ctx); reason != "" {
				results = append(results, skippedToolResults(content[i:], reason)...)
				return results, steering
			}
			continue
		}

		j := i
		for j < len(content) && content[j].Type == "tool_use" && a.cfg.Tools.ParallelSafe(content[j].Name, content[j].Input) {
			j++
		}
		prepared := make([]preparedToolCall, 0, j-i)
		for _, candidate := range content[i:j] {
			prepared = append(prepared, a.prepareTool(candidate))
		}
		processed, batchResults, steering := a.executePreparedCalls(ctx, prepared)
		results = append(results, batchResults...)
		if processed < len(prepared) || len(steering) > 0 || ctx.Err() != nil {
			reason := "skipped because the user steered the active turn"
			if ctx.Err() != nil {
				reason = "skipped because the active turn was canceled"
			}
			results = append(results, skippedToolResults(content[i+processed:], reason)...)
			return results, steering
		}
		i = j
	}
	return results, nil
}

// processResponseText preserves useful text from a response whose tool calls
// must not run, such as a refusal, context limit, or unknown stop reason.
func (a *Agent) processResponseText(content []llm.ContentBlock, finalText *strings.Builder) {
	hasTools := hasToolUse(content)
	for _, block := range content {
		if block.Type == "text" {
			a.appendResponseText(block.Text, hasTools, finalText)
		}
	}
}

func (a *Agent) appendResponseText(text string, commentary bool, finalText *strings.Builder) {
	if text == "" {
		return
	}
	kind := EventAssistantText
	if commentary {
		kind = EventAssistantCommentary
	}
	a.emit(Event{Kind: kind, Text: text})
	finalText.WriteString(text)
	finalText.WriteString("\n")
}
