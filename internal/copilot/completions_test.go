package copilot

import (
	"encoding/json"
	"testing"

	"github.com/krilor/kikka/internal/chat"
)

func TestToCompletionRequestGroupsParallelCalls(t *testing.T) {
	call := func(id string) chat.Item {
		return (chat.FunctionCall{CallID: id, Name: "bash", Arguments: "{}"}).Item()
	}
	req := toCompletionRequest(chat.Request{
		Model: "m", Tools: []chat.ToolDef{chat.BashToolDef()},
		Input: []chat.Item{
			chat.DeveloperMessage("system", "", "sys"),
			chat.TextMessage(chat.User, "question"),
			chat.AssistantMessage(new("checking"), "", "completed"),
			call("a"), {Type: "reasoning"}, call("b"),
			chat.ToolResult("a", ""), chat.ToolResult("b", "result"),
			chat.TextMessage(chat.Assistant, "done"),
		},
	})
	msgs := req.Messages
	if len(msgs) != 6 || msgs[0].Role != chat.Developer || *msgs[0].Content != `<context type="system" from=""/>`+"\n\nsys" || msgs[1].Role != chat.User {
		t.Fatalf("messages = %+v", msgs)
	}
	if m := msgs[2]; m.Role != chat.Assistant || *m.Content != "checking" || len(m.ToolCalls) != 2 ||
		m.ToolCalls[0].ID != "a" || m.ToolCalls[1].ID != "b" || m.ToolCalls[0].Function.Name != "bash" {
		t.Fatalf("assistant message = %+v", m)
	}
	if msgs[3].Role != "tool" || msgs[3].ToolCallID != "a" || *msgs[3].Content != "" ||
		msgs[4].ToolCallID != "b" || *msgs[4].Content != "result" || *msgs[5].Content != "done" {
		t.Fatalf("tool results and final reply = %+v", msgs[3:])
	}
	if len(req.Tools) != 1 || req.Tools[0].Type != "function" || req.Tools[0].Function.Name != "bash" {
		t.Errorf("tools = %+v", req.Tools)
	}
}

func TestToCompletionRequestPreservesDeveloperMessage(t *testing.T) {
	req := toCompletionRequest(chat.Request{
		Input: []chat.Item{
			chat.DeveloperMessage("project-instructions", "AGENTS.md", "project rules"),
			chat.TextMessage(chat.User, "question"),
		},
	})
	msgs := req.Messages
	if len(msgs) != 2 || msgs[0].Role != chat.Developer ||
		*msgs[0].Content != `<context type="project-instructions" from="AGENTS.md"/>`+"\n\nproject rules" || msgs[1].Role != chat.User {
		t.Fatalf("messages = %+v", msgs)
	}
}

func TestFromCompletionResponseMapsIncompleteAndUsage(t *testing.T) {
	var wire completionResponse
	err := json.Unmarshal([]byte(`{"choices":[{"finish_reason":"length","message":{"content":"partial"}}],
		"usage":{"prompt_tokens":12,"prompt_tokens_details":{"cached_tokens":9},"completion_tokens":4,"total_tokens":16}}`), &wire)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := fromCompletionResponse(wire)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != "incomplete" || resp.IncompleteDetails == nil || resp.IncompleteDetails.Reason != "max_output_tokens" ||
		resp.Usage != (chat.Usage{InputTokens: 12, OutputTokens: 4, TotalTokens: 16, InputTokensDetails: chat.InputTokenDetails{CachedTokens: 9}}) ||
		len(resp.Output) != 1 || resp.Output[0].Text() != "partial" {
		t.Errorf("response = %+v", resp)
	}
}
