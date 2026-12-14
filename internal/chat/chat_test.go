package chat

import "testing"

func TestPending(t *testing.T) {
	call := func(id string) ToolCall { return ToolCall{ID: id, Function: Call{Name: BashTool}} }
	msgs := []Message{
		{Role: User, Content: "go"},
		{Role: Assistant, ToolCalls: []ToolCall{call("a"), call("b")}},
	}
	if got := Pending(msgs); len(got) != 2 {
		t.Fatalf("want 2 pending, got %v", got)
	}
	msgs = append(msgs, Message{Role: Tool, ToolCallID: "a", Content: "x"})
	if got := Pending(msgs); len(got) != 1 || got[0].ID != "b" {
		t.Fatalf("want only b pending, got %v", got)
	}
	msgs = append(msgs, Message{Role: Tool, ToolCallID: "b", Content: "y"})
	if got := Pending(msgs); len(got) != 0 {
		t.Fatalf("want none pending, got %v", got)
	}
	if got := Pending(append(msgs, Message{Role: User, Content: "more"})); len(got) != 0 {
		t.Fatalf("want none pending after user message, got %v", got)
	}
}
