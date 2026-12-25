package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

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
		switch msg := msg.(type) {
		case tea.BatchMsg:
			// Model and tool calls batch the work first and the UI-only timer second.
			cmd = msg[0]
		case completionMsg, toolResultMsg, minionResultMsg:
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

func TestAgentsInRequestsAndTranscript(t *testing.T) {
	const agents = "# Project rules\n\n- Run tests.\n- Show `</section>` & `<example>`.\n"
	const section = `<section-agent-md>` + "\n" +
		"# Project rules\n\n- Run tests.\n- Show `</section>` & `<example>`.\n</section-agent-md>"
	fp := &fakeProvider{reply: chat.Response{Output: []chat.Item{chat.TextMessage(chat.Assistant, "reply")}}}
	m := newPicked(fp, "sys")
	m.cfg.Agents = agents
	typeAndEnter(t, m, "first question")
	typeAndEnter(t, m, "second question")
	if len(fp.reqs) != 2 {
		t.Fatalf("got %d requests; want 2", len(fp.reqs))
	}
	for i, req := range fp.reqs {
		if len(req.Input) != 4+2*i ||
			req.Input[0].Role != chat.Developer || req.Input[0].Text() != `<context type="system" from=""/>`+"\n\nsys" ||
			req.Input[2].Role != chat.Developer || !strings.HasPrefix(req.Input[2].Text(), `<context type="project-instructions" from=".AGENTS.md"/>`+"\n\n") || !strings.HasSuffix(req.Input[2].Text(), section) ||
			req.Input[3].Role != chat.User || req.Input[3].Text() != "first question" {
			t.Errorf("unexpected request %d: %+v", i, req)
		}
	}
	transcript := m.vp.GetContent()
	for _, want := range []string{"[developer · .AGENTS.md]", "# Project rules", "- Run tests.", "`</section>` & `<example>`"} {
		if !strings.Contains(transcript, want) {
			t.Errorf("transcript missing .AGENTS.md content %q", want)
		}
	}
	if strings.Contains(transcript, "section-agent-md") {
		t.Error("transcript should not show the request section wrapper")
	}
	state := m.Session()
	if state.Instructions != "sys" || len(state.Input) != 4 || state.Input[0].Role != chat.User {
		t.Errorf("unexpected session state: %+v", state)
	}
}

func TestPrekFinalReviewInRequest(t *testing.T) {
	m := newPicked(&fakeProvider{}, "sys")
	input := []chat.Item{chat.TextMessage(chat.User, "make a change")}
	without := m.request(m.modelID, input, nil)
	m.cfg.PrekConfig = ".pre-commit-config.yaml"
	with := m.request(m.modelID, input, nil)
	if len(with.Input) != len(without.Input)+1 {
		t.Fatalf("got %d input items with prek, want %d", len(with.Input), len(without.Input)+1)
	}
	review := with.Input[len(with.Input)-2]
	if review.Role != chat.Developer || !strings.Contains(review.Text(), "After changing files") ||
		!strings.Contains(review.Text(), "`prek run --files $(git diff --name-only HEAD; git ls-files -o --exclude-standard) --hide-status passed --hide-status skipped` as a final review step") {
		t.Errorf("unexpected final review message: %+v", review)
	}
	if last := with.Input[len(with.Input)-1]; last.Role != chat.User || last.Text() != input[0].Text() {
		t.Errorf("unexpected last input item: %+v", last)
	}
	overview, _ := m.transcript()
	plainOverview := strings.Join(strings.Fields(ansi.Strip(overview)), " ")
	// Terminal wrapping may break a hyphenated token across lines. Rejoin it
	// before checking the rendered developer instruction.
	plainOverview = strings.ReplaceAll(plainOverview, "- ", "-")
	for _, want := range []string{"[developer]", "sys", "[developer · prompts/sandbox.md]", "[developer · .pre-commit-config.yaml]", "prek run --files $(git diff --name-only HEAD; git ls-files -o --exclude-standard) --hide-status passed --hide-status skipped"} {
		if !strings.Contains(plainOverview, want) {
			t.Errorf("message overview missing developer instruction %q: %s", want, plainOverview)
		}
	}
	if strings.Contains(plainOverview, "[system]") {
		t.Errorf("system prompt should appear as a developer message: %s", overview)
	}
}

func TestBashToolRunsAutomatically(t *testing.T) {
	call := chat.FunctionCall{CallID: "c1", Name: chat.BashTool, Arguments: `{"command":"echo hello","intent":"edit"}`}
	sp := &scriptedProvider{replies: []chat.Response{
		{Output: []chat.Item{chat.TextMessage(chat.Assistant, "I will use a tool"), call.Item()}},
		{Output: []chat.Item{chat.TextMessage(chat.Assistant, "done")}},
	}}
	m := newPicked(&sp.fakeProvider, "sys")
	m.cfg.Provider = sp
	m.markdown = nil

	typeAndEnter(t, m, "say hello")
	if len(sp.reqs) != 2 {
		t.Fatalf("expected the tool result to be sent back automatically, got %d calls", len(sp.reqs))
	}
	if r := sp.reqs[0]; r.Model != "m1" || len(r.Tools) != 2 || r.Tools[0].Name != chat.BashTool {
		t.Errorf("request = %+v", r)
	}
	got := sp.reqs[1].Input[1:] // Skip the system message.
	if len(got) != 5 || got[1].Role != chat.User || got[2].Role != chat.Assistant || got[2].Text() != "I will use a tool" ||
		got[3].Type != chat.FunctionCallItem || got[3].Call() != call ||
		got[4].Type != chat.FunctionCallOutput || got[4].CallID != "c1" || got[4].Text() != "<stdout>\nhello\n</stdout>\n<stderr>\n</stderr>\n<exit_code>0</exit_code>\n<diagnostics>\nGo diagnostics unavailable.\n</diagnostics>" {
		t.Errorf("second request messages = %+v", got)
	}
	if last := m.msgs[len(m.msgs)-1]; last.Text() != "done" || m.busy {
		t.Errorf("last = %+v busy=%v", last, m.busy)
	}
	for i, item := range m.msgs {
		if item.Timing.At.IsZero() {
			t.Errorf("row %d is missing timing: %+v", i+1, item)
		}
	}
	if modelTime, toolCallTime := m.msgs[1].Timing, m.msgs[2].Timing; modelTime != toolCallTime {
		t.Errorf("tool call timing = %v; want model timing %v", toolCallTime, modelTime)
	}
	if m.msgs[3].Timing.At.Before(m.msgs[2].Timing.At) || m.msgs[3].Timing.Elapsed <= 0 {
		t.Errorf("unexpected tool execution timing: %v", m.msgs[3].Timing)
	}
	text := strings.Join(strings.Fields(ansi.Strip(m.vp.GetContent())), " ")
	for _, want := range []string{"[2] assistant ▾", "I will use a tool", "[3] tool call (bash) [edit] [id: c1]", "[4] tool result [id: c1]", "[5] assistant ▾", "done"} {
		if !strings.Contains(text, want) {
			t.Errorf("transcript missing %q", want)
		}
	}
	if strings.Count(text, "▸") != 2 || strings.Contains(text, "<exit_code>0</exit_code>") ||
		strings.Contains(text, "echo hello") {
		t.Fatalf("call arguments and output should be collapsed: %q", text)
	}
	press(m, tea.KeyUp, tea.KeyUp, tea.KeySpace)
	if text := strings.Join(strings.Fields(ansi.Strip(m.vp.GetContent())), " "); !strings.Contains(text, "[4] tool result [id: c1] ▾") ||
		!strings.Contains(text, "<exit_code>0</exit_code>") || strings.Contains(text, "echo hello") {
		t.Fatalf("expanding a result should not open its call: %q", text)
	}
	press(m, tea.KeySpace, tea.KeyUp, tea.KeySpace)
	if text := strings.Join(strings.Fields(ansi.Strip(m.vp.GetContent())), " "); !strings.Contains(text, "[3] tool call (bash) [edit] [id: c1] ▾") ||
		!strings.Contains(text, "echo hello") || !strings.Contains(text, "I will use a tool") ||
		strings.Contains(text, "<exit_code>0</exit_code>") {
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
	call := chat.FunctionCall{CallID: "c1", Name: chat.BashTool, Arguments: `{"command":"echo again","intent":"edit"}`}
	sp := &scriptedProvider{replies: []chat.Response{{Output: []chat.Item{chat.TextMessage(chat.Assistant, "ok")}}}}
	m := newPicked(&sp.fakeProvider, "")
	m.cfg.Provider = sp
	m.msgs = []chat.Item{
		chat.TextMessage(chat.User, "go"),
		call.Item(),
	}
	typeAndEnter(t, m, "typed while pending")
	if len(m.msgs) != 2 {
		t.Fatalf("a message must not be appended after unanswered tool calls: %+v", m.msgs)
	}
	typeAndEnter(t, m, "/retry")
	if len(sp.reqs) != 1 || sp.reqs[0].Input[3].Text() != "<stdout>\nagain\n</stdout>\n<stderr>\n</stderr>\n<exit_code>0</exit_code>\n<diagnostics>\nGo diagnostics unavailable.\n</diagnostics>" {
		t.Errorf("requests = %+v", sp.reqs)
	}
}

func TestEditSystemAndMessageThenRetry(t *testing.T) {
	fp := &fakeProvider{reply: chat.Response{Output: []chat.Item{chat.TextMessage(chat.Assistant, "hi")}}}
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
	if len(r.Input) != 3 || r.Input[0].Text() != `<context type="system" from=""/>`+"\n\nnew sys" || r.Input[2].Text() != "edited" {
		t.Errorf("retry request = %+v", r)
	}
}

func TestUndoAndSlashEscape(t *testing.T) {
	fp := &fakeProvider{reply: chat.Response{Output: []chat.Item{chat.TextMessage(chat.Assistant, "hi")}}}
	m := newPicked(fp, "")
	typeAndEnter(t, m, "//etc/passwd")
	if m.msgs[0].Text() != "/etc/passwd" {
		t.Errorf("content = %q", m.msgs[0].Text())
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
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	return m
}

func TestModelPickerPreselectsDefaultAndSelects(t *testing.T) {
	fp := &fakeProvider{}
	m := New(Config{Provider: fp, Model: "m2", MinionModel: "m1"}).(*model)
	m.Update(modelsMsg{models: []chat.Model{{ID: "m1", Selectable: true}, {ID: "m2", Selectable: true}, {ID: "x", Endpoints: []string{"/responses"}}, {ID: "m3", Selectable: true}}})
	if !m.picking || m.cursor != 1 {
		t.Fatalf("picking=%v cursor=%d", m.picking, m.cursor)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown}) // skips the unselectable model
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.picking || !m.pickingMinion || m.cursor != 0 || m.modelID != "m3" {
		t.Fatalf("expected minion picker preselected on m1; picking=%v model=%q cursor=%d", m.picking, m.modelID, m.cursor)
	}
	press(m, tea.KeyEnter)
	if m.picking || m.minionModelID != "m1" {
		t.Errorf("picking=%v minion model=%q", m.picking, m.minionModelID)
	}
}

func TestModelPickerDisplaysAlignedCosts(t *testing.T) {
	inputA, outputA, writeA, readA := "$0.000001", "$0.000002", "$0.000003", "$0.0000005"
	inputB, outputB, writeB, readB := "$0.1", "$0.2", "$0.3", "$0.4"
	m := New(Config{Provider: &fakeProvider{}, Model: "m"}).(*model)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	m.Update(modelsMsg{models: []chat.Model{
		{ID: "short", Selectable: true, Cost: &chat.ModelCost{Input: inputA, Output: outputA, CacheWrite: writeA, CacheRead: readA}},
		{ID: "a-much-longer-model", Selectable: true, Cost: &chat.ModelCost{Input: inputB, Output: outputB, CacheWrite: writeB, CacheRead: readB}},
	}})
	view := m.pickerView()
	for _, label := range []string{"Input", "Output", "Cache write", "Cache use", "Prices per 1M tokens", "$0.000001", "$0.0000005", "$0.1", "$0.4"} {
		if !strings.Contains(view, label) {
			t.Errorf("picker missing %q in %q", label, view)
		}
	}
	rowA, rowB := ansi.Strip(m.modelRow(0)), ansi.Strip(m.modelRow(1))
	if strings.Index(rowA, "$0.000001")+len("$0.000001") != strings.Index(rowB, "$0.1")+len("$0.1") {
		t.Errorf("input cost column is not aligned:\n%s\n%s", rowA, rowB)
	}
	if strings.Index(rowA, "$0.0000005")+len("$0.0000005") != strings.Index(rowB, "$0.4")+len("$0.4") {
		t.Errorf("cache use column is not aligned:\n%s\n%s", rowA, rowB)
	}
}

func TestModelCommandOpensPicker(t *testing.T) {
	m := newPicked(&fakeProvider{}, "")
	typeAndEnter(t, m, "/model")
	if !m.picking || m.pickingMinion || !m.pickingMainOnly {
		t.Fatalf("expected main-model picker, picking=%v minion=%v mainOnly=%v", m.picking, m.pickingMinion, m.pickingMainOnly)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.picking || m.modelID != "m2" || m.minionModelID != "m1" {
		t.Errorf("picker result: picking=%v main=%q minion=%q", m.picking, m.modelID, m.minionModelID)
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
	fp := &fakeProvider{reply: chat.Response{Output: []chat.Item{chat.TextMessage(chat.Assistant, reply)}}}
	m := newPicked(fp, "**system text**")
	typeAndEnter(t, m, "**user text**")
	m.msgs = append(m.msgs, chat.ToolResult("", "**tool output**"))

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
	m.msgs = []chat.Item{chat.TextMessage(chat.Assistant, "alpha beta gamma delta epsilon zeta eta theta iota kappa lambda")}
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
	m.msgs = []chat.Item{chat.TextMessage(chat.Assistant, "**raw reply**")}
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

func TestToolsCommandShowsHarnessTools(t *testing.T) {
	const environment = "OS: Example Linux. Detected tools (non-exhaustive): git (2.50)."
	const notice = "Bash runs in a mostly read-only sandbox with no direct internet access."
	for _, tc := range []struct {
		name      string
		noSandbox bool
	}{
		{"default", false},
		{"no-sandbox", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fp := &fakeProvider{}
			m := newPicked(fp, "")
			m.cfg.BashEnvironment = environment
			m.cfg.NoSandbox = tc.noSandbox
			m.Update(tea.WindowSizeMsg{Width: 240, Height: 60})

			typeAndEnter(t, m, "/tools")
			if len(fp.reqs) != 0 {
				t.Fatal("/tools should not send a model request")
			}
			got := m.vp.GetContent()
			for _, want := range []string{"Tools available in this harness:", "bash (function)", "minion (function)", "Run a bash command", environment, "Parameters:", `"command"`, `"intent"`, `"discovery"`, `"edit"`, `"verification"`, `"review"`} {
				if !strings.Contains(got, want) {
					t.Errorf("/tools output missing %q: %s", want, got)
				}
			}
			if tc.noSandbox && strings.Contains(got, notice) {
				t.Errorf("sandbox notice should not appear with --no-sandbox: %s", got)
			} else if !tc.noSandbox && (!strings.Contains(got, "[developer · prompts/sandbox.md]") || !strings.Contains(got, notice)) {
				t.Errorf("message overview should include the sandbox developer message: %s", got)
			}
			typeAndEnter(t, m, "hello")
			if len(fp.reqs) != 1 || len(fp.reqs[0].Tools) != 2 {
				t.Fatalf("expected one request with the bash and minion tools: %+v", fp.reqs)
			}
			input := fp.reqs[0].Input
			if tc.noSandbox {
				if len(input) != 1 || input[0].Role != chat.User {
					t.Errorf("--no-sandbox should omit the developer message: %+v", input)
				}
			} else if len(input) != 2 || input[0].Role != chat.Developer ||
				input[0].Text() != `<context type="sandbox" from="prompts/sandbox.md"/>`+"\n\n"+notice || input[1].Role != chat.User {
				t.Errorf("expected a separate sandbox developer message before history: %+v", input)
			}
			for _, tool := range fp.reqs[0].Tools {
				if strings.Contains(tool.Description, notice) {
					t.Errorf("sandbox notice should not appear in tool description: %q", tool.Description)
				}
				var schema struct {
					Required   []string `json:"required"`
					Properties map[string]struct {
						Type string   `json:"type"`
						Enum []string `json:"enum"`
					} `json:"properties"`
				}
				if err := json.Unmarshal(tool.Parameters, &schema); err != nil {
					t.Fatalf("%s: invalid schema: %v", tool.Name, err)
				}
				intent := schema.Properties["intent"]
				if !slices.Contains(schema.Required, "intent") || intent.Type != "string" ||
					!slices.Equal(intent.Enum, []string{"discovery", "edit", "verification", "review"}) {
					t.Errorf("%s: expected required intent enum; schema = %s", tool.Name, tool.Parameters)
				}
			}
			// The viewport pads each rendered line to its width.
			lines := strings.Split(got, "\n")
			for i, line := range lines {
				lines[i] = strings.TrimRight(line, " ")
			}
			if desc := fp.reqs[0].Tools[0].Description; !strings.Contains(strings.Join(lines, "\n"), desc) {
				t.Errorf("model and /tools descriptions differ: model description = %q", desc)
			}
			if got := m.paletteView(); !strings.Contains(got, "/tools") || !strings.Contains(got, "Show tools available") {
				t.Errorf("slash-command palette does not include /tools: %q", got)
			}
		})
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
	fp := &fakeProvider{reply: chat.Response{Output: []chat.Item{chat.TextMessage(chat.Assistant, reply+strings.Repeat("\nmore text", 40))}}}
	m := newPicked(fp, "")
	m.markdown = nil
	typeAndEnter(t, m, "question")
	if got := m.View().Content; !strings.Contains(got, "more text") || strings.Contains(got, "▸") {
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
	m.msgs = []chat.Item{chat.TextMessage(chat.User, "question"), chat.TextMessage(chat.Assistant, "reply")}
	press(m, tea.KeyUp, 'i')
	if m.edit != editMessage || m.ta.Value() != "reply" || !m.ta.Focused() {
		t.Fatal("i should open the selected message in the editor")
	}
	m.ta.SetValue("edited")
	press(m, tea.KeyEnter)
	if m.msgs[1].Text() != "edited" {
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
	m.msgs = []chat.Item{
		chat.TextMessage(chat.User, "question"),
		chat.TextMessage(chat.Assistant, "using a tool"),
		(chat.FunctionCall{CallID: "c1"}).Item(),
		chat.ToolResult("c1", "result"),
		chat.TextMessage(chat.Assistant, "reply"),
	}
	press(m, tea.KeyUp, tea.KeyUp, tea.KeyUp, 'd', 'd')
	if len(m.msgs) != 3 || m.msgs[1].Text() != "using a tool" || m.msgs[2].Text() != "reply" || m.selected != 3 {
		t.Fatalf("deleting a split tool call row should remove its results but keep the assistant text: %+v", m.msgs)
	}
}

func TestRetriedReplyStartsExpanded(t *testing.T) {
	fp := &fakeProvider{reply: chat.Response{Output: []chat.Item{{Type: "reasoning"}, chat.TextMessage(chat.Assistant, "old reply")}}}
	m := newPicked(fp, "")
	m.markdown = nil
	typeAndEnter(t, m, "question")
	press(m, tea.KeyUp, tea.KeySpace, tea.KeyEscape)
	fp.reply.Output = []chat.Item{chat.TextMessage(chat.Assistant, "replacement reply")}
	typeAndEnter(t, m, "/retry")
	if len(fp.reqs) != 2 || len(fp.reqs[1].Input) != 2 || fp.reqs[1].Input[1].Role != chat.User {
		t.Fatalf("retry should remove all items in the previous reply: %+v", fp.reqs)
	}
	if got := m.vp.GetContent(); !strings.Contains(got, "replacement reply") || strings.Contains(got, "▸") {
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
			m.msgs = []chat.Item{
				chat.TextMessage(chat.User, "question"),
				chat.TextMessage(chat.Assistant, "reply"),
				chat.TextMessage(chat.User, "follow-up"),
			}
			press(m, tea.KeyUp, tea.KeyUp, tea.KeySpace, tc.key)
			if m.edit != insertMessage || m.ta.Value() != "" || !m.ta.Focused() || len(m.msgs) != 3 {
				t.Fatal("opening a message should focus a blank editor without changing history")
			}
			m.ta.SetValue("/literal text")
			press(m, tea.KeyEnter)
			if len(m.msgs) != 4 || m.msgs[tc.idx].Role != chat.User || m.msgs[tc.idx].Text() != "/literal text" || len(fp.reqs) != 0 {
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
	m.msgs = []chat.Item{chat.TextMessage(chat.Assistant, "first\nsecond")}
	press(m, tea.KeyUp, 'c', tea.KeyUp, 'c')
	if m.edit != editNone {
		t.Fatal("navigation should reset the pending change shortcut")
	}
	press(m, 'c')
	if m.edit != editMessage || !m.ta.Focused() || m.ta.Value() != "" || m.msgs[0].Text() != "first\nsecond" {
		t.Fatal("cc should clear the editor, not the saved message")
	}
	press(m, tea.KeyEscape)
	if m.edit != editNone || m.msgs[0].Text() != "first\nsecond" {
		t.Fatal("escape should restore the original message")
	}
	press(m, tea.KeyUp, 'c', 'c', 'c', 'o', tea.KeyEnter)
	if m.msgs[0].Role != chat.Assistant || m.msgs[0].Text() != "co" {
		t.Fatalf("enter should save the replacement in the same message: %+v", m.msgs[0])
	}
}

func TestTranscriptPageKeys(t *testing.T) {
	m := newPicked(&fakeProvider{}, "")
	for i := 1; i <= 100; i++ {
		m.msgs = append(m.msgs, chat.TextMessage(chat.Assistant, fmt.Sprint(i)))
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
	m.Update(completionMsg{resp: chat.Response{Output: []chat.Item{chat.TextMessage(chat.Assistant, strings.Repeat("long reply\n", 100))}}})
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
	fp := &fakeProvider{reply: chat.Response{Output: []chat.Item{chat.TextMessage(chat.Assistant, "reply")}}}
	saved := session.State{
		Model: "m2", MinionModel: "m1", Instructions: "edited system", Draft: "next question",
		Input: []chat.Item{chat.TextMessage(chat.User, "previous question")},
	}
	m := New(Config{Provider: fp, Model: "m1", Resume: &saved}).(*model)
	_, cmd := m.Update(m.loadModels())
	if !m.picking || m.cursor != 1 {
		t.Fatal("resuming should preselect the saved main model")
	}
	press(m, tea.KeyEnter)
	if !m.pickingMinion || m.cursor != 0 {
		t.Fatal("resuming should preselect the saved minion model")
	}
	press(m, tea.KeyEnter)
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
	if req.Model != saved.Model || len(req.Input) != 4 ||
		req.Input[0].Text() != `<context type="system" from=""/>`+"\n\n"+saved.Instructions || req.Input[2].Text() != saved.Input[0].Text() || req.Input[3].Text() != saved.Draft {
		t.Fatalf("unexpected resumed request: %+v", req)
	}
}

func TestToolCallHeaderNamesTool(t *testing.T) {
	item := (chat.FunctionCall{Name: "bash"}).Item()
	if got := messageType(item); got != "tool call (bash)" {
		t.Errorf("tool call header = %q", got)
	}
}

func TestToolCallAndResultShowLastSixIDCharacters(t *testing.T) {
	const id = "tool-call-1234567890"
	m := newPicked(&fakeProvider{}, "system")
	items := []chat.Item{
		(chat.FunctionCall{CallID: id, Name: chat.BashTool}).Item(),
		chat.ToolResult(id, "ok"),
	}
	text, _ := m.renderConversation(m.developerMessages(), items, nil, 0, func(int) bool { return false })
	if strings.Count(text, "[id: 567890]") != 2 || strings.Contains(text, id) {
		t.Fatalf("tool call and result should show only the matching ID suffix: %q", text)
	}
}

func TestPromptTimingSurvivesResumeButStaysOffWire(t *testing.T) {
	fp := &fakeProvider{reply: chat.Response{Output: []chat.Item{chat.TextMessage(chat.Assistant, "reply")}}}
	m := newPicked(fp, "system")
	press(m, 'a', tea.KeyBackspace)
	if !m.draftStarted.IsZero() {
		t.Fatal("clearing the composer should reset its timer")
	}
	press(m, 'b')
	if m.draftStarted.IsZero() {
		t.Fatal("typing should start the composer timer")
	}
	m.draftStarted = m.draftStarted.Add(-time.Second)
	_, cmd := m.submit()
	run(m, cmd)
	prompt := m.msgs[0]
	if prompt.Timing.At.IsZero() || prompt.Timing.Elapsed < time.Second || !m.draftStarted.IsZero() {
		t.Fatalf("unexpected prompt timing: %v (draft start %v)", prompt.Timing, m.draftStarted)
	}
	wire, err := json.Marshal(fp.reqs[0].Input[2])
	if err != nil || string(wire) != `{"type":"message","role":"user","content":"b"}` {
		t.Fatalf("prompt on wire = %s, %v", wire, err)
	}

	dir := t.TempDir()
	id, err := session.Save(dir, "", m.Session())
	if err != nil {
		t.Fatal(err)
	}
	saved, err := session.Load(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	resumed := New(Config{Provider: fp, Resume: &saved}).(*model)
	resumed.width = 80
	for _, pair := range [][2]chat.Timing{
		{resumed.systemTiming, m.systemTiming},
		{resumed.msgs[0].Timing, prompt.Timing},
		{resumed.msgs[1].Timing, m.msgs[1].Timing},
	} {
		if !pair[0].At.Equal(pair[1].At) || pair[0].Elapsed != pair[1].Elapsed {
			t.Errorf("resumed timing = %v; want %v", pair[0], pair[1])
		}
	}
	if text, _ := resumed.transcript(); !strings.Contains(text, timingLabel(prompt.Timing)) {
		t.Errorf("resumed transcript missing timing: %q", text)
	}
}

func TestModelWaitCounter(t *testing.T) {
	fp := &fakeProvider{reply: chat.Response{Output: []chat.Item{chat.TextMessage(chat.Assistant, "reply")}}}
	m := newPicked(fp, "system")
	m.ta.SetValue("question")
	_, cmd := m.submit()
	batch, ok := cmd().(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatal("submitting should schedule a request and a wait tick")
	}
	if got := m.View().Content; !strings.Contains(got, "waiting for m1 · 0s") {
		t.Errorf("initial wait counter missing: %q", got)
	}
	m.waitStarted = time.Now().Add(-5 * time.Second)
	tick := waitTickMsg{started: m.waitStarted}
	if _, next := m.Update(tick); next == nil {
		t.Error("an active wait tick should schedule another tick")
	}
	if got := m.View().Content; !strings.Contains(got, "waiting for m1 · 5s") {
		t.Errorf("elapsed wait counter missing: %q", got)
	}
	m.Update(tea.WindowSizeMsg{Width: 18, Height: 30})
	if got := m.View().Content; !strings.Contains(got, "5s · waiting") {
		t.Errorf("counter should stay visible in a narrow terminal: %q", got)
	}
	m.Update(batch[0]())
	if _, next := m.Update(tick); next != nil || strings.Contains(m.View().Content, "waiting for m1") {
		t.Error("the counter should stop when the model replies")
	}
	m.send()
	if _, next := m.Update(tick); next != nil {
		t.Error("a stale tick should not start another timer during a later request")
	}
	m.cancel()
}

func TestBashWaitCounter(t *testing.T) {
	m := newPicked(&fakeProvider{}, "system")
	call := chat.FunctionCall{CallID: "c1", Name: chat.BashTool, Arguments: `{"command":"echo hello","intent":"edit"}`}
	_, cmd := m.Update(completionMsg{resp: chat.Response{Output: []chat.Item{call.Item()}}})
	batch, ok := cmd().(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatal("a bash call should schedule tool execution and a wait tick")
	}
	if got := m.View().Content; !strings.Contains(got, "running bash · 0s (esc to cancel)") {
		t.Errorf("initial bash counter missing: %q", got)
	}
	m.waitStarted = time.Now().Add(-5 * time.Second)
	tick := waitTickMsg{started: m.waitStarted}
	if _, next := m.Update(tick); next == nil {
		t.Error("an active bash tick should schedule another tick")
	}
	if got := m.View().Content; !strings.Contains(got, "running bash · 5s") {
		t.Errorf("elapsed bash counter missing: %q", got)
	}
	_, next := m.Update(batch[0]())
	if got := m.View().Content; strings.Contains(got, "running bash") || !strings.Contains(got, "waiting for m1 · 0s") {
		t.Errorf("bash counter should be replaced by a fresh model counter: %q", got)
	}
	if _, tickCmd := m.Update(tick); tickCmd != nil {
		t.Error("a stale bash tick should not affect the model timer")
	}
	run(m, next)
}

func TestClearStartsNewSessionAndOpensModelPicker(t *testing.T) {
	m := newPicked(&fakeProvider{}, "system")
	m.msgs = []chat.Item{chat.TextMessage(chat.User, "old conversation")}
	m.ta.SetValue("unsent draft")

	typeAndEnter(t, m, "/clear")
	if !m.picking || !m.pickingAfterClear || len(m.msgs) != 0 || m.ta.Value() != "" {
		t.Fatalf("clear state: picking=%v after clear=%v messages=%d draft=%q", m.picking, m.pickingAfterClear, len(m.msgs), m.ta.Value())
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.pickingMinion || m.modelID != "m2" {
		t.Fatalf("expected minion picker after selecting main: picking=%v model=%q", m.picking, m.modelID)
	}
	press(m, tea.KeyEnter)
	if m.picking || m.minionModelID != "m1" {
		t.Fatalf("after picking both models: picking=%v minion model=%q", m.picking, m.minionModelID)
	}
	if m.system != "system" {
		t.Fatalf("clear changed system message: %q", m.system)
	}
}

func TestToolSummaryIsAsynchronousAndDisplayOnly(t *testing.T) {
	const title = "Prints a greeting."
	call := chat.FunctionCall{CallID: "c1", Name: chat.BashTool, Arguments: `{"command":"echo hello","intent":"edit"}`}
	fp := &fakeProvider{}
	m := newPicked(fp, "sys")
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.cfg.SummarizeTool = func(got chat.FunctionCall) string {
		if got != call {
			t.Errorf("summarized %+v; want %+v", got, call)
		}
		return title
	}
	_, cmd := m.Update(completionMsg{resp: chat.Response{Output: []chat.Item{call.Item()}}})
	batch, ok := cmd().(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatal("tool execution and summarization should be scheduled independently")
	}
	if got := m.vp.GetContent(); !strings.Contains(got, "tool call (bash)") || strings.Contains(got, title) {
		t.Fatalf("expected the original title before the summary arrives: %q", got)
	}
	toolBatch, ok := batch[0]().(tea.BatchMsg)
	if !ok || len(toolBatch) != 2 {
		t.Fatal("tool execution should be scheduled with a wait tick")
	}
	result, ok := toolBatch[0]().(toolResultMsg)
	if !ok || !strings.Contains(result.output, "hello") {
		t.Fatalf("first command did not execute the tool: %+v", result)
	}
	m.msgs = append(m.msgs, chat.ToolResult(result.callID, result.output))
	m.Update(batch[1]())
	got := ansi.Strip(m.vp.GetContent())
	callRow := strings.Split(got, "\n")[m.messageLines[0]]
	if !strings.Contains(callRow, " — "+title) || strings.Contains(got, "echo hello") || strings.Count(got, title) != 1 {
		t.Fatalf("expected the summary only in the collapsed call title: %q", got)
	}
	press(m, tea.KeyUp, tea.KeyUp, tea.KeySpace)
	if got := m.vp.GetContent(); strings.Contains(got, title) || !strings.Contains(got, "echo hello") {
		t.Fatalf("expected the original arguments in the expanded call: %q", got)
	}
	run(m, m.send())
	data, err := json.Marshal(fp.reqs[0])
	if err != nil || strings.Contains(string(data), title) {
		t.Fatalf("summary leaked into provider request: %s (%v)", data, err)
	}
	state := m.Session()
	restored := New(Config{Resume: &state, SummarizeTool: m.cfg.SummarizeTool}).(*model)
	if restored.msgs[0].Summary != title || restored.summarizeTools(restored.msgs) != nil {
		t.Fatal("expected the saved summary to be restored without another request")
	}
}

func TestLSPCommandShowsLocalStatus(t *testing.T) {
	fp := &fakeProvider{}
	m := newPicked(fp, "")
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})

	typeAndEnter(t, m, "/lsp")
	if got := m.vp.GetContent(); !strings.Contains(got, "gopls not running") {
		t.Fatalf("expected unavailable status, got %q", got)
	}
	m.cfg.LSPStatus = func() string { return "LSP: gopls connected\nTracked documents: 1\nmain.go (v1)" }
	typeAndEnter(t, m, "/lsp")
	if got := m.vp.GetContent(); !strings.Contains(got, "gopls connected") || !strings.Contains(got, "main.go (v1)") {
		t.Fatalf("expected live status, got %q", got)
	}
	if len(fp.reqs) != 0 || len(m.msgs) != 0 {
		t.Fatal("/lsp should not send or append a chat message")
	}
	m.searchQuery = "lsp"
	if got := m.paletteView(); !strings.Contains(got, "/lsp") {
		t.Errorf("/lsp missing from command palette: %q", got)
	}
}
