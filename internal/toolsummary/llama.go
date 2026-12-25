// Package toolsummary generates display-only titles for tool calls.
package toolsummary

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/krilor/kikka/internal/chat"
	"github.com/krilor/kikka/prompts"
)

const (
	endpoint      = "http://127.0.0.1:9931/v1/chat/completions"
	maxCallBytes  = 1200
	maxTitleRunes = 100
)

var client = &http.Client{
	Transport: &http.Transport{}, // Never send tool arguments through a proxy.
	Timeout:   time.Minute,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// Local returns an optional summarizer using the loopback llama server.
// A blank model disables summaries. Failed requests return an empty title.
func Local(ctx context.Context, log *slog.Logger, model string) func(chat.FunctionCall) string {
	if model == "" {
		return nil
	}
	return func(call chat.FunctionCall) string {
		log.DebugContext(ctx, "tool_summary_request", "model", model, "tool", call.Name, "call_id", call.CallID)
		start := time.Now()
		title := summarize(ctx, client, endpoint, model, call)
		log.DebugContext(ctx, "tool_summary_response", "call_id", call.CallID, "has_title", title != "", "duration_ms", time.Since(start).Milliseconds())
		return title
	}
}

func summarize(ctx context.Context, client *http.Client, url, model string, call chat.FunctionCall) string {
	description := "Tool: " + call.Name + "\nCall: " + call.Describe()
	if len(description) > maxCallBytes {
		description = strings.ToValidUTF8(description[:maxCallBytes], "") + "… (truncated)"
	}
	body, err := json.Marshal(map[string]any{
		"model": model,
		"messages": []map[string]string{
			{"role": "system", "content": prompts.ToolSummary().Body},
			{"role": "user", "content": description},
		},
		"temperature":          0,
		"max_tokens":           40,
		"chat_template_kwargs": map[string]bool{"enable_thinking": false},
	})
	if err != nil {
		return ""
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return ""
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var result struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result); err != nil || len(result.Choices) == 0 {
		return ""
	}
	return cleanTitle(result.Choices[0].Message.Content)
}

func cleanTitle(text string) string {
	text = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, ansi.Strip(text))
	text = strings.Join(strings.Fields(text), " ")
	if runes := []rune(text); len(runes) > maxTitleRunes {
		return strings.TrimSpace(string(runes[:maxTitleRunes-1])) + "…"
	}
	return text
}
