// Package copilot talks directly to the GitHub Copilot API, authenticating with
// the token from `gh auth token`.
package copilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/krilor/kikka/internal/calllog"
	"github.com/krilor/kikka/internal/chat"
)

const (
	baseURL = "https://api.githubcopilot.com"

	// Mirrors the headers pi sends; the API rejects requests without them.
	userAgent     = "GitHubCopilotChat/0.35.0"
	editorVersion = "vscode/1.107.0"
	pluginVersion = "copilot-chat/0.35.0"
	integrationID = "vscode-chat"
)

type Client struct {
	HTTP    *http.Client
	BaseURL string
	// Token returns a GitHub token. Defaults to `gh auth token`.
	Token func(ctx context.Context) (string, error)
	Log   *calllog.Logger

	mu        sync.Mutex
	token     string
	endpoints map[string][]string // model id -> endpoints, from Models
}

func New(log *calllog.Logger) *Client {
	return &Client{
		HTTP:    &http.Client{Timeout: 5 * time.Minute},
		BaseURL: baseURL,
		Token:   ghToken,
		Log:     log,
	}
}

func ghToken(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "gh", "auth", "token").Output()
	if err != nil {
		return "", fmt.Errorf("gh auth token: %w", err)
	}
	t := strings.TrimSpace(string(out))
	if t == "" {
		return "", errors.New("gh auth token returned nothing; run `gh auth login`")
	}
	return t, nil
}

func (c *Client) bearer(ctx context.Context, refresh bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == "" || refresh {
		t, err := c.Token(ctx)
		if err != nil {
			return "", err
		}
		c.token = t
	}
	return c.token, nil
}

// do performs a request and retries once with a fresh token on 401. It returns
// the status and raw body.
func (c *Client) do(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	for attempt := 0; ; attempt++ {
		tok, err := c.bearer(ctx, attempt > 0)
		if err != nil {
			return 0, nil, err
		}
		req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bytes.NewReader(body))
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", userAgent)
		req.Header.Set("Editor-Version", editorVersion)
		req.Header.Set("Editor-Plugin-Version", pluginVersion)
		req.Header.Set("Copilot-Integration-Id", integrationID)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.HTTP.Do(req)
		if err != nil {
			return 0, nil, err
		}
		data, err := io.ReadAll(resp.Body)
		// Close errors do not affect the fully read response or the retry.
		_ = resp.Body.Close()
		if err != nil {
			return resp.StatusCode, nil, err
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			continue
		}
		return resp.StatusCode, data, nil
	}
}

// raw makes a body loggable as JSON even when it is not valid JSON.
func raw(b []byte) any {
	if json.Valid(b) {
		return json.RawMessage(b)
	}
	return string(b)
}

// Models lists all models that declare endpoints. Only chat models served by
// /chat/completions or /responses are marked selectable.
func (c *Client) Models(ctx context.Context) ([]chat.Model, error) {
	c.Log.Log("models_request", map[string]string{"path": "/models"})
	status, data, err := c.do(ctx, http.MethodGet, "/models", nil)
	c.Log.Log("models_response", map[string]any{"status": status, "body": raw(data), "error": errString(err)})
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("list models: %d: %s", status, data)
	}
	var out struct {
		Data []struct {
			ID           string `json:"id"`
			Capabilities struct {
				Type     string `json:"type"`
				Supports struct {
					ToolCalls *bool `json:"tool_calls"`
				} `json:"supports"`
			} `json:"capabilities"`
			Endpoints []string `json:"supported_endpoints"`
			Policy    struct {
				State string `json:"state"`
			} `json:"policy"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("list models: %w", err)
	}
	var models []chat.Model
	endpoints := map[string][]string{}
	for _, m := range out.Data {
		if len(m.Endpoints) == 0 {
			continue
		}
		endpoints[m.ID] = m.Endpoints
		mo := chat.Model{ID: m.ID, Endpoints: m.Endpoints}
		switch t := m.Capabilities.Supports.ToolCalls; {
		case m.Capabilities.Type != "chat":
			mo.Note = m.Capabilities.Type + " model"
		case m.Policy.State == "disabled":
			mo.Note = "disabled by policy"
		case t != nil && !*t:
			mo.Note = "no tool calls"
		case !contains(m.Endpoints, endpointChat) && !contains(m.Endpoints, endpointResponses):
			mo.Note = "needs another endpoint"
		default:
			mo.Selectable = true
		}
		models = append(models, mo)
	}
	c.mu.Lock()
	c.endpoints = endpoints
	c.mu.Unlock()
	return models, nil
}

const (
	endpointChat      = "/chat/completions"
	endpointResponses = "/responses"
)

// endpointFor picks the endpoint to use for a model: /chat/completions when
// served, else /responses. Models not seen in Models default to chat.
func (c *Client) endpointFor(model string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	eps := c.endpoints[model]
	if !contains(eps, endpointChat) && contains(eps, endpointResponses) {
		return endpointResponses
	}
	return endpointChat
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

type completionRequest struct {
	Model    string         `json:"model"`
	Messages []chat.Message `json:"messages"`
	Tools    []chat.ToolDef `json:"tools,omitempty"`
}

type completionResponse struct {
	Choices []struct {
		Message      chat.Message `json:"message"`
		FinishReason string       `json:"finish_reason"`
	} `json:"choices"`
	Usage chat.Usage `json:"usage"`
}

// Complete sends the conversation to the endpoint that serves the model.
func (c *Client) Complete(ctx context.Context, req chat.Request) (chat.Response, error) {
	if c.endpointFor(req.Model) == endpointResponses {
		return c.completeResponses(ctx, req)
	}
	return c.completeChat(ctx, req)
}

func (c *Client) completeChat(ctx context.Context, req chat.Request) (chat.Response, error) {
	msgs := make([]chat.Message, 0, len(req.Messages)+1)
	if req.System != "" {
		msgs = append(msgs, chat.Message{Role: chat.System, Content: req.System})
	}
	msgs = append(msgs, req.Messages...)
	body, err := json.Marshal(completionRequest{Model: req.Model, Messages: msgs, Tools: req.Tools})
	if err != nil {
		return chat.Response{}, err
	}

	c.Log.Log("model_request", map[string]any{"path": endpointChat, "body": json.RawMessage(body)})
	start := time.Now()
	status, data, err := c.do(ctx, http.MethodPost, endpointChat, body)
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
		return chat.Response{}, fmt.Errorf("chat completion: %d: %s", status, strings.TrimSpace(string(data)))
	}
	var out completionResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return chat.Response{}, fmt.Errorf("chat completion: %w", err)
	}
	if len(out.Choices) == 0 {
		return chat.Response{}, errors.New("chat completion: no choices in response")
	}
	ch := out.Choices[0]
	ch.Message.Role = chat.Assistant
	return chat.Response{Message: ch.Message, FinishReason: ch.FinishReason, Usage: out.Usage}, nil
}
