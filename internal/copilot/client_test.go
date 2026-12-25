package copilot

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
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
		if first := msgs[0].(map[string]any); first["role"] != "developer" || first["content"] != `<context type="system"/>`+"\n\nsys" {
			t.Errorf("first message = %v", first)
		}
		if len(req["tools"].([]any)) != 1 {
			t.Errorf("tools = %v", req["tools"])
		}
		if r.Header.Get("Authorization") != "" {
			t.Errorf("Go client must not set auth = %q", r.Header.Get("Authorization"))
		}
		writeTestResponse(t, w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"bash","arguments":"{\"command\":\"ls\"}"}}]}}],"usage":{"total_tokens":3}}`)
	})
	resp, err := c.Complete(context.Background(), chat.Request{
		Model: "m",
		Input: []chat.Item{chat.DeveloperMessage("system", "", "sys"), chat.TextMessage(chat.User, "hi")},
		Tools: []chat.ToolDef{chat.BashToolDef()},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Output) != 1 || resp.Output[0].Call().Describe() != "ls" {
		t.Errorf("tool calls = %+v", resp.Output)
	}
	if resp.Usage.TotalTokens != 3 {
		t.Errorf("usage = %+v", resp.Usage)
	}
}

func TestDoesNotRetryUnauthorized(t *testing.T) {
	calls := 0
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusUnauthorized)
		writeTestResponse(t, w, "unauthorized")
	})
	_, err := c.Complete(context.Background(), chat.Request{Model: "m"})
	if err == nil {
		t.Fatal("expected error")
	}
	if calls != 1 {
		t.Errorf("calls=%d", calls)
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
		if got := r.Header.Get("Copilot-Integration-Id"); got != integrationID {
			t.Errorf("models request Copilot-Integration-Id = %q; want %q", got, integrationID)
		}
		for _, key := range []string{"Accept", "User-Agent", "Editor-Version", "Editor-Plugin-Version", "Content-Type"} {
			if value := r.Header.Get(key); value != "" {
				t.Errorf("models request sent %s: %q", key, value)
			}
		}
		writeTestResponse(t, w, `{"data":[
			{"id":"a","capabilities":{"type":"chat"},"supported_endpoints":["/chat/completions"]},
			{"id":"legacy","capabilities":{"type":"chat"},"policy":{"state":"enabled"}},
			{"id":"gemini-2.5-pro","capabilities":{"type":"chat"}},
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
		t.Fatalf("only models with endpoints should be listed, got %+v", models)
	}
	for _, m := range models {
		if m.ID == "gemini-2.5-pro" {
			t.Fatal("Gemini without advertised endpoints should not be listed")
		}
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
	if models[0].Cost != nil {
		t.Errorf("unexpected cost for unpriced model: %+v", models[0].Cost)
	}
}

func TestModelsUsesEmbeddedPricingCatalog(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeTestResponse(t, w, `{"data":[{"id":"gpt-6-luna","capabilities":{"type":"chat"},"supported_endpoints":["/chat/completions"],"cost":{"input":999}}]}`)
	})
	models, err := c.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].Cost == nil {
		t.Fatalf("expected price from embedded catalog, models=%+v", models)
	}
	cost := models[0].Cost
	if cost.Input != "$0.10" || cost.CacheRead != "$0.01" || cost.Output != "$0.50" || cost.CacheWrite != "$0.125" {
		t.Errorf("unexpected catalog costs: %+v", cost)
	}
}

func TestResponsesModelUsesResponsesEndpoint(t *testing.T) {
	var path string
	var body map[string]any
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		if r.URL.Path == "/models" {
			writeTestResponse(t, w, `{"data":[{"id":"r","capabilities":{"type":"chat"},"supported_endpoints":["/chat/completions","/responses"]}]}`)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		writeTestResponse(t, w, `{"status":"completed","output":[
			{"type":"reasoning","content":[]},
			{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]},
			{"type":"function_call","call_id":"c9","name":"bash","arguments":"{\"command\":\"ls\"}"}
		],"usage":{"input_tokens":4,"input_tokens_details":{"cached_tokens":3},"output_tokens":5,"total_tokens":9}}`)
	})
	if _, err := c.Models(context.Background()); err != nil {
		t.Fatal(err)
	}
	resp, err := c.Complete(context.Background(), chat.Request{
		Model: "r",
		Input: []chat.Item{
			chat.DeveloperMessage("system", "", "sys"),
			chat.TextMessage(chat.User, "hi"),
			(chat.FunctionCall{CallID: "c1", Name: "bash", Arguments: "{}"}).Item(),
			chat.ToolResult("c1", "out"),
		},
		Tools: []chat.ToolDef{chat.BashToolDef()},
	})
	if err != nil {
		t.Fatal(err)
	}
	if path != "/responses" || body["instructions"] != nil || body["store"] != false {
		t.Errorf("path=%s body=%v", path, body)
	}
	input := body["input"].([]any)
	types := []string{}
	for _, it := range input {
		m := it.(map[string]any)
		types = append(types, m["type"].(string))
	}
	if strings.Join(types, ",") != "message,message,function_call,function_call_output" {
		t.Errorf("input types = %v", types)
	}
	if first := input[0].(map[string]any); first["role"] != "developer" || first["content"] != `<context type="system"/>`+"\n\nsys" {
		t.Errorf("first input = %v", first)
	}
	if last := input[3].(map[string]any); last["call_id"] != "c1" || last["output"] != "out" {
		t.Errorf("tool output item = %v", last)
	}
	tool := body["tools"].([]any)[0].(map[string]any)
	if tool["name"] != "bash" || tool["type"] != "function" {
		t.Errorf("tool = %v", tool)
	}
	if len(resp.Output) != 3 || resp.Output[0].Type != "reasoning" || resp.Output[1].Text() != "hello" || resp.Output[2].CallID != "c9" {
		t.Errorf("message = %+v", resp.Output)
	}
	if resp.Status != "completed" || resp.Usage.TotalTokens != 9 || resp.Usage.InputTokensDetails.CachedTokens != 3 {
		t.Errorf("finish=%q usage=%+v", resp.Status, resp.Usage)
	}
}

func TestResponsesReplaysOutputItems(t *testing.T) {
	const output = `[
		{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"opaque"},
		{"type":"message","id":"msg_1","status":"completed","role":"assistant","content":[{"type":"output_text","text":"hi","annotations":[]}]},
		{"type":"function_call","id":"fc_1","status":"completed","call_id":"c1","name":"bash","arguments":"{}"}
	]`
	var replay []json.RawMessage
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != endpointResponses {
			t.Errorf("path = %s", r.URL.Path)
		}
		var req struct {
			Input []json.RawMessage `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if len(req.Input) > 1 {
			replay = req.Input
		}
		writeTestResponse(t, w, `{"status":"completed","output":`+output+`}`)
	})
	c.endpoints = map[string][]string{"m": {endpointResponses}}
	req := chat.Request{Model: "m", Input: []chat.Item{chat.TextMessage(chat.User, "hello")}}
	resp, err := c.Complete(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	req.Input = append(req.Input, resp.Output...)
	req.Input = append(req.Input, chat.ToolResult("c1", ""))
	if _, err := c.Complete(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	var want []any
	if err := json.Unmarshal([]byte(output), &want); err != nil {
		t.Fatal(err)
	}
	if len(replay) != 5 {
		t.Fatalf("replayed input = %s", replay)
	}
	for i, item := range replay[1:4] {
		var got any
		if err := json.Unmarshal(item, &got); err != nil || !reflect.DeepEqual(got, want[i]) {
			t.Errorf("replayed item %d = %s; want %v", i, item, want[i])
		}
	}
	var result chat.Item
	if err := json.Unmarshal(replay[4], &result); err != nil || result.CallID != "c1" || string(result.Output) != `""` {
		t.Errorf("replayed tool result = %s", replay[4])
	}
}

func TestInferenceTracesAreDebugOnly(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		writeTestResponse(t, w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"test reply"}}]}`)
	})
	req := chat.Request{Model: "m", Input: []chat.Item{chat.TextMessage(chat.User, "test prompt")}}
	var out bytes.Buffer
	var level slog.LevelVar // Defaults to INFO.
	c.log = slog.New(slog.NewJSONHandler(&out, &slog.HandlerOptions{Level: &level}))
	if _, err := c.Complete(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Fatalf("inference emitted logs at INFO: %s", &out)
	}
	level.Set(slog.LevelDebug)
	if _, err := c.Complete(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"level":"DEBUG"`, `"msg":"model_request"`, "test prompt", `"msg":"model_response"`, "test reply", `"duration_ms":`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("inference trace missing %s: %s", want, &out)
		}
	}
}
