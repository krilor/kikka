// Package copilot talks directly to the GitHub Copilot API through the configured
// proxy, which adds authentication.
package copilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/krilor/kikka/internal/calllog"
	"github.com/krilor/kikka/internal/chat"
)

const (
	baseURL = "https://api.githubcopilot.com"

	// Completion requests require these client-identification headers.
	userAgent     = "GitHubCopilotChat/0.35.0"
	editorVersion = "vscode/1.107.0"
	pluginVersion = "copilot-chat/0.35.0"
	integrationID = "vscode-chat"
)

type Client struct {
	HTTP    *http.Client
	BaseURL string
	Log     *calllog.Logger

	mu        sync.Mutex
	endpoints map[string][]string // model id -> endpoints, from Models
}

func New(log *calllog.Logger) *Client {
	return &Client{
		HTTP:    &http.Client{Timeout: 5 * time.Minute},
		BaseURL: baseURL,
		Log:     log,
	}
}

// do performs a request. Authentication is added by the proxy. It returns the
// status and raw body.
func (c *Client) do(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	// The models endpoint accepts the integration id, but not the inference
	// headers used for completion requests.
	if path == "/models" {
		// The models endpoint needs the integration id, but not the other
		// inference headers. Suppress net/http's implicit default User-Agent.
		req.Header["User-Agent"] = []string{""}
		req.Header.Set("Copilot-Integration-Id", integrationID)
	} else {
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", userAgent)
		req.Header.Set("Editor-Version", editorVersion)
		req.Header.Set("Editor-Plugin-Version", pluginVersion)
		req.Header.Set("Copilot-Integration-Id", integrationID)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, nil, err
	}
	data, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, data, nil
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
	start := time.Now()
	status, data, err := c.do(ctx, http.MethodGet, "/models", nil)
	end := time.Now()
	c.Log.LogTimed(end, end.Sub(start), "models_response", map[string]any{"status": status, "body": raw(data), "error": errString(err)})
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
		cost, err := pricesForModel(m.ID)
		if err != nil {
			return nil, err
		}
		mo := chat.Model{ID: m.ID, Endpoints: m.Endpoints, Cost: cost}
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

// endpointFor prefers /responses when advertised, falling back to
// /chat/completions for completions-only and undiscovered models.
func (c *Client) endpointFor(model string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	eps := c.endpoints[model]
	if contains(eps, endpointResponses) {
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

// Complete sends Responses-format history to the endpoint that serves the model.
func (c *Client) Complete(ctx context.Context, req chat.Request) (chat.Response, error) {
	path := c.endpointFor(req.Model)
	if req.Input == nil {
		req.Input = []chat.Item{}
	}
	req.Input = chat.EnsureDeveloperContext(req.Input)
	if path == endpointChat {
		var out completionResponse
		if err := c.infer(ctx, path, toCompletionRequest(req), &out); err != nil {
			return chat.Response{}, err
		}
		return fromCompletionResponse(out)
	}
	var wire struct {
		chat.Response
		Billing copilotUsage `json:"copilot_usage"`
	}
	if err := c.infer(ctx, path, req, &wire); err != nil {
		return chat.Response{}, err
	}
	out := wire.Response
	wire.Billing.applyCost(&out.Usage)
	if out.Error != nil {
		return out, fmt.Errorf("responses: %s", out.Error.Message)
	}
	if len(out.Output) == 0 && (out.Status == "" || out.Status == "completed") {
		return out, errors.New("responses: no output in response")
	}
	return out, nil
}

func (c *Client) infer(ctx context.Context, path string, input, output any) error {
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	c.Log.Log("model_request", map[string]any{"path": path, "body": json.RawMessage(body)})
	start := time.Now()
	status, data, err := c.do(ctx, http.MethodPost, path, body)
	end := time.Now()
	elapsed := end.Sub(start)
	c.Log.LogTimed(end, elapsed, "model_response", map[string]any{
		"status":      status,
		"duration_ms": elapsed.Milliseconds(), // Retained for existing log readers.
		"body":        raw(data),
		"error":       errString(err),
	})
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("%s: %d: %s", path, status, strings.TrimSpace(string(data)))
	}
	if err := json.Unmarshal(data, output); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}
