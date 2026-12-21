package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"github.com/krilor/kikka/internal/chat"
	"github.com/krilor/kikka/internal/session"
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
		{Message: chat.Message{Role: chat.Assistant, Content: "I will use a tool", ToolCalls: []chat.ToolCall{call}}},
		{Message: chat.Message{Role: chat.Assistant, Content: "done"}},
	}}
	m := newPicked(&sp.fakeProvider, "sys")
	m.cfg.Provider = sp
	m.markdown = nil

	typeAndEnter(t, m, "say hello")
	if len(sp.reqs) != 2 {
		t.Fatalf("expected the tool result to be sent back automatically, got %d calls", len(sp.reqs))
	}
	if r := sp.reqs[0]; r.System != "sys" || r.Model != "m1" || len(r.Tools) != 1 || r.Tools[0].Function.Name != chat.BashTool {
		t.Errorf("request = %+v", r)
	}
	got := sp.reqs[1].Messages
	if len(got) != 4 || got[1].Role != chat.Assistant || got[1].Content != "I will use a tool" || len(got[1].ToolCalls) != 0 ||
		got[2].Role != chat.Assistant || got[2].Content != "" || len(got[2].ToolCalls) != 1 || got[2].ToolCalls[0] != call ||
		got[3].Role != chat.Tool || got[3].ToolCallID != "c1" || got[3].Content != "hello\n[exit code 0]" {
		t.Errorf("second request messages = %+v", got)
	}
	if last := m.msgs[len(m.msgs)-1]; last.Content != "done" || m.busy {
		t.Errorf("last = %+v busy=%v", last, m.busy)
	}
	text := m.vp.GetContent()
	for _, want := range []string{"[2] assistant ▾", "I will use a tool", "[3] tool call (bash)", "[4] tool result", "[5] assistant ▾", "done"} {
		if !strings.Contains(text, want) {
			t.Errorf("transcript missing %q", want)
		}
	}
	if strings.Count(text, "collapsed") != 2 || strings.Contains(text, "[exit code 0]") ||
		strings.Contains(text, "echo hello") {
		t.Fatalf("call arguments and output should be collapsed: %q", text)
	}
	press(m, tea.KeyUp, tea.KeyUp, tea.KeySpace)
	if text := m.vp.GetContent(); !strings.Contains(text, "[exit code 0]") || strings.Contains(text, "echo hello") {
		t.Fatalf("expanding a result should not open its call: %q", text)
	}
	press(m, tea.KeySpace, tea.KeyUp, tea.KeySpace)
	if text := m.vp.GetContent(); !strings.Contains(text, "echo hello") || !strings.Contains(text, "I will use a tool") ||
		strings.Contains(text, "[exit code 0]") {
		t.Fatalf("expanding a call should not open its result: %q", text)
	}
	press(m, tea.KeyUp, tea.KeySpace)
	if text := m.vp.GetContent(); strings.Contains(text, "I will use a tool") || !strings.Contains(text, "echo hello") {
		t.Fatalf("collapsing assistant text should leave the tool call open: %q", text)
	}
	press(m, tea.KeyEscape)
	typeAndEnter(t, m, "/edit 5")
	if m.ta.Value() != "done" {
		t.Fatalf("/edit should use the visible row number, got %q", m.ta.Value())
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

	press(m, tea.KeyUp, tea.KeySpace, tea.KeyUp)
	got, _ := m.transcript()
	for _, want := range []string{"**system text**", "**user text**", "**tool output**", "assistant text", "Println"} {
		if !strings.Contains(got, want) {
			t.Errorf("transcript missing %q", want)
		}
	}
	if strings.Contains(got, "**assistant text**") || strings.Contains(got, "```") {
		t.Errorf("transcript contains raw assistant Markdown: %q", got)
	}

	press(m, 'i')
	if got := m.ta.Value(); got != reply {
		t.Errorf("editor = %q, want original Markdown %q", got, reply)
	}
}

func TestAssistantMarkdownReflowsOnResize(t *testing.T) {
	t.Setenv("GLAMOUR_STYLE", "dark")
	m := newPicked(&fakeProvider{}, "")
	m.msgs = []chat.Message{{Role: chat.Assistant, Content: "alpha beta gamma delta epsilon zeta eta theta iota kappa lambda"}}
	wide, _ := m.transcript()
	m.Update(tea.WindowSizeMsg{Width: 30, Height: 30})
	narrow, _ := m.transcript()
	if strings.Count(narrow, "\n") <= strings.Count(wide, "\n") || !strings.Contains(narrow, "lambda") {
		t.Errorf("reply did not reflow on resize: %q", narrow)
	}
}

func TestAssistantMarkdownFallsBackWhenStyleIsUnavailable(t *testing.T) {
	t.Setenv("GLAMOUR_STYLE", filepath.Join(t.TempDir(), "missing.json"))
	m := newPicked(&fakeProvider{}, "")
	m.msgs = []chat.Message{{Role: chat.Assistant, Content: "**raw reply**"}}
	if got, _ := m.transcript(); !strings.Contains(got, "**raw reply**") {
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

func press(m *model, keys ...rune) {
	for _, code := range keys {
		msg := tea.KeyPressMsg{Code: code}
		if code == tea.KeySpace || unicode.IsLetter(code) && code < 128 {
			msg.Text = string(code)
		}
		m.Update(msg)
	}
}

func TestBrowseAndToggleReply(t *testing.T) {
	const reply = "first line of the reply"
	fp := &fakeProvider{reply: chat.Response{Message: chat.Message{Role: chat.Assistant, Content: reply + strings.Repeat("\nmore text", 40)}}}
	m := newPicked(fp, "")
	m.markdown = nil
	typeAndEnter(t, m, "question")
	if got := m.View().Content; !strings.Contains(got, "more text") || strings.Contains(got, "collapsed") {
		t.Fatalf("reply should be expanded by default: %q", got)
	}
	for _, hint := range []string{"↑/↓ browse", "space expand/collapse", "dd delete", "i edit", "o/O insert below/above", "cc clear and edit"} {
		if !strings.Contains(m.View().Content, hint) {
			t.Errorf("missing key hint %q", hint)
		}
	}
	press(m, tea.KeyUp, tea.KeySpace, tea.KeySpace)
	if got := m.vp.View(); !strings.Contains(got, "> [2]") || !strings.Contains(got, reply) {
		t.Fatalf("expanding should show the start of the selected reply: %q", got)
	}
	press(m, tea.KeyUp, tea.KeyUp)
	if got := m.vp.View(); !strings.Contains(got, "> [1]") {
		t.Fatalf("up should stop at the first message: %q", got)
	}
	press(m, tea.KeyDown, tea.KeySpace)
	if got := m.vp.View(); !strings.Contains(got, "> [2]") || strings.Contains(got, reply) {
		t.Fatalf("space should collapse the selected reply again: %q", got)
	}
	press(m, tea.KeyDown)
	if m.selected != 0 || !m.ta.Focused() {
		t.Fatal("down past the latest message should focus the composer")
	}
	press(m, 'i', tea.KeySpace, 'd', 'd', 'c', 'c', 'o', 'O')
	if m.ta.Value() != "i ddccoO" || m.edit != editNone || len(m.msgs) != 2 {
		t.Fatalf("shortcut keys should be ordinary text in the composer: %q", m.ta.Value())
	}
}

func TestTranscriptEditAndDelete(t *testing.T) {
	m := newPicked(&fakeProvider{}, "")
	m.msgs = []chat.Message{{Role: chat.User, Content: "question"}, {Role: chat.Assistant, Content: "reply"}}
	press(m, tea.KeyUp, 'i')
	if m.edit != editMessage || m.ta.Value() != "reply" || !m.ta.Focused() {
		t.Fatal("i should open the selected message in the editor")
	}
	m.ta.SetValue("edited")
	press(m, tea.KeyEnter)
	if m.msgs[1].Content != "edited" {
		t.Fatal("enter should save the edit")
	}
	press(m, tea.KeyUp, tea.KeySpace, 'd', tea.KeyUp, 'd')
	if len(m.msgs) != 2 {
		t.Fatal("navigation should reset the delete shortcut")
	}
	press(m, 'd')
	if len(m.msgs) != 1 || m.selected != 1 || m.isExpanded(0) {
		t.Fatal("dd should delete the selected message and keep the surviving reply collapsed")
	}
	press(m, 'd', 'd')
	if len(m.msgs) != 0 || m.selected != 0 || !m.ta.Focused() || len(m.toggled) != 0 {
		t.Fatal("deleting the only message should clear selection and return to the composer")
	}
}

func TestTranscriptDeleteKeepsToolHistoryConsistent(t *testing.T) {
	m := newPicked(&fakeProvider{}, "")
	m.msgs = []chat.Message{
		{Role: chat.User, Content: "question"},
		{Role: chat.Assistant, Content: "using a tool"},
		{Role: chat.Assistant, ToolCalls: []chat.ToolCall{{ID: "c1"}}},
		{Role: chat.Tool, ToolCallID: "c1", Content: "result"},
		{Role: chat.Assistant, Content: "reply"},
	}
	press(m, tea.KeyUp, tea.KeyUp, tea.KeyUp, 'd', 'd')
	if len(m.msgs) != 3 || m.msgs[1].Content != "using a tool" || m.msgs[2].Content != "reply" || m.selected != 3 {
		t.Fatalf("deleting a split tool call row should remove its results but keep the assistant text: %+v", m.msgs)
	}
}

func TestRetriedReplyStartsExpanded(t *testing.T) {
	fp := &fakeProvider{reply: chat.Response{Message: chat.Message{Role: chat.Assistant, Content: "old reply"}}}
	m := newPicked(fp, "")
	m.markdown = nil
	typeAndEnter(t, m, "question")
	press(m, tea.KeyUp, tea.KeySpace, tea.KeyEscape)
	fp.reply.Message.Content = "replacement reply"
	typeAndEnter(t, m, "/retry")
	if got := m.vp.GetContent(); !strings.Contains(got, "replacement reply") || strings.Contains(got, "collapsed") {
		t.Fatalf("replacement reply should start expanded even if the previous one was collapsed: %q", got)
	}
}

func TestTranscriptOpenMessage(t *testing.T) {
	for _, tc := range []struct {
		key rune
		idx int
	}{{'O', 1}, {'o', 2}} {
		t.Run(string(tc.key), func(t *testing.T) {
			fp := &fakeProvider{}
			m := newPicked(fp, "")
			m.msgs = []chat.Message{
				{Role: chat.User, Content: "question"},
				{Role: chat.Assistant, Content: "reply"},
				{Role: chat.User, Content: "follow-up"},
			}
			press(m, tea.KeyUp, tea.KeyUp, tea.KeySpace, tc.key)
			if m.edit != insertMessage || m.ta.Value() != "" || !m.ta.Focused() || len(m.msgs) != 3 {
				t.Fatal("opening a message should focus a blank editor without changing history")
			}
			m.ta.SetValue("/literal text")
			press(m, tea.KeyEnter)
			if len(m.msgs) != 4 || m.msgs[tc.idx].Role != chat.User || m.msgs[tc.idx].Content != "/literal text" || len(fp.reqs) != 0 {
				t.Fatalf("expected a user message inserted without a request: %+v", m.msgs)
			}
			replyIdx := 1
			if tc.idx == 1 {
				replyIdx++
			}
			if m.isExpanded(replyIdx) {
				t.Fatal("insertion should preserve the reply's expansion state")
			}
			press(m, tea.KeyUp, 'o', 'c', tea.KeyEscape)
			if m.edit != editNone || m.ta.Value() != "" || len(m.msgs) != 4 {
				t.Fatal("escape should discard an unsaved insertion")
			}
		})
	}
}

func TestTranscriptChangeMessage(t *testing.T) {
	m := newPicked(&fakeProvider{}, "")
	m.msgs = []chat.Message{{Role: chat.Assistant, Content: "first\nsecond"}}
	press(m, tea.KeyUp, 'c', tea.KeyUp, 'c')
	if m.edit != editNone {
		t.Fatal("navigation should reset the pending change shortcut")
	}
	press(m, 'c')
	if m.edit != editMessage || !m.ta.Focused() || m.ta.Value() != "" || m.msgs[0].Content != "first\nsecond" {
		t.Fatal("cc should clear the editor, not the saved message")
	}
	press(m, tea.KeyEscape)
	if m.edit != editNone || m.msgs[0].Content != "first\nsecond" {
		t.Fatal("escape should restore the original message")
	}
	press(m, tea.KeyUp, 'c', 'c', 'c', 'o', tea.KeyEnter)
	if m.msgs[0].Role != chat.Assistant || m.msgs[0].Content != "co" {
		t.Fatalf("enter should save the replacement in the same message: %+v", m.msgs[0])
	}
}

func TestTranscriptPageKeys(t *testing.T) {
	m := newPicked(&fakeProvider{}, "")
	for i := 1; i <= 100; i++ {
		m.msgs = append(m.msgs, chat.Message{Role: chat.Assistant, Content: fmt.Sprint(i)})
	}
	press(m, tea.KeyUp)
	bottom := m.vp.YOffset()
	press(m, tea.KeyPgUp)
	if m.vp.YOffset() != bottom-m.vp.Height() || m.selected >= 99 || !strings.Contains(m.vp.View(), fmt.Sprintf("> [%d]", m.selected)) {
		t.Fatalf("page up should move the page and selection, offset=%d selected=%d", m.vp.YOffset(), m.selected)
	}
	previous := m.selected
	press(m, tea.KeyPgDown)
	if m.vp.YOffset() != bottom || m.selected <= previous || !strings.Contains(m.vp.View(), fmt.Sprintf("> [%d]", m.selected)) {
		t.Fatalf("page down should move the page and selection, offset=%d selected=%d", m.vp.YOffset(), m.selected)
	}
	press(m, tea.KeyEscape)
	m.ta.SetValue("draft")
	press(m, tea.KeyPgUp, tea.KeyPgDown)
	if m.selected != 0 || !m.ta.Focused() || m.ta.Value() != "draft" || m.vp.YOffset() != bottom {
		t.Fatal("paging from the composer should preserve focus and the draft")
	}
}

func TestTranscriptPageKeysScrollThroughLongReply(t *testing.T) {
	m := newPicked(&fakeProvider{}, "")
	m.markdown = nil
	m.Update(completionMsg{resp: chat.Response{Message: chat.Message{
		Role: chat.Assistant, Content: strings.Repeat("long reply\n", 100),
	}}})
	press(m, tea.KeyUp)
	top := m.vp.YOffset()
	press(m, tea.KeyPgDown)
	if m.vp.YOffset() != top+m.vp.Height() || m.selected != 1 {
		t.Fatal("page down should scroll through the reply without changing the selection")
	}
	press(m, tea.KeyPgUp)
	if m.vp.YOffset() != top || m.selected != 1 {
		t.Fatal("page up should return to the start of the reply")
	}
}

func TestResumeRestoresConversationWithoutSending(t *testing.T) {
	fp := &fakeProvider{reply: chat.Response{Message: chat.Message{Role: chat.Assistant, Content: "reply"}}}
	saved := session.State{
		Model: "m2", System: "edited system", Draft: "next question",
		Messages: []chat.Message{{Role: chat.User, Content: "previous question"}},
	}
	m := New(Config{Provider: fp, Model: "m1", Resume: &saved}).(*model)
	_, cmd := m.Update(m.loadModels())
	if m.picking || cmd != nil || len(fp.reqs) != 0 {
		t.Fatal("resuming should open the conversation without sending a request")
	}
	if draft := m.Session().Draft; draft != saved.Draft {
		t.Fatalf("draft = %q; want %q", draft, saved.Draft)
	}
	_, cmd = m.submit()
	run(m, cmd)
	if len(fp.reqs) != 1 {
		t.Fatalf("got %d requests; want 1", len(fp.reqs))
	}
	req := fp.reqs[0]
	if req.Model != saved.Model || req.System != saved.System || len(req.Messages) != 2 ||
		req.Messages[0].Content != saved.Messages[0].Content || req.Messages[1].Content != saved.Draft {
		t.Fatalf("unexpected resumed request: %+v", req)
	}
}

func TestResumeSplitsLegacyMixedReply(t *testing.T) {
	saved := session.State{Messages: []chat.Message{
		{Role: chat.Assistant, Content: "earlier reply"},
		{Role: chat.User, Content: "next question"},
		{Role: chat.Assistant, Content: "using a tool", ToolCalls: []chat.ToolCall{{ID: "c1"}}},
	}}
	m := New(Config{Resume: &saved}).(*model)
	msgs := m.Session().Messages
	if len(msgs) != 4 || msgs[2].Content != "using a tool" || len(msgs[2].ToolCalls) != 0 ||
		msgs[3].Content != "" || len(msgs[3].ToolCalls) != 1 || msgs[3].ToolCalls[0].ID != "c1" {
		t.Fatalf("resumed session messages = %+v", msgs)
	}
	got, lines := m.transcript()
	if len(lines) != 4 || !strings.Contains(got, "earlier reply") || !strings.Contains(got, "using a tool") ||
		!strings.Contains(got, "[4] tool call") || strings.Count(got, "collapsed") != 1 {
		t.Fatalf("resumed transcript has incorrect default expansion or rows: %q", got)
	}
}

func TestToolCallHeaderListsDistinctToolNames(t *testing.T) {
	msg := chat.Message{Role: chat.Assistant, ToolCalls: []chat.ToolCall{
		{Function: chat.Call{Name: "bash"}},
		{Function: chat.Call{Name: "bash"}},
		{Function: chat.Call{Name: "other"}},
	}}
	if got := messageType(msg); got != "tool calls (bash, other)" {
		t.Errorf("tool call header = %q", got)
	}
}
