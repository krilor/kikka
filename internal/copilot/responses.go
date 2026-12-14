package copilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/krilor/kikka/internal/chat"
)

type responsesTool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type responsesRequest struct {
	Model        string          `json:"model"`
	Instructions string          `json:"instructions,omitempty"`
	Input        []responsesItem `json:"input"`
	Tools        []responsesTool `json:"tools,omitempty"`
	Store        bool            `json:"store"`
}

// responsesItem is one input item: a message, a function call or a function
// call output, told apart by Type.
type responsesItem struct {
	Type      string `json:"type,omitempty"`
	Role      string `json:"role,omitempty"`
	Content   string `json:"content,omitempty"`
	CallID    string `json:"call_id,omitempty"`
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
	Output    string `json:"output,omitempty"`
}

type responsesResponse struct {
	Status string `json:"status"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
	IncompleteDetails *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Output []struct {
		Type      string `json:"type"`
		CallID    string `json:"call_id"`
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
		Content   []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"output"`
	Usage struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
		TotalTokens  int `json:"total_tokens"`
	} `json:"usage"`
}

func toResponsesRequest(req chat.Request) responsesRequest {
	out := responsesRequest{Model: req.Model, Instructions: req.System}
	for _, t := range req.Tools {
		out.Tools = append(out.Tools, responsesTool{
			Type:        "function",
			Name:        t.Function.Name,
			Description: t.Function.Description,
			Parameters:  t.Function.Parameters,
		})
	}
	for _, m := range req.Messages {
		switch m.Role {
		case chat.Tool:
			out.Input = append(out.Input, responsesItem{Type: "function_call_output", CallID: m.ToolCallID, Output: m.Content})
		case chat.Assistant:
			if m.Content != "" {
				out.Input = append(out.Input, responsesItem{Type: "message", Role: "assistant", Content: m.Content})
			}
			for _, tc := range m.ToolCalls {
				out.Input = append(out.Input, responsesItem{Type: "function_call", CallID: tc.ID, Name: tc.Function.Name, Arguments: tc.Function.Arguments})
			}
		default:
			out.Input = append(out.Input, responsesItem{Type: "message", Role: string(m.Role), Content: m.Content})
		}
	}
	return out
}

func fromResponsesResponse(r responsesResponse) (chat.Response, error) {
	if r.Error != nil {
		return chat.Response{}, fmt.Errorf("responses: %s", r.Error.Message)
	}
	msg := chat.Message{Role: chat.Assistant}
	var text []string
	for _, o := range r.Output {
		switch o.Type {
		case "message":
			for _, c := range o.Content {
				if c.Type == "output_text" {
					text = append(text, c.Text)
				}
			}
		case "function_call":
			msg.ToolCalls = append(msg.ToolCalls, chat.ToolCall{
				ID:       o.CallID,
				Type:     "function",
				Function: chat.Call{Name: o.Name, Arguments: o.Arguments},
			})
		}
	}
	msg.Content = strings.Join(text, "\n")

	finish := "stop"
	switch {
	case len(msg.ToolCalls) > 0:
		finish = "tool_calls"
	case r.Status == "incomplete" && r.IncompleteDetails != nil:
		finish = r.IncompleteDetails.Reason
	case r.Status != "" && r.Status != "completed":
		finish = r.Status
	}
	if len(msg.ToolCalls) == 0 && msg.Content == "" && finish == "stop" {
		return chat.Response{}, errors.New("responses: no output in response")
	}
	return chat.Response{
		Message:      msg,
		FinishReason: finish,
		Usage: chat.Usage{
			PromptTokens:     r.Usage.InputTokens,
			CompletionTokens: r.Usage.OutputTokens,
			TotalTokens:      r.Usage.TotalTokens,
		},
	}, nil
}

// completeResponses sends the conversation to /responses.
func (c *Client) completeResponses(ctx context.Context, req chat.Request) (chat.Response, error) {
	body, err := json.Marshal(toResponsesRequest(req))
	if err != nil {
		return chat.Response{}, err
	}

	c.Log.Log("model_request", map[string]any{"path": endpointResponses, "body": json.RawMessage(body)})
	start := time.Now()
	status, data, err := c.do(ctx, http.MethodPost, endpointResponses, body)
	c.Log.Log("model_response", map[string]any{
		"status":      status,
		"duration_ms": time.Since(start).Milliseconds(),
		"body":        raw(data),
		"error":       errString(err),
	})
	if err != nil {
		return chat.Response{}, err
	}
	if status != http.StatusOK {
		return chat.Response{}, fmt.Errorf("responses: %d: %s", status, strings.TrimSpace(string(data)))
	}
	var out responsesResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return chat.Response{}, fmt.Errorf("responses: %w", err)
	}
	return fromResponsesResponse(out)
}
