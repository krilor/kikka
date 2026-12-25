// Package chat holds the Responses-format types used by the harness.
package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

type Role string

const (
	System    Role = "system"
	Developer Role = "developer"
	User      Role = "user"
	Assistant Role = "assistant"
)

const (
	Message            = "message"
	FunctionCallItem   = "function_call"
	FunctionCallOutput = "function_call_output"
)

// Timing is local metadata: At is when an event completed and Elapsed is how
// long it took. A zero At means timing was not recorded.
type Timing struct {
	At      time.Time     `json:"at"`
	Elapsed time.Duration `json:"elapsed_ns"`
}

// Item is a Responses input or output item. Fields not used by the harness
// (such as item IDs and encrypted reasoning) are preserved for replay.
type Item struct {
	Type      string          `json:"type"`
	Role      Role            `json:"role,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
	CallID    string          `json:"call_id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Arguments *string         `json:"arguments,omitempty"`
	Output    json.RawMessage `json:"output,omitempty"`
	Status    string          `json:"status,omitempty"`
	Timing    Timing          `json:"-"` // Never sent to the provider.
	Usage     Usage           `json:"-"` // Display-only; recorded once per response.
	Summary   string          `json:"-"` // Display-only tool call title.
	extra     map[string]json.RawMessage
}

func (i *Item) UnmarshalJSON(data []byte) error {
	type fields Item
	var known fields
	if err := json.Unmarshal(data, &known); err != nil {
		return err
	}
	if err := json.Unmarshal(data, &known.extra); err != nil {
		return err
	}
	for _, key := range []string{"type", "role", "content", "call_id", "name", "arguments", "output", "status"} {
		delete(known.extra, key)
	}
	if len(known.extra) == 0 {
		known.extra = nil
	}
	*i = Item(known)
	return nil
}

func (i Item) MarshalJSON() ([]byte, error) {
	type fields Item
	data, err := json.Marshal(fields(i))
	if err != nil || len(i.extra) == 0 {
		return data, err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, err
	}
	maps.Copy(all, i.extra)
	return json.Marshal(all)
}

func textJSON(text string) json.RawMessage {
	data, _ := json.Marshal(text) // A string always marshals successfully.
	return data
}

// TextMessage constructs a new message using the Responses easy-input shape.
func TextMessage(role Role, text string) Item {
	return Item{Type: Message, Role: role, Content: textJSON(text)}
}

// DeveloperMessage adds a context type and optional source to a developer message.
func DeveloperMessage(contextType, from, text string) Item {
	attr := strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;", ">", "&gt;")
	header := fmt.Sprintf(`<context type="%s"`, attr.Replace(contextType))
	if from != "" {
		header += fmt.Sprintf(` from="%s"`, attr.Replace(from))
	}
	return TextMessage(Developer, header+"/>\n\n"+text)
}

// EnsureDeveloperContext prefixes unannotated developer messages with a generic
// context header, leaving messages that already carry one unchanged.
func EnsureDeveloperContext(items []Item) []Item {
	for i := range items {
		if items[i].Type != Message || items[i].Role != Developer {
			continue
		}
		text := items[i].Text()
		if strings.HasPrefix(text, "<context ") && strings.Contains(text, "/>\n\n") {
			continue
		}
		items[i] = DeveloperMessage("message", "", text)
	}
	return items
}

// AssistantMessage constructs output text and refusal parts for a translated reply.
func AssistantMessage(text *string, refusal, status string) Item {
	parts := make([]map[string]any, 0, 2)
	if text != nil {
		parts = append(parts, map[string]any{"type": "output_text", "text": *text, "annotations": []any{}})
	}
	if refusal != "" {
		parts = append(parts, map[string]any{"type": "refusal", "refusal": refusal})
	}
	content, _ := json.Marshal(parts)
	return Item{Type: Message, Role: Assistant, Content: content, Status: status}
}

func ToolResult(id, output string) Item {
	return Item{Type: FunctionCallOutput, CallID: id, Output: textJSON(output)}
}

// Text extracts the renderable text without changing the original content parts.
func (i Item) Text() string {
	switch i.Type {
	case FunctionCallOutput:
		return contentText(i.Output)
	case Message:
		return contentText(i.Content)
	default:
		return ""
	}
}

func contentText(content json.RawMessage) string {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return text
	}
	var parts []struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Refusal string `json:"refusal"`
	}
	if json.Unmarshal(content, &parts) != nil {
		return ""
	}
	var out strings.Builder
	for _, part := range parts {
		switch part.Type {
		case "input_text", "output_text":
			out.WriteString(part.Text)
		case "refusal":
			out.WriteString(part.Refusal)
		}
	}
	return out.String()
}

type FunctionCall struct {
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

func (c FunctionCall) Item() Item {
	return Item{Type: FunctionCallItem, CallID: c.CallID, Name: c.Name, Arguments: &c.Arguments}
}

func (i Item) Call() FunctionCall {
	call := FunctionCall{CallID: i.CallID, Name: i.Name}
	if i.Arguments != nil {
		call.Arguments = *i.Arguments
	}
	return call
}

type ToolDef struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
	Strict      bool            `json:"strict"`
}

type Request struct {
	Model   string    `json:"model"`
	Input   []Item    `json:"input"`
	Tools   []ToolDef `json:"tools,omitempty"`
	Store   bool      `json:"store"`
	Include []string  `json:"include,omitempty"`
}

type InputTokenDetails struct {
	CachedTokens int `json:"cached_tokens"`
}

type Usage struct {
	InputTokens        int               `json:"input_tokens"`
	OutputTokens       int               `json:"output_tokens"`
	TotalTokens        int               `json:"total_tokens"`
	InputTokensDetails InputTokenDetails `json:"input_tokens_details,omitzero"`
	CostCents          float64           `json:"cost_cents,omitempty"`
	CostReported       bool              `json:"cost_reported,omitempty"` // At least some usage had billing details.
}

func (u *Usage) Add(other Usage) {
	u.InputTokens += other.InputTokens
	u.OutputTokens += other.OutputTokens
	u.TotalTokens += other.TotalTokens
	u.InputTokensDetails.CachedTokens += other.InputTokensDetails.CachedTokens
	u.CostCents += other.CostCents
	u.CostReported = u.CostReported || other.CostReported
}

type IncompleteDetails struct {
	Reason string `json:"reason"`
}

type ResponseError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type Response struct {
	Output            []Item             `json:"output"`
	Status            string             `json:"status"`
	Error             *ResponseError     `json:"error"`
	IncompleteDetails *IncompleteDetails `json:"incomplete_details"`
	Usage             Usage              `json:"usage"`
}

// AppendOutput records response metadata on the appended items, preferring the
// assistant text row for usage and falling back to a tool call or the first row.
func (r Response) AppendOutput(input []Item, timing Timing) []Item {
	start := len(input)
	input = append(input, r.Output...)
	items := input[start:]
	if len(items) == 0 {
		return input
	}
	for i := range items {
		items[i].Timing = timing
	}
	row := slices.IndexFunc(items, func(item Item) bool { return item.Type == Message && item.Role == Assistant })
	if row < 0 {
		row = slices.IndexFunc(items, func(item Item) bool { return item.Type == FunctionCallItem })
	}
	items[max(row, 0)].Usage = r.Usage
	return input
}

// ModelCost contains catalog prices per 1 million tokens.
type ModelCost struct {
	Input      string
	Output     string
	CacheWrite string
	CacheRead  string
}

type Model struct {
	ID   string
	Cost *ModelCost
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

// Pending returns unanswered calls from the current turn, in input order.
func Pending(items []Item) []FunctionCall {
	start := len(items)
	for start > 0 {
		i := items[start-1]
		if i.Type == Message && i.Role != Assistant {
			break
		}
		start--
	}
	answered := make(map[string]bool)
	for _, i := range items[start:] {
		if i.Type == FunctionCallOutput {
			answered[i.CallID] = true
		}
	}
	var pending []FunctionCall
	for _, i := range items[start:] {
		if i.Type == FunctionCallItem && (i.Status == "" || i.Status == "completed") && !answered[i.CallID] {
			pending = append(pending, i.Call())
		}
	}
	return pending
}

// Describe renders a function call for a human.
func (c FunctionCall) Describe() string {
	if c.Name == BashTool {
		var args struct {
			Command string `json:"command"`
		}
		if json.Unmarshal([]byte(c.Arguments), &args) == nil && args.Command != "" {
			return args.Command
		}
	}
	return fmt.Sprintf("%s(%s)", c.Name, strings.TrimSpace(c.Arguments))
}

// BashTool is the name of the tool that runs a bash command.
const BashTool = "bash"

// BashToolDef is the definition of the bash tool.
func BashToolDef() ToolDef {
	return ToolDef{
		Type:        "function",
		Name:        BashTool,
		Description: "Run a bash command in a fresh shell in the working directory. Returns combined output and exit status; output and runtime are capped. Use uv for Python scripts when available.\nEdit calls also return a diagnostics section.",
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "command": {
      "type": "string",
      "description": "The bash command to run."
    },
    ` + IntentProperty + `
  },
  "required": ["command", "intent"]
}`),
	}
}

// ToolDefinitions returns the base tools shared by the main agent and minions.
func ToolDefinitions(bashEnvironment string) []ToolDef {
	bash := BashToolDef()
	if bashEnvironment != "" {
		bash.Description += "\n" + bashEnvironment
	}
	return []ToolDef{bash}
}
