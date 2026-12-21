package chat

import "testing"

func TestPending(t *testing.T) {
	call := func(id string) Item { return (FunctionCall{CallID: id, Name: BashTool}).Item() }
	items := []Item{
		TextMessage(User, "go"),
		call("a"),
		{Type: "reasoning"},
		call("b"),
		{Type: FunctionCallItem, CallID: "unfinished", Status: "incomplete"},
		TextMessage(Assistant, "preamble"),
	}
	if got := Pending(items); len(got) != 2 || got[0].CallID != "a" || got[1].CallID != "b" {
		t.Fatalf("want a and b pending in order, got %v", got)
	}
	items = append(items, ToolResult("a", "x"))
	if got := Pending(items); len(got) != 1 || got[0].CallID != "b" {
		t.Fatalf("want only b pending, got %v", got)
	}
	if got := Pending(append(items, TextMessage(User, "more"))); len(got) != 0 {
		t.Fatalf("want none pending after user message, got %v", got)
	}
	items = append(items, ToolResult("b", "y"))
	if got := Pending(items); len(got) != 0 {
		t.Fatalf("want none pending, got %v", got)
	}
}
