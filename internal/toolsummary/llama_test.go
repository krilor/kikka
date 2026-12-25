package toolsummary

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/krilor/kikka/internal/chat"
)

func TestSummarize(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected request: %s %s %v", r.Method, r.URL, r.Header)
		}
		var req struct {
			Model    string
			Messages []struct{ Role, Content string }
			Tools    json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Model != "local-model" || len(req.Tools) != 0 || len(req.Messages) != 2 || req.Messages[0].Role != "system" ||
			!strings.HasPrefix(req.Messages[0].Content, "Describe what the tool call does") ||
			req.Messages[1].Role != "user" || req.Messages[1].Content != "Tool: bash\nCall: git status --short" {
			t.Errorf("unexpected request body: %+v", req)
		}
		if _, err := fmt.Fprint(w, `{"choices":[{"message":{"content":" \u001b[31mChecks working tree\u001b[0m\r\n status. "}}]}`); err != nil {
			t.Errorf("write response: %v", err)
		}
	}))
	defer srv.Close()
	call := chat.FunctionCall{Name: chat.BashTool, Arguments: `{"command":"git status --short"}`}
	if got := summarize(context.Background(), srv.Client(), srv.URL+"/v1/chat/completions", "local-model", call); got != "Checks working tree status." {
		t.Errorf("summary = %q", got)
	}
}

func TestSummarizeFailure(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{
		{http.StatusServiceUnavailable, `{"choices":[{"message":{"content":"ignored"}}]}`},
		{http.StatusOK, `not JSON`},
		{http.StatusOK, `{"choices":[]}`},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
			if _, err := fmt.Fprint(w, tc.body); err != nil {
				t.Errorf("write response: %v", err)
			}
		}))
		if got := summarize(context.Background(), srv.Client(), srv.URL, "local-model", chat.FunctionCall{}); got != "" {
			t.Errorf("summary for %d %q = %q", tc.status, tc.body, got)
		}
		srv.Close()
	}
}

func TestCleanTitleBoundsUnicode(t *testing.T) {
	if got, want := cleanTitle("\u202e"+strings.Repeat("界", 120)), strings.Repeat("界", 99)+"…"; got != want {
		t.Errorf("title = %q; want %q", got, want)
	}
}
