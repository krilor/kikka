package tui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/krilor/kikka/internal/chat"
	"github.com/krilor/kikka/internal/minion"
)

func delegate(id, mode string) chat.Item {
	return (chat.FunctionCall{CallID: id, Name: minion.Tool,
		Arguments: `{"prompt":"check the fixture","mode":"` + mode + `"}`}).Item()
}

func reply(text string) chat.Response {
	return chat.Response{Output: []chat.Item{chat.TextMessage(chat.Assistant, text)}}
}

func TestBlockingMinionSharesSetupButNotHistory(t *testing.T) {
	m := newPicked(&fakeProvider{}, "system")
	m.minionModelID, m.cfg.Agents, m.cfg.BashEnvironment = "m2", "project instructions", "environment snapshot"
	sp := &scriptedProvider{replies: []chat.Response{
		{Output: []chat.Item{delegate("parent-call", minion.Blocking)}},
		{Output: []chat.Item{(chat.FunctionCall{CallID: "worker-call", Name: chat.BashTool, Arguments: `{"command":"printf fixture"}`}).Item()}},
		reply("fixture verified"), reply("parent done"),
	}}
	m.cfg.Provider = sp
	typeAndEnter(t, m, "parent-only message")
	if len(sp.reqs) != 4 {
		t.Fatalf("got %d requests, want parent → worker → worker → parent", len(sp.reqs))
	}
	worker := sp.reqs[1]
	if worker.Model != "m2" || worker.Instructions != "system" || len(worker.Input) != 2 ||
		worker.Input[0].Role != chat.Developer || !strings.Contains(worker.Input[0].Text(), "project instructions") ||
		worker.Input[1].Text() != "check the fixture" || len(worker.Tools) != 1 ||
		worker.Tools[0].Name != chat.BashTool || !strings.Contains(worker.Tools[0].Description, "environment snapshot") {
		t.Fatalf("wrong minion setup: %+v", worker)
	}
	if got := sp.reqs[2].Input[3]; got.CallID != "worker-call" || !strings.Contains(got.Text(), "fixture") {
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
	if len(fp.reqs) != 1 || m.busy || !strings.Contains(fp.reqs[0].Input[1].Text(), "minion-1 started") {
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
	fp := &fakeProvider{reply: reply("parent done")}
	m := newPicked(fp, "")
	call := delegate("call", "invalid")
	_, cmd := m.Update(completionMsg{resp: chat.Response{Output: []chat.Item{call}}})
	run(m, cmd)
	if len(fp.reqs) != 1 || m.busy || len(m.minions.running) != 0 {
		t.Fatal("an invalid call should return an error to the parent without spawning a worker")
	}
	got := fp.reqs[0].Input[1]
	if got.CallID != "call" || !strings.Contains(got.Text(), `unknown mode "invalid"`) {
		t.Fatalf("missing tool error: %+v", got)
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
