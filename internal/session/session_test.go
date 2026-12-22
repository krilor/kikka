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
		Model: "m2", MinionModel: "m1", Instructions: "edited system", Draft: "next question",
		InputSummaries: map[int]string{1: "Lists project files."},
		Input: []chat.Item{
			chat.TextMessage(chat.User, "edited prompt"),
			(chat.FunctionCall{CallID: "c1"}).Item(),
			chat.ToolResult("c1", "output"),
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

func TestLoadLegacySession(t *testing.T) {
	dir := t.TempDir()
	const id = "AAAAAAAAAAAAAAAAAAAAAAAAAA"
	const data = `{"model":"m","system":"sys","draft":"next","messages":[
		{"role":"user","content":"go"},
		{"role":"assistant","content":"checking","tool_calls":[
			{"id":"c1","type":"function","function":{"name":"bash","arguments":"{}"}},
			{"id":"c2","type":"function","function":{"name":"bash","arguments":"{}"}}
		]},
		{"role":"tool","tool_call_id":"c1","content":""}
	]}`
	if err := os.WriteFile(filepath.Join(dir, id+".json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Model != "m" || got.Instructions != "sys" || got.Draft != "next" || len(got.Input) != 5 ||
		got.Input[1].Text() != "checking" || got.Input[2].CallID != "c1" || got.Input[4].CallID != "c1" ||
		string(got.Input[4].Output) != `""` {
		t.Fatalf("migrated session = %+v", got)
	}
	if pending := chat.Pending(got.Input); len(pending) != 1 || pending[0].CallID != "c2" {
		t.Fatalf("pending after migration = %+v", pending)
	}
}
