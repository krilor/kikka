// Package minion runs a delegated task in an isolated conversation.
package minion

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/krilor/kikka/internal/chat"
	"github.com/krilor/kikka/internal/tools"
)

const (
	Tool      = "minion"
	Blocking  = "blocking"
	Eager     = "eager"
	Lazy      = "lazy"
	Timeout   = 10 * time.Minute
	maxRounds = 20
)

type Task struct {
	Prompt string      `json:"prompt"`
	Mode   string      `json:"mode"`
	Intent chat.Intent `json:"intent"`
}

func Parse(arguments string) (Task, error) {
	var task Task
	if err := json.Unmarshal([]byte(arguments), &task); err != nil || strings.TrimSpace(task.Prompt) == "" {
		return task, fmt.Errorf("expected a non-empty prompt, a mode, and intent (discovery, edit, verification, or review)")
	}
	if err := task.Intent.Validate(); err != nil {
		return task, err
	}
	switch task.Mode {
	case Blocking, Eager, Lazy:
		return task, nil
	default:
		return task, fmt.Errorf("unknown mode %q; use blocking, eager, or lazy", task.Mode)
	}
}

func Definition() chat.ToolDef {
	return chat.ToolDef{
		Type: "function", Name: Tool,
		Description: "Delegate a self-contained task to a sub-agent with bash access in the same working directory. " +
			"It sees only your prompt and the shared instructions, not this conversation. Coordinate concurrent work to avoid conflicting edits. " +
			"Do not perform delegated work yourself while a minion is working on it; continue only with independent work or wait for the result. " +
			"Blocking returns the result directly. To run multiple blocking minions in parallel, return all their tool calls in a single turn. " +
			"Eager starts in the background and reports on the next parent request after it finishes. " +
			"Lazy also starts in the background, but waits for all background minions before ending the parent turn.",
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "prompt": {"type": "string", "description": "The task and all context the minion needs."},
    "mode": {"type": "string", "enum": ["blocking", "eager", "lazy"]},
    ` + chat.IntentProperty + `
  },
  "required": ["prompt", "mode", "intent"],
  "additionalProperties": false
}`),
	}
}

// Run uses the same provider and bash executor as the parent, but does not
// expose delegation recursively. req is a fresh, worker-owned request. onItems
// receives newly appended items and each model response’s usage for display.
// The observer must not retain or modify the slice.
func Run(ctx context.Context, provider chat.Provider, log *slog.Logger, executor tools.Executor, id string, req chat.Request, onItems func([]chat.Item, chat.Usage)) (string, error) {
	for range maxRounds {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		start := time.Now()
		resp, err := provider.Complete(ctx, req)
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
		} else if err == nil && resp.Error != nil {
			err = fmt.Errorf("%s", resp.Error.Message)
		}
		if err != nil {
			onItems(nil, resp.Usage)
			return "", err
		}
		at := time.Now()
		first := len(req.Input)
		req.Input = resp.AppendOutput(req.Input, chat.Timing{At: at, Elapsed: at.Sub(start)})
		onItems(req.Input[first:], resp.Usage)
		if resp.Status != "" && resp.Status != "completed" {
			if details := resp.IncompleteDetails; details != nil && details.Reason != "" {
				return "", fmt.Errorf("response %s: %s", resp.Status, details.Reason)
			}
			return "", fmt.Errorf("response %s", resp.Status)
		}
		pending := chat.Pending(req.Input)
		if len(pending) == 0 {
			var text []string
			for _, item := range resp.Output {
				if item.Type == chat.Message && item.Role == chat.Assistant && strings.TrimSpace(item.Text()) != "" {
					text = append(text, item.Text())
				}
			}
			if len(text) == 0 {
				return "", fmt.Errorf("no final reply")
			}
			return strings.Join(text, "\n"), nil
		}
		for _, call := range pending {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			log.DebugContext(ctx, "minion_tool_call", "minion_id", id, "call", call)
			start := time.Now()
			output := executor.Execute(ctx, call)
			at := time.Now()
			log.DebugContext(ctx, "minion_tool_result", "minion_id", id, "call_id", call.CallID, "output", output, "duration_ms", at.Sub(start).Milliseconds())
			item := chat.ToolResult(call.CallID, output)
			item.Timing = chat.Timing{At: at, Elapsed: at.Sub(start)}
			req.Input = append(req.Input, item)
			onItems([]chat.Item{item}, chat.Usage{})
		}
	}
	return "", fmt.Errorf("request limit reached")
}
