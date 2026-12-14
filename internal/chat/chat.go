// Package chat holds the provider-independent types used to talk to a model.
package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type Role string

const (
	System    Role = "system"
	User      Role = "user"
	Assistant Role = "assistant"
	Tool      Role = "tool"
)

// ToolCall is a model's request to run a tool.
type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function Call   `json:"function"`
}

type Call struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type Message struct {
	Role       Role       `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

// ToolDef describes a tool the model may call.
type ToolDef struct {
	Type     string      `json:"type"`
	Function FunctionDef `json:"function"`
}

type FunctionDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type Request struct {
	Model    string
	System   string
	Messages []Message
	Tools    []ToolDef
}

type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type Response struct {
	Message      Message
	FinishReason string
	Usage        Usage
}

type Model struct {
	ID string
	// Endpoints are the API endpoints the provider says serve the model.
	Endpoints []string
	// Selectable reports whether the harness can talk to the model.
	Selectable bool
	// Note explains why a model is not selectable, or any caveat.
	Note string
}

// Provider is an inference backend.
type Provider interface {
	Models(ctx context.Context) ([]Model, error)
	Complete(ctx context.Context, req Request) (Response, error)
}

// Pending returns the tool calls of the last assistant message that have no
// tool result yet.
func Pending(msgs []Message) []ToolCall {
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Role == Tool {
			continue
		}
		if m.Role != Assistant {
			return nil
		}
		answered := map[string]bool{}
		for _, r := range msgs[i+1:] {
			answered[r.ToolCallID] = true
		}
		var out []ToolCall
		for _, tc := range m.ToolCalls {
			if !answered[tc.ID] {
				out = append(out, tc)
			}
		}
		return out
	}
	return nil
}

// Describe renders a tool call for a human.
func (tc ToolCall) Describe() string {
	if tc.Function.Name == BashTool {
		var args struct {
			Command string `json:"command"`
		}
		if json.Unmarshal([]byte(tc.Function.Arguments), &args) == nil && args.Command != "" {
			return args.Command
		}
	}
	return fmt.Sprintf("%s(%s)", tc.Function.Name, strings.TrimSpace(tc.Function.Arguments))
}

// BashTool is the name of the only tool: it runs a bash command.
const BashTool = "bash"

// BashToolDef is the definition of the bash tool.
func BashToolDef() ToolDef {
	return ToolDef{
		Type: "function",
		Function: FunctionDef{
			Name: BashTool,
			Description: "Run a bash command in the working directory and return its combined stdout and stderr " +
				"followed by the exit code. Each call is a fresh shell, so state such as cd or exported variables " +
				"does not persist between calls. Long output is truncated and commands are killed after a timeout. " +
				"For writing python scripts, use uv (for example `uv run script.py`, or declare dependencies with " +
				"`uv run --with <package> script.py` or inline script metadata) instead of pip or bare python.",
			Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "command": {
      "type": "string",
      "description": "The bash command to run."
    }
  },
  "required": ["command"]
}`),
		},
	}
}
