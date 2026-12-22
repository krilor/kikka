package copilot

import (
	"encoding/json"
	"errors"

	"github.com/krilor/kikka/internal/chat"
)

type completionRequest struct {
	Model    string              `json:"model"`
	Messages []completionMessage `json:"messages"`
	Tools    []completionTool    `json:"tools,omitempty"`
}

type completionMessage struct {
	Role       chat.Role        `json:"role"`
	Content    *string          `json:"content,omitempty"`
	Refusal    string           `json:"refusal,omitempty"`
	ToolCalls  []completionCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
}

type completionFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type completionCall struct {
	ID       string             `json:"id"`
	Type     string             `json:"type"`
	Function completionFunction `json:"function"`
}

type completionTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Parameters  json.RawMessage `json:"parameters"`
		Strict      bool            `json:"strict"`
	} `json:"function"`
}

type completionResponse struct {
	Choices []struct {
		Message      completionMessage `json:"message"`
		FinishReason string            `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens        int                    `json:"prompt_tokens"`
		CompletionTokens    int                    `json:"completion_tokens"`
		TotalTokens         int                    `json:"total_tokens"`
		PromptTokensDetails chat.InputTokenDetails `json:"prompt_tokens_details"`
	} `json:"usage"`
	Billing copilotUsage `json:"copilot_usage"`
}

func toCompletionRequest(req chat.Request) completionRequest {
	out := completionRequest{Model: req.Model, Messages: make([]completionMessage, 0, len(req.Input)+1)}
	for _, t := range req.Tools {
		tool := completionTool{Type: t.Type}
		tool.Function.Name = t.Name
		tool.Function.Description = t.Description
		tool.Function.Parameters = t.Parameters
		tool.Function.Strict = t.Strict
		out.Tools = append(out.Tools, tool)
	}
	// Chat Completions requires the assistant's calls in one message followed
	// immediately by their corresponding tool results. Reasoning and other
	// Responses-only items have no representation on this endpoint.
	var assistant *completionMessage
	flush := func() {
		if assistant != nil {
			out.Messages = append(out.Messages, *assistant)
			assistant = nil
		}
	}
	for _, item := range req.Input {
		switch item.Type {
		case chat.Message:
			text := item.Text()
			if item.Role != chat.Assistant {
				flush()
				out.Messages = append(out.Messages, completionMessage{Role: item.Role, Content: &text})
				continue
			}
			if assistant == nil {
				assistant = &completionMessage{Role: chat.Assistant}
			}
			if assistant.Content != nil {
				text = *assistant.Content + "\n" + text
			}
			assistant.Content = &text
		case chat.FunctionCallItem:
			if item.Status != "" && item.Status != "completed" {
				continue
			}
			if assistant == nil {
				assistant = &completionMessage{Role: chat.Assistant}
			}
			call := item.Call()
			assistant.ToolCalls = append(assistant.ToolCalls, completionCall{
				ID: call.CallID, Type: "function",
				Function: completionFunction{Name: call.Name, Arguments: call.Arguments},
			})
		case chat.FunctionCallOutput:
			flush()
			text := item.Text()
			out.Messages = append(out.Messages, completionMessage{Role: "tool", ToolCallID: item.CallID, Content: &text})
		}
	}
	flush()
	return out
}

func fromCompletionResponse(r completionResponse) (chat.Response, error) {
	out := chat.Response{Usage: chat.Usage{
		InputTokens: r.Usage.PromptTokens, OutputTokens: r.Usage.CompletionTokens, TotalTokens: r.Usage.TotalTokens,
		InputTokensDetails: r.Usage.PromptTokensDetails,
	}}
	r.Billing.applyCost(&out.Usage)
	if len(r.Choices) == 0 {
		return out, errors.New("chat completion: no choices in response")
	}
	out.Status = "completed"
	choice := r.Choices[0]
	switch choice.FinishReason {
	case "", "stop", "tool_calls":
	case "length":
		out.IncompleteDetails = &chat.IncompleteDetails{Reason: "max_output_tokens"}
	case "content_filter":
		out.IncompleteDetails = &chat.IncompleteDetails{Reason: "content_filter"}
	default:
		out.IncompleteDetails = &chat.IncompleteDetails{Reason: choice.FinishReason}
	}
	if out.IncompleteDetails != nil {
		out.Status = "incomplete"
	}
	if msg := choice.Message; msg.Content != nil || msg.Refusal != "" {
		out.Output = append(out.Output, chat.AssistantMessage(msg.Content, msg.Refusal, out.Status))
	}
	for _, c := range choice.Message.ToolCalls {
		item := (chat.FunctionCall{CallID: c.ID, Name: c.Function.Name, Arguments: c.Function.Arguments}).Item()
		item.Status = out.Status
		out.Output = append(out.Output, item)
	}
	return out, nil
}
