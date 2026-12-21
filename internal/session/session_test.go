package session

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/krilor/kikka/internal/chat"
)

func TestSaveAndResume(t *testing.T) {
	dir := t.TempDir()
	state := State{
		Model: "m2", System: "edited system", Draft: "next question",
		Messages: []chat.Message{
			{Role: chat.User, Content: "edited prompt"},
			{Role: chat.Assistant, ToolCalls: []chat.ToolCall{{ID: "c1"}}},
			{Role: chat.Tool, ToolCallID: "c1", Content: "output"},
		},
	}
	id, err := Save(dir, "", state)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir, id)
	if err != nil || !reflect.DeepEqual(got, state) {
		t.Fatalf("Load = %+v, %v; want %+v", got, err, state)
	}
	info, err := os.Stat(filepath.Join(dir, id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		t.Errorf("session permissions = %v", info.Mode().Perm())
	}
	state.Draft = "updated draft"
	if updated, err := Save(dir, id, state); err != nil || updated != id {
		t.Fatalf("Save existing = %q, %v; want %q", updated, err, id)
	}
	got, err = Load(dir, id)
	if err != nil || !reflect.DeepEqual(got, state) {
		t.Fatalf("updated Load = %+v, %v; want %+v", got, err, state)
	}
}

func TestLoadRejectsInvalidOrMissingID(t *testing.T) {
	dir := t.TempDir()
	for _, id := range []string{"../outside", "AAAAAAAAAAAAAAAAAAAAAAAAAA"} {
		if _, err := Load(dir, id); err == nil {
			t.Errorf("Load(%q) succeeded", id)
		}
	}
}
