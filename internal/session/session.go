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
	Model    string         `json:"model"`
	System   string         `json:"system"`
	Messages []chat.Message `json:"messages"`
	Draft    string         `json:"draft,omitempty"`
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
