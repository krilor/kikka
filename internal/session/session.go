// Package session stores conversation snapshots independently of the call log.
package session

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/krilor/kikka/internal/chat"
)

// State contains the conversation as it was when the TUI closed.
type State struct {
	Model          string             `json:"model"`
	MinionModel    string             `json:"minion_model,omitempty"`
	Instructions   string             `json:"instructions"`
	Input          []chat.Item        `json:"input"`
	Draft          string             `json:"draft,omitempty"`
	SystemTiming   chat.Timing        `json:"system_timing,omitzero"`
	InputTiming    []chat.Timing      `json:"input_timing,omitempty"`    // Indexed like Input.
	InputSummaries map[int]string     `json:"input_summaries,omitempty"` // Indexed like Input.
	InputUsage     map[int]chat.Usage `json:"input_usage,omitempty"`     // Indexed like Input.
	Usage          chat.Usage         `json:"usage,omitzero"`            // Includes requests no longer in Input.
}

var validID = regexp.MustCompile(`^[A-Z2-7]{26,}$`)

func path(dir, id string) (string, error) {
	if !validID.MatchString(id) {
		return "", fmt.Errorf("invalid session ID %q", id)
	}
	return filepath.Join(dir, id+".json"), nil
}

func Load(dir, id string) (State, error) {
	var state State
	name, err := path(dir, id)
	if err != nil {
		return state, err
	}
	data, err := os.ReadFile(name)
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return state, err
	}
	if state.Input == nil {
		if err := loadLegacy(data, &state); err != nil {
			return state, err
		}
	}
	if state.Model == "" {
		return state, fmt.Errorf("session %q has no model", id)
	}
	return state, nil
}

// Save atomically replaces a session, or generates an ID for a new one.
func Save(dir, id string, state State) (string, error) {
	if id == "" {
		id = rand.Text()
	}
	name, err := path(dir, id)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, ".session-*")
	if err != nil {
		return "", err
	}
	defer func() {
		_ = os.Remove(f.Name())
	}()
	writeErr := json.NewEncoder(f).Encode(state)
	closeErr := f.Close()
	if writeErr != nil {
		return "", writeErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	if err := os.Rename(f.Name(), name); err != nil {
		return "", err
	}
	return id, nil
}

// loadLegacy migrates sessions written before history used Responses items.
func loadLegacy(data []byte, state *State) error {
	var old struct {
		System   string `json:"system"`
		Messages []struct {
			Role       chat.Role `json:"role"`
			Content    string    `json:"content"`
			ToolCallID string    `json:"tool_call_id"`
			ToolCalls  []struct {
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(data, &old); err != nil {
		return err
	}
	if state.Instructions == "" {
		state.Instructions = old.System
	}
	for _, m := range old.Messages {
		if m.Role == "tool" {
			state.Input = append(state.Input, chat.ToolResult(m.ToolCallID, m.Content))
			continue
		}
		if m.Content != "" || len(m.ToolCalls) == 0 {
			state.Input = append(state.Input, chat.TextMessage(m.Role, m.Content))
		}
		for _, c := range m.ToolCalls {
			state.Input = append(state.Input, (chat.FunctionCall{CallID: c.ID, Name: c.Function.Name, Arguments: c.Function.Arguments}).Item())
		}
	}
	return nil
}
