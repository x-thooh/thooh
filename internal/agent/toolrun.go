package agent

import (
	"context"
	"fmt"
	"sync"

	"github.com/owainlewis/neo/internal/llm"
	"github.com/owainlewis/neo/internal/logx"
	"github.com/owainlewis/neo/internal/tools"
)

// executePreparedCalls splits a run of parallel-safe calls around approval
// barriers. Approval matching was performed serially by prepareTool.
func (a *Agent) executePreparedCalls(ctx context.Context, calls []preparedToolCall) (int, []llm.ContentBlock, []string) {
	var results []llm.ContentBlock
	processed := 0
	for processed < len(calls) {
		if reason, steering := a.executionStop(ctx); reason != "" {
			return processed, results, steering
		}
		barrier := processed
		for barrier < len(calls) && !calls[barrier].approvalRequired {
			barrier++
		}
		if barrier > processed {
			segment := calls[processed:barrier]
			segmentResults := a.executePreparedGroup(ctx, segment)
			results = append(results, segmentResults...)
			processed = barrier
			if reason, steering := a.executionStop(ctx); reason != "" {
				return processed, results, steering
			}
		}
		if processed < len(calls) {
			call := calls[processed]
			results = append(results, a.executePreparedSerial(ctx, call))
			processed++
			if reason, steering := a.executionStop(ctx); reason != "" {
				return processed, results, steering
			}
		}
	}
	return processed, results, nil
}

func (a *Agent) executePreparedGroup(ctx context.Context, calls []preparedToolCall) []llm.ContentBlock {
	runnable := 0
	for _, call := range calls {
		if call.tool != nil && call.lookupErr == "" && !call.approvalRequired {
			runnable++
		}
	}
	if len(calls) < 2 || runnable < 2 {
		results := make([]llm.ContentBlock, 0, len(calls))
		for _, call := range calls {
			results = append(results, a.executePreparedSerial(ctx, call))
		}
		return results
	}

	a.groupSeq++
	groupID := fmt.Sprintf("parallel-%d", a.groupSeq)
	refs := make([]ToolCallRef, len(calls))
	for i, call := range calls {
		refs[i] = ToolCallRef{ID: call.block.ID, Name: call.block.Name, Args: cloneInput(call.block.Input)}
	}
	a.emit(Event{Kind: EventParallelStart, GroupID: groupID, GroupSize: len(calls), Calls: refs})
	for i, call := range calls {
		a.emit(toolEvent(EventToolCall, call.block, groupID, len(calls), i, "", false))
	}

	outcomes := make([]toolOutcome, len(calls))
	sem := make(chan struct{}, a.cfg.MaxParallelTools)
	var wg sync.WaitGroup
	for i, call := range calls {
		call.groupID = groupID
		call.groupSize = len(calls)
		call.groupPos = i
		if call.tool == nil || call.lookupErr != "" || call.approvalRequired {
			outcomes[i] = a.runPreparedTool(ctx, call)
			continue
		}
		wg.Add(1)
		go func(i int, call preparedToolCall) {
			defer wg.Done()
			if ctx.Err() != nil {
				outcomes[i] = toolOutcome{text: "skipped because the active turn was canceled", isError: true}
				return
			}
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
				if ctx.Err() != nil {
					outcomes[i] = toolOutcome{text: "skipped because the active turn was canceled", isError: true}
					return
				}
				outcomes[i] = a.runPreparedTool(ctx, call)
			case <-ctx.Done():
				outcomes[i] = toolOutcome{text: "skipped because the active turn was canceled", isError: true}
			}
		}(i, call)
	}
	wg.Wait()

	results := make([]llm.ContentBlock, len(calls))
	for i, call := range calls {
		outcome := outcomes[i]
		outcome.text = capToolResultContent(outcome.text)
		a.emit(toolEvent(EventToolResult, call.block, groupID, len(calls), i, outcome.text, outcome.isError))
		results[i] = toolResult(call.block.ID, outcome)
	}
	return results
}

func (a *Agent) executeSerialBlock(ctx context.Context, block llm.ContentBlock) llm.ContentBlock {
	return a.executePreparedSerial(ctx, a.prepareTool(block))
}

func (a *Agent) executePreparedSerial(ctx context.Context, call preparedToolCall) llm.ContentBlock {
	call.groupSize = 1
	a.emit(toolEvent(EventToolCall, call.block, "", 1, 0, "", false))
	outcome := a.runPreparedTool(ctx, call)
	outcome.text = capToolResultContent(outcome.text)
	a.emit(toolEvent(EventToolResult, call.block, "", 1, 0, outcome.text, outcome.isError))
	return toolResult(call.block.ID, outcome)
}

func toolEvent(kind EventKind, block llm.ContentBlock, groupID string, groupSize, groupPos int, text string, isError bool) Event {
	return Event{Kind: kind, Name: block.Name, Args: cloneInput(block.Input), ToolUseID: block.ID,
		GroupID: groupID, GroupSize: groupSize, GroupPos: groupPos, Text: text, IsError: isError}
}

func toolResult(id string, outcome toolOutcome) llm.ContentBlock {
	return llm.ContentBlock{Type: "tool_result", ToolUseID: id, Content: outcome.text, IsError: outcome.isError}
}

func (a *Agent) executionStop(ctx context.Context) (string, []string) {
	if ctx.Err() != nil {
		return "skipped because the active turn was canceled", nil
	}
	if pending, _ := a.takeSteering(false); len(pending) > 0 {
		return "skipped because the user steered the active turn", pending
	}
	return "", nil
}

func (a *Agent) appendSteering(content []llm.ContentBlock, steering []string) []llm.ContentBlock {
	for _, text := range steering {
		content = append(content, llm.ContentBlock{Type: "text", Text: text})
		a.emit(Event{Kind: EventSteeringApplied, Text: text})
	}
	return content
}

func hasToolUse(content []llm.ContentBlock) bool {
	for _, block := range content {
		if block.Type == "tool_use" {
			return true
		}
	}
	return false
}

func (a *Agent) runTool(ctx context.Context, name string, input map[string]any) (string, bool) {
	call := a.prepareTool(llm.ContentBlock{Type: "tool_use", Name: name, Input: input})
	outcome := a.runPreparedTool(ctx, call)
	return outcome.text, outcome.isError
}

// prepareTool performs lookup and approval matching on the coordinator
// goroutine. Approval itself remains deferred so it can act as a serial
// execution barrier.
func (a *Agent) prepareTool(block llm.ContentBlock) preparedToolCall {
	call := preparedToolCall{block: block}
	t, ok := a.cfg.Tools.Get(block.Name)
	if !ok {
		call.lookupErr = fmt.Sprintf("unknown tool: %s", block.Name)
		return call
	}
	call.tool = t
	if a.cfg.RequiresApproval != nil {
		call.approvalRequired = a.cfg.RequiresApproval(block.Name, block.Input)
	}
	return call
}

func (a *Agent) runPreparedTool(ctx context.Context, call preparedToolCall) toolOutcome {
	// The tool gets its own copy. call.block.Input belongs to the response that
	// becomes the assistant message in the transcript, and the Tool interface
	// does not promise not to mutate what it is given.
	name, input := call.block.Name, cloneInput(call.block.Input)
	ctx = tools.WithCallMetadata(ctx, tools.CallMetadata{
		ToolUseID: call.block.ID,
		GroupID:   call.groupID,
		GroupSize: call.groupSize,
		GroupPos:  call.groupPos,
	})
	logx.Debug("tool call", "name", name, "args", logx.SafeAny(input))
	if call.lookupErr != "" {
		logx.Debug("tool lookup failed", "name", name)
		return toolOutcome{text: call.lookupErr, isError: true}
	}
	if call.approvalRequired {
		if a.cfg.Approve == nil {
			logx.Debug("tool approval missing approver", "name", name)
			return toolOutcome{text: "tool approval required but no approver is configured", isError: true}
		}
		approved, err := a.cfg.Approve(ctx, ApprovalRequest{
			ToolName: name,
			Args:     cloneInput(input),
		})
		if err != nil {
			logx.Debug("tool approval error", "name", name, "error", err.Error())
			return toolOutcome{text: fmt.Sprintf("approval error: %v", err), isError: true}
		}
		if !approved {
			logx.Debug("tool denied by user", "name", name)
			return toolOutcome{text: "user denied this tool call", isError: true}
		}
		logx.Debug("tool approved", "name", name)
	}
	out, err := call.tool.Run(ctx, input)
	if err != nil {
		logx.Debug("tool error",
			"name", name,
			"error", err.Error(),
			"output", logx.PayloadValue(out),
		)
		return toolOutcome{text: fmt.Sprintf("error: %v\n%s", err, out), isError: true}
	}
	logx.Debug("tool result", "name", name, "output", logx.PayloadValue(out))
	return toolOutcome{text: out}
}
