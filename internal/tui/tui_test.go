package tui

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/krilor/kikka/internal/chat"
)

type fakeProvider struct {
	reqs  []chat.Request
	reply chat.Response
}

func (f *fakeProvider) Models(context.Context) ([]chat.Model, error) {
	return []chat.Model{{ID: "m1", Selectable: true}, {ID: "m2", Selectable: true}}, nil
}

func (f *fakeProvider) Complete(_ context.Context, req chat.Request) (chat.Response, error) {
	f.reqs = append(f.reqs, req)
	return f.reply, nil
}

// run feeds a command result (a model completion or tool result) back into
// the model, following the chain of commands until the model stops asking for tools.
func run(m *model, cmd tea.Cmd) {
	for cmd != nil {
		msg := cmd()
		switch msg.(type) {
		case completionMsg, toolResultMsg:
			_, cmd = m.Update(msg)
		default:
			return
		}
	}
}

// typeAndEnter puts text in the editor and submits it, running everything
// the submission triggers.
func typeAndEnter(t *testing.T, m *model, text string) {
	t.Helper()
	m.ta.SetValue(text)
	_, cmd := m.submit()
	run(m, cmd)
}

// scriptedProvider replies with the next canned response on each call.
type scriptedProvider struct {
	fakeProvider
	replies []chat.Response
}

func (s *scriptedProvider) Complete(ctx context.Context, req chat.Request) (chat.Response, error) {
	s.reqs = append(s.reqs, req)
	r := s.replies[0]
	s.replies = s.replies[1:]
	return r, nil
}

func TestBashToolRunsAutomatically(t *testing.T) {
	call := chat.ToolCall{ID: "c1", Type: "function", Function: chat.Call{
		Name: chat.BashTool, Arguments: `{"command":"echo hello"}`,
	}}
	sp := &scriptedProvider{replies: []chat.Response{
		{Message: chat.Message{Role: chat.Assistant, ToolCalls: []chat.ToolCall{call}}},
		{Message: chat.Message{Role: chat.Assistant, Content: "done"}},
	}}
	m := newPicked(&sp.fakeProvider, "sys")
	m.cfg.Provider = sp

	typeAndEnter(t, m, "say hello")
	if len(sp.reqs) != 2 {
		t.Fatalf("expected the tool result to be sent back automatically, got %d calls", len(sp.reqs))
	}
	if r := sp.reqs[0]; r.System != "sys" || r.Model != "m1" || len(r.Tools) != 1 || r.Tools[0].Function.Name != chat.BashTool {
		t.Errorf("request = %+v", r)
	}
	got := sp.reqs[1].Messages
	if len(got) != 3 || got[2].Role != chat.Tool || got[2].ToolCallID != "c1" || got[2].Content != "hello\n[exit code 0]" {
		t.Errorf("second request messages = %+v", got)
	}
	if last := m.msgs[len(m.msgs)-1]; last.Content != "done" || m.busy {
		t.Errorf("last = %+v busy=%v", last, m.busy)
	}
}

func TestRetryRunsPendingToolCalls(t *testing.T) {
	call := chat.ToolCall{ID: "c1", Function: chat.Call{Name: chat.BashTool, Arguments: `{"command":"echo again"}`}}
	sp := &scriptedProvider{replies: []chat.Response{{Message: chat.Message{Role: chat.Assistant, Content: "ok"}}}}
	m := newPicked(&sp.fakeProvider, "")
	m.cfg.Provider = sp
	m.msgs = []chat.Message{
		{Role: chat.User, Content: "go"},
		{Role: chat.Assistant, ToolCalls: []chat.ToolCall{call}},
	}
	typeAndEnter(t, m, "typed while pending")
	if len(m.msgs) != 2 {
		t.Fatalf("a message must not be appended after unanswered tool calls: %+v", m.msgs)
	}
	typeAndEnter(t, m, "/retry")
	if len(sp.reqs) != 1 || sp.reqs[0].Messages[2].Content != "again\n[exit code 0]" {
		t.Errorf("requests = %+v", sp.reqs)
	}
}

func TestEditSystemAndMessageThenRetry(t *testing.T) {
	fp := &fakeProvider{reply: chat.Response{Message: chat.Message{Role: chat.Assistant, Content: "hi"}}}
	m := newPicked(fp, "sys")

	typeAndEnter(t, m, "hello")
	typeAndEnter(t, m, "/system")
	if m.ta.Value() != "sys" {
		t.Fatalf("editor should hold the system message, got %q", m.ta.Value())
	}
	typeAndEnter(t, m, "new sys")
	typeAndEnter(t, m, "/edit 1")
	typeAndEnter(t, m, "edited")
	typeAndEnter(t, m, "/retry")

	if len(fp.reqs) != 2 {
		t.Fatalf("want 2 calls, got %d", len(fp.reqs))
	}
	r := fp.reqs[1]
	if r.System != "new sys" || len(r.Messages) != 1 || r.Messages[0].Content != "edited" {
		t.Errorf("retry request = %+v", r)
	}
}

func TestUndoAndSlashEscape(t *testing.T) {
	fp := &fakeProvider{reply: chat.Response{Message: chat.Message{Role: chat.Assistant, Content: "hi"}}}
	m := newPicked(fp, "")
	typeAndEnter(t, m, "//etc/passwd")
	if m.msgs[0].Content != "/etc/passwd" {
		t.Errorf("content = %q", m.msgs[0].Content)
	}
	typeAndEnter(t, m, "/undo")
	typeAndEnter(t, m, "/undo")
	if len(m.msgs) != 0 {
		t.Errorf("msgs = %+v", m.msgs)
	}
}

func newPicked(fp *fakeProvider, system string) *model {
	m := New(Config{Provider: fp, Model: "m1", System: system}).(*model)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	m.Update(modelsMsg{models: []chat.Model{{ID: "m1", Selectable: true}, {ID: "m2", Selectable: true}}})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	return m
}

func TestModelPickerPreselectsDefaultAndSelects(t *testing.T) {
	fp := &fakeProvider{}
	m := New(Config{Provider: fp, Model: "m2"}).(*model)
	m.Update(modelsMsg{models: []chat.Model{{ID: "m1", Selectable: true}, {ID: "m2", Selectable: true}, {ID: "x", Endpoints: []string{"/responses"}}, {ID: "m3", Selectable: true}}})
	if !m.picking || m.cursor != 1 {
		t.Fatalf("picking=%v cursor=%d", m.picking, m.cursor)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown}) // skips the unselectable model
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.picking || m.modelID != "m3" {
		t.Errorf("picking=%v model=%q", m.picking, m.modelID)
	}
}

func TestModelCommandRejectsUnlistedModel(t *testing.T) {
	m := newPicked(&fakeProvider{}, "")
	typeAndEnter(t, m, "/model not-served")
	if m.modelID != "m1" {
		t.Errorf("model = %q", m.modelID)
	}
	typeAndEnter(t, m, "/model m2")
	if m.modelID != "m2" {
		t.Errorf("model = %q", m.modelID)
	}
}

func TestPickerRefusesUnselectableModel(t *testing.T) {
	m := New(Config{Provider: &fakeProvider{}, Model: "x"}).(*model)
	m.Update(modelsMsg{models: []chat.Model{{ID: "x", Endpoints: []string{"/responses"}}, {ID: "m1", Selectable: true}}})
	if m.cursor != 1 {
		t.Fatalf("cursor should start on the first selectable model, got %d", m.cursor)
	}
	m.cursor = 0 // even if the cursor were on it, Enter must not select it
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.picking {
		t.Error("unselectable model was selected")
	}
}

func TestTranscriptRendersAssistantMarkdownOnly(t *testing.T) {
	t.Setenv("GLAMOUR_STYLE", "dark")
	const reply = "**assistant text**\n\n```go\nfmt.Println(42)\n```"
	fp := &fakeProvider{reply: chat.Response{Message: chat.Message{Role: chat.Assistant, Content: reply}}}
	m := newPicked(fp, "**system text**")
	typeAndEnter(t, m, "**user text**")
	m.msgs = append(m.msgs, chat.Message{Role: chat.Tool, Content: "**tool output**"})

	got := m.transcript()
	for _, want := range []string{"**system text**", "**user text**", "**tool output**", "assistant text", "Println"} {
		if !strings.Contains(got, want) {
			t.Errorf("transcript missing %q", want)
		}
	}
	if strings.Contains(got, "**assistant text**") || strings.Contains(got, "```") {
		t.Errorf("transcript contains raw assistant Markdown: %q", got)
	}

	typeAndEnter(t, m, "/edit 2")
	if got := m.ta.Value(); got != reply {
		t.Errorf("editor = %q, want original Markdown %q", got, reply)
	}
}

func TestAssistantMarkdownReflowsOnResize(t *testing.T) {
	t.Setenv("GLAMOUR_STYLE", "dark")
	m := newPicked(&fakeProvider{}, "")
	m.msgs = []chat.Message{{Role: chat.Assistant, Content: "alpha beta gamma delta epsilon zeta eta theta iota kappa lambda"}}
	wide := m.transcript()
	m.Update(tea.WindowSizeMsg{Width: 30, Height: 30})
	narrow := m.transcript()
	if strings.Count(narrow, "\n") <= strings.Count(wide, "\n") || !strings.Contains(narrow, "lambda") {
		t.Errorf("reply did not reflow on resize: %q", narrow)
	}
}

func TestAssistantMarkdownFallsBackWhenStyleIsUnavailable(t *testing.T) {
	t.Setenv("GLAMOUR_STYLE", filepath.Join(t.TempDir(), "missing.json"))
	m := newPicked(&fakeProvider{}, "")
	m.msgs = []chat.Message{{Role: chat.Assistant, Content: "**raw reply**"}}
	if got := m.transcript(); !strings.Contains(got, "**raw reply**") {
		t.Errorf("transcript missing raw reply: %q", got)
	}
}

func TestSlashCommandPaletteFuzzySearchAndRun(t *testing.T) {
	m := newPicked(&fakeProvider{}, "")
	m.searching = true
	m.searchQuery = "hlp"
	matches := m.matchingSlashCommands()
	if len(matches) != 1 || matches[0].name != "/help" {
		t.Fatalf("fuzzy slash command matches = %+v", matches)
	}
	if got := m.paletteView(); !strings.Contains(got, "/help") || !strings.Contains(got, "Show command help") {
		t.Fatalf("palette should show command and description: %q", got)
	}
	m.searchCursor = 0
	_, cmd := m.paletteKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd != nil || m.searching || !strings.Contains(strings.Join(m.notes, "\n"), helpText) {
		t.Fatalf("selecting /help should execute the command; searching=%v notes=%v", m.searching, m.notes)
	}
}

func TestSlashCommandPalettePrefillsArguments(t *testing.T) {
	m := newPicked(&fakeProvider{}, "")
	if cmd := m.chooseSlashCommand(slashCommand{name: "/edit"}); cmd != nil {
		t.Fatal("argument-taking command should not run immediately")
	}
	if m.ta.Value() != "/edit " {
		t.Fatalf("editor = %q, want command prefix", m.ta.Value())
	}
}

func TestFuzzyScoreAllowsOutOfOrderCharacters(t *testing.T) {
	if _, ok := fuzzyScore("gtt", "go test ./..."); !ok {
		t.Fatal("expected subsequence match")
	}
	if _, ok := fuzzyScore("xyz", "go test ./..."); ok {
		t.Fatal("unexpected match")
	}
}
