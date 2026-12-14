package copilot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/krilor/kikka/internal/chat"
)

func newTestClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := New(nil)
	c.BaseURL = srv.URL
	tokens := 0
	c.Token = func(context.Context) (string, error) {
		tokens++
		return "tok" + string(rune('0'+tokens)), nil
	}
	return c
}

func writeTestResponse(t *testing.T, w http.ResponseWriter, body string) {
	t.Helper()
	if _, err := w.Write([]byte(body)); err != nil {
		t.Errorf("write response: %v", err)
	}
}

func TestCompleteSendsSystemAndToolsAndParsesToolCall(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		msgs := req["messages"].([]any)
		if first := msgs[0].(map[string]any); first["role"] != "system" || first["content"] != "sys" {
			t.Errorf("first message = %v", first)
		}
		if len(req["tools"].([]any)) != 1 {
			t.Errorf("tools = %v", req["tools"])
		}
		if r.Header.Get("Authorization") != "Bearer tok1" {
			t.Errorf("auth = %q", r.Header.Get("Authorization"))
		}
		writeTestResponse(t, w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"bash","arguments":"{\"command\":\"ls\"}"}}]}}],"usage":{"total_tokens":3}}`)
	})
	resp, err := c.Complete(context.Background(), chat.Request{
		Model:    "m",
		System:   "sys",
		Messages: []chat.Message{{Role: chat.User, Content: "hi"}},
		Tools:    []chat.ToolDef{chat.BashToolDef()},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Message.ToolCalls) != 1 || resp.Message.ToolCalls[0].Describe() != "ls" {
		t.Errorf("tool calls = %+v", resp.Message.ToolCalls)
	}
	if resp.Usage.TotalTokens != 3 {
		t.Errorf("usage = %+v", resp.Usage)
	}
}

func TestRetriesOnceWithFreshTokenOn401(t *testing.T) {
	calls := 0
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer tok2" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		writeTestResponse(t, w, `{"choices":[{"message":{"content":"ok"}}]}`)
	})
	resp, err := c.Complete(context.Background(), chat.Request{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || resp.Message.Content != "ok" {
		t.Errorf("calls=%d resp=%+v", calls, resp)
	}
}

func TestCompleteReportsAPIError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		writeTestResponse(t, w, "nope")
	})
	if _, err := c.Complete(context.Background(), chat.Request{Model: "m"}); err == nil {
		t.Fatal("expected error")
	}
}

func TestModelsMarksOnlyServedChatModelsSelectable(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeTestResponse(t, w, `{"data":[
			{"id":"a","capabilities":{"type":"chat"},"supported_endpoints":["/chat/completions"]},
			{"id":"legacy","capabilities":{"type":"chat"},"policy":{"state":"enabled"}},
			{"id":"resp-only","capabilities":{"type":"chat"},"supported_endpoints":["/responses","ws:/responses"]},
			{"id":"messages-only","capabilities":{"type":"chat"},"supported_endpoints":["/v1/messages"]},
			{"id":"img","capabilities":{"type":"image"},"supported_endpoints":["/v1/images/generations"]},
			{"id":"emb","capabilities":{"type":"embeddings"}},
			{"id":"off","capabilities":{"type":"chat"},"supported_endpoints":["/chat/completions"],"policy":{"state":"disabled"}}
		]}`)
	})
	models, err := c.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 5 {
		t.Fatalf("models with endpoints should be listed, got %+v", models)
	}
	selectable := map[string]bool{}
	for _, m := range models {
		selectable[m.ID] = m.Selectable
	}
	want := map[string]bool{"a": true, "resp-only": true}
	for id, sel := range selectable {
		if sel != want[id] {
			t.Errorf("%s selectable = %v", id, sel)
		}
	}
	if len(models[0].Endpoints) != 1 || models[0].Endpoints[0] != "/chat/completions" {
		t.Errorf("endpoints = %v", models[0].Endpoints)
	}
}

func TestResponsesModelUsesResponsesEndpoint(t *testing.T) {
	var path string
	var body map[string]any
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		if r.URL.Path == "/models" {
			writeTestResponse(t, w, `{"data":[{"id":"r","capabilities":{"type":"chat"},"supported_endpoints":["/responses"]}]}`)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		writeTestResponse(t, w, `{"status":"completed","output":[
			{"type":"reasoning","content":[]},
			{"type":"message","content":[{"type":"output_text","text":"hello"}]},
			{"type":"function_call","call_id":"c9","name":"bash","arguments":"{\"command\":\"ls\"}"}
		],"usage":{"input_tokens":4,"output_tokens":5,"total_tokens":9}}`)
	})
	if _, err := c.Models(context.Background()); err != nil {
		t.Fatal(err)
	}
	resp, err := c.Complete(context.Background(), chat.Request{
		Model:  "r",
		System: "sys",
		Messages: []chat.Message{
			{Role: chat.User, Content: "hi"},
			{Role: chat.Assistant, ToolCalls: []chat.ToolCall{{ID: "c1", Function: chat.Call{Name: "bash", Arguments: "{}"}}}},
			{Role: chat.Tool, ToolCallID: "c1", Content: "out"},
		},
		Tools: []chat.ToolDef{chat.BashToolDef()},
	})
	if err != nil {
		t.Fatal(err)
	}
	if path != "/responses" || body["instructions"] != "sys" || body["store"] != false {
		t.Errorf("path=%s body=%v", path, body)
	}
	input := body["input"].([]any)
	types := []string{}
	for _, it := range input {
		m := it.(map[string]any)
		types = append(types, m["type"].(string))
	}
	if strings.Join(types, ",") != "message,function_call,function_call_output" {
		t.Errorf("input types = %v", types)
	}
	if last := input[2].(map[string]any); last["call_id"] != "c1" || last["output"] != "out" {
		t.Errorf("tool output item = %v", last)
	}
	tool := body["tools"].([]any)[0].(map[string]any)
	if tool["name"] != "bash" || tool["type"] != "function" {
		t.Errorf("tool = %v", tool)
	}
	if resp.Message.Content != "hello" || len(resp.Message.ToolCalls) != 1 || resp.Message.ToolCalls[0].ID != "c9" {
		t.Errorf("message = %+v", resp.Message)
	}
	if resp.FinishReason != "tool_calls" || resp.Usage.TotalTokens != 9 {
		t.Errorf("finish=%q usage=%+v", resp.FinishReason, resp.Usage)
	}
}
