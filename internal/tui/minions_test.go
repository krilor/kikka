package tui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/krilor/kikka/internal/chat"
	"github.com/krilor/kikka/internal/minion"
)

func delegate(id, mode string) chat.Item {
	return (chat.FunctionCall{CallID: id, Name: minion.Tool,
		Arguments: `{"prompt":"check the fixture","mode":"` + mode + `","intent":"verification"}`}).Item()
}

func reply(text string) chat.Response {
	return chat.Response{Output: []chat.Item{chat.TextMessage(chat.Assistant, text)}}
}

func TestBlockingMinionSharesSetupButNotHistory(t *testing.T) {
	m := newPicked(&fakeProvider{}, "system")
	m.minionModelID, m.cfg.Agents, m.cfg.BashEnvironment = "m2", "project instructions", "environment snapshot"
	sp := &scriptedProvider{replies: []chat.Response{
		{Output: []chat.Item{delegate("parent-call", minion.Blocking)}},
		{Output: []chat.Item{(chat.FunctionCall{CallID: "worker-call", Name: chat.BashTool, Arguments: `{"command":"printf fixture","intent":"verification"}`}).Item()}},
		reply("fixture verified"), reply("parent done"),
	}}
	m.cfg.Provider = sp
	typeAndEnter(t, m, "parent-only message")
	if len(sp.reqs) != 4 {
		t.Fatalf("got %d requests, want parent → worker → worker → parent", len(sp.reqs))
	}
	worker := sp.reqs[1]
	if worker.Model != "m2" || len(worker.Input) != 4 ||
		worker.Input[0].Text() != `<context type="system" from=""/>`+"\n\nsystem" ||
		worker.Input[1].Role != chat.Developer || !strings.HasPrefix(worker.Input[1].Text(), `<context type="sandbox" from="prompts/sandbox.md"/>`+"\n\n") ||
		worker.Input[2].Role != chat.Developer || !strings.Contains(worker.Input[2].Text(), "project instructions") ||
		worker.Input[3].Text() != "check the fixture" || len(worker.Tools) != 1 ||
		worker.Tools[0].Name != chat.BashTool || !strings.Contains(string(worker.Tools[0].Parameters), `"required": ["command", "intent"]`) ||
		!strings.Contains(worker.Tools[0].Description, "environment snapshot") {
		t.Fatalf("wrong minion setup: %+v", worker)
	}
	if got := sp.reqs[2].Input[5]; got.CallID != "worker-call" || !strings.Contains(got.Text(), "fixture") {
		t.Fatalf("minion did not receive bash output: %+v", got)
	}
	parent := sp.reqs[3]
	if got := parent.Input[len(parent.Input)-1]; parent.Model != "m1" || got.CallID != "parent-call" || got.Text() != "fixture verified" {
		t.Fatalf("parent did not receive the blocking result: %+v", parent)
	}
}

func TestEagerMinionReportsOnNextParentRequest(t *testing.T) {
	fp := &fakeProvider{reply: reply("worker or parent reply")}
	m := newPicked(fp, "")
	_, cmd := m.Update(completionMsg{resp: chat.Response{Output: []chat.Item{delegate("call", minion.Eager)}}})
	batch := cmd().(tea.BatchMsg)
	run(m, batch[1]) // Start acknowledgment and parent continuation, before the worker finishes.
	if len(fp.reqs) != 1 || m.busy || !strings.Contains(fp.reqs[0].Input[2].Text(), "minion-1 started") {
		t.Fatal("parent should be able to finish its turn while the eager minion is still running")
	}
	if _, next := m.Update(batch[0]()); next != nil || len(fp.reqs) != 2 {
		t.Fatal("a result arriving while idle should be queued, not start a parent request")
	}
	typeAndEnter(t, m, "next question")
	if got := fp.reqs[2].Input; !strings.Contains(got[len(got)-1].Text(), "result from minion-1") {
		t.Fatalf("next parent request did not get the report: %+v", got)
	}
	typeAndEnter(t, m, "another question")
	count := 0
	for _, item := range fp.reqs[3].Input {
		count += strings.Count(item.Text(), "result from minion-1")
	}
	if count != 1 {
		t.Fatalf("report was replayed %d times in history, want once", count)
	}
}

func TestLazyWaitsForAllBackgroundMinions(t *testing.T) {
	fp := &fakeProvider{reply: reply("draft")}
	m := newPicked(fp, "")
	_, cmd := m.Update(completionMsg{resp: chat.Response{Output: []chat.Item{
		delegate("first", minion.Eager), delegate("second", minion.Lazy),
	}}})
	eager := cmd().(tea.BatchMsg)
	_, cmd = m.Update(eager[1]())
	lazy := cmd().(tea.BatchMsg)
	run(m, lazy[1])
	if !m.busy || !m.minions.joining || len(fp.reqs) != 1 || strings.Contains(m.vp.GetContent(), "draft") {
		t.Fatal("lazy mode should withhold the draft and wait after the parent runs out of tools")
	}
	if _, next := m.Update(minionResultMsg{id: "minion-2", output: "lazy report"}); next != nil || !m.minions.joining {
		t.Fatal("join must wait for the still-running eager minion")
	}
	fp.reply = reply("final")
	_, next := m.Update(minionResultMsg{id: "minion-1", output: "eager report"})
	run(m, next)
	if m.busy || m.minions.joining || len(fp.reqs) != 2 || m.msgs[len(m.msgs)-1].Text() != "final" {
		t.Fatal("join should trigger a final parent reply")
	}
	input := fp.reqs[1].Input
	if !strings.Contains(input[len(input)-2].Text(), "lazy report") || !strings.Contains(input[len(input)-1].Text(), "eager report") {
		t.Fatalf("final request missing joined results: %+v", input)
	}
}

func TestClearCancelsBackgroundMinionsAndIgnoresLateResults(t *testing.T) {
	m := newPicked(&fakeProvider{}, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.minions.running = map[string]context.CancelFunc{"minion-1": cancel}
	m.minions.next = 1
	m.minions.ready = []minionResultMsg{{id: "old result"}}
	typeAndEnter(t, m, "/clear")
	if ctx.Err() != context.Canceled || !m.picking || len(m.minions.ready) != 0 {
		t.Fatal("clear must cancel minions, drop reports, and reopen the picker")
	}
	m.Update(minionResultMsg{id: "minion-1", output: "stale report"})
	if len(m.minions.ready) != 0 || m.minions.next != 1 {
		t.Fatal("late results must not leak into the new session")
	}
}

func TestInvalidMinionArgumentsReturnToolError(t *testing.T) {
	for _, tc := range []struct{ args, want string }{
		{delegate("call", "invalid").Call().Arguments, `unknown mode "invalid"`},
		{`{"prompt":"check the fixture","mode":"blocking"}`, "missing intent"},
		{`{"prompt":"check the fixture","mode":"eager","intent":"testing"}`, `unknown intent "testing"`},
	} {
		fp := &fakeProvider{reply: reply("parent done")}
		m := newPicked(fp, "")
		call := (chat.FunctionCall{CallID: "call", Name: minion.Tool, Arguments: tc.args}).Item()
		_, cmd := m.Update(completionMsg{resp: chat.Response{Output: []chat.Item{call}}})
		run(m, cmd)
		if len(fp.reqs) != 1 || m.busy || m.minions.next != 0 {
			t.Fatalf("%s: an invalid call should return an error to the parent without spawning a worker", tc.args)
		}
		got := fp.reqs[0].Input[2]
		if got.CallID != "call" || !strings.Contains(got.Text(), tc.want) {
			t.Errorf("%s: missing tool error containing %q: %+v", tc.args, tc.want, got)
		}
	}
}

func TestMinionBashRequiresIntent(t *testing.T) {
	m := newPicked(&fakeProvider{}, "system")
	sp := &scriptedProvider{replies: []chat.Response{
		{Output: []chat.Item{delegate("parent-call", minion.Blocking)}},
		{Output: []chat.Item{(chat.FunctionCall{CallID: "worker-call", Name: chat.BashTool, Arguments: `{"command":"printf fixture"}`}).Item()}},
		reply("worker done"), reply("parent done"),
	}}
	m.cfg.Provider = sp
	typeAndEnter(t, m, "check the fixture")
	if len(sp.reqs) != 4 {
		t.Fatalf("got %d requests, want parent → worker → worker → parent", len(sp.reqs))
	}
	got := sp.reqs[2].Input[len(sp.reqs[2].Input)-1]
	if got.CallID != "worker-call" || !strings.HasPrefix(got.Text(), "error: missing intent") {
		t.Errorf("expected worker bash call to be rejected: %+v", got)
	}
	if content, _ := m.transcript(); !strings.Contains(content, "tool call (minion) [verification]") || !strings.Contains(content, "[blocking]") {
		t.Errorf("minion intent missing from transcript: %s", content)
	}
}

func TestEscapeCancelsLazyJoinWithoutSending(t *testing.T) {
	fp := &fakeProvider{}
	m := newPicked(fp, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.minions.running = map[string]context.CancelFunc{"minion-1": cancel}
	m.minions.lazy = true
	m.joinMinions()
	press(m, tea.KeyEscape)
	if ctx.Err() != context.Canceled || m.busy || m.minions.lazy || m.minions.joining {
		t.Fatal("Esc should cancel both the join and the worker")
	}
	if _, cmd := m.Update(minionResultMsg{id: "minion-1", output: "cancelled"}); cmd != nil {
		t.Fatal("a cancelled join must not send a new request")
	}
}

func TestBrowseBlockingMinionWhileParentIsBusy(t *testing.T) {
	m := newPicked(&fakeProvider{}, "shared instructions")
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 30})
	m.minionModelID = "m2"
	sp := &scriptedProvider{replies: []chat.Response{
		{Output: []chat.Item{(chat.FunctionCall{CallID: "worker-call", Name: chat.BashTool, Arguments: `{"command":"printf worker-output","intent":"verification"}`}).Item()}},
		reply("worker done"), reply("parent done"),
	}}
	sp.replies[0].Usage = chat.Usage{InputTokens: 100, OutputTokens: 10, CostCents: 0.25, CostReported: true}
	sp.replies[1].Usage = chat.Usage{InputTokens: 200, OutputTokens: 20, CostCents: 0.50, CostReported: true}
	sp.replies[2].Usage = chat.Usage{InputTokens: 500, OutputTokens: 50, CostCents: 1, CostReported: true}
	m.cfg.Provider = sp
	m.ta.SetValue("unsent parent draft")
	m.msgs = []chat.Item{chat.TextMessage(chat.User, "parent-only message")}
	_, cmd := m.Update(completionMsg{resp: chat.Response{Output: []chat.Item{delegate("parent-call", minion.Blocking)}}})
	batch := cmd().(tea.BatchMsg)

	toggle := tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl}
	m.Update(toggle)
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "└─ minion-1") || !strings.Contains(got, "running · verification") || !strings.Contains(got, "blocking") || !strings.Contains(got, "busy · verification") {
		t.Fatalf("missing running minion in picker: %s", got)
	}
	press(m, tea.KeyEnter)
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "check the fixture") || strings.Contains(got, "parent-only message") {
		t.Fatalf("expected isolated worker transcript, got: %s", got)
	}
	press(m, tea.KeyEscape, tea.KeyEscape)
	if (m.sidebar.focused || m.minionPane.active != nil) || !m.busy || m.ta.Value() != "unsent parent draft" {
		t.Fatal("leaving the viewer must preserve the parent draft and active work")
	}
	m.Update(toggle)
	press(m, tea.KeyEnter)

	result := batch[0]()
	// Process transcript progress before the final result reaches the parent.
	_, watch := m.Update(batch[2]())
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "worker-output") || !strings.Contains(got, "worker done") ||
		!strings.Contains(got, "tokens 300(0%)/30 · 0.75¢") || !strings.Contains(got, "200(0%)/20 · 0.50¢") {
		t.Fatalf("worker's tool output or reply missing: %s", got)
	}
	if _, next := m.Update(watch()); next != nil {
		t.Fatal("finished worker should close its progress watcher")
	}
	_, next := m.Update(result)
	run(m, next)
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "completed") || strings.Contains(got, "parent done") {
		t.Fatalf("expected completed minion view, got: %s", got)
	}
	m.Update(toggle)
	if (m.sidebar.focused || m.minionPane.active != nil) || m.ta.Value() != "unsent parent draft" || m.msgs[len(m.msgs)-1].Text() != "parent done" {
		t.Fatal("parent should finish in the background without losing its draft")
	}
	if got := ansi.Strip(m.mainView()); !strings.Contains(got, "tokens 800(0%)/80 · 1.75¢") {
		t.Fatalf("parent counter missing minion usage: %s", got)
	}
	if got := m.Session(); len(got.Input) != 4 || got.Input[2].Text() != "worker done" {
		t.Fatalf("saved parent history should include the report, not the minion transcript: %+v", got.Input)
	}
}

func TestBrowseCompletedBackgroundMinionAndClear(t *testing.T) {
	m := newPicked(&fakeProvider{reply: reply("eager reply")}, "")
	_, cmd := m.Update(completionMsg{resp: chat.Response{Output: []chat.Item{delegate("call", minion.Eager)}}})
	batch := cmd().(tea.BatchMsg)
	run(m, batch[1])
	m.Update(batch[0]())
	typeAndEnter(t, m, "/minions")
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "└─ minion-1") || !strings.Contains(got, "completed · verification") || !strings.Contains(got, "eager") {
		t.Fatalf("missing completed session: %s", got)
	}
	press(m, tea.KeyEnter)
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "eager reply") {
		t.Fatalf("missing completed transcript: %s", got)
	}
	press(m, tea.KeyEscape, tea.KeyEscape)
	typeAndEnter(t, m, "/clear")
	press(m, tea.KeyEnter, tea.KeyEnter)
	typeAndEnter(t, m, "/minions")
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "Main session") || strings.Contains(got, "minion-1") {
		t.Fatalf("previous conversation's minion sessions should be cleared: %s", got)
	}
}
