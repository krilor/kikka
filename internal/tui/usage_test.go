package tui

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/krilor/kikka/internal/chat"
	"github.com/krilor/kikka/internal/session"
)

func TestResponseUsageVisibleOnCollapsedRowsAndInSessionTotal(t *testing.T) {
	first := chat.Usage{InputTokens: 1450, OutputTokens: 145, InputTokensDetails: chat.InputTokenDetails{CachedTokens: 1131}, CostCents: 0.12, CostReported: true}
	second := chat.Usage{InputTokens: 550, OutputTokens: 5, CostCents: 0.38, CostReported: true}
	m := newPicked(&fakeProvider{}, "system")
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	call := (chat.FunctionCall{CallID: "c1", Name: chat.BashTool}).Item()
	call.Status = "incomplete" // No tool execution for this fixture.
	m.Update(completionMsg{resp: chat.Response{Usage: first, Output: []chat.Item{
		{Type: "reasoning"}, chat.TextMessage(chat.Assistant, "answer"), call,
	}}})
	m.Update(completionMsg{resp: chat.Response{Usage: second, Status: "incomplete", Output: []chat.Item{{Type: "reasoning"}, call}}})
	m.toggled[1] = true // Collapse the assistant reply; tool calls start collapsed.
	text, _ := m.transcript()
	text = ansi.Strip(text)
	rows := strings.Split(text, "\n")
	for i, row := range rows {
		rows[i] = strings.Join(strings.Fields(row), " ")
	}
	compact := strings.Join(rows, "\n")
	for _, want := range []string{"assistant ▸ 1.45k(78%)/145 · 0.12¢", "tool call (bash) [id: c1] ▸ 550(0%)/5 · 0.38¢"} {
		if strings.Count(compact, want) != 1 {
			t.Errorf("expected one collapsed row with %q in %s", want, text)
		}
	}
	if strings.Count(text, "1.45k(78%)/145") != 1 || strings.Count(text, "550(0%)/5") != 1 {
		t.Errorf("usage repeated across response rows: %s", text)
	}
	if header := ansi.Strip(strings.SplitN(m.mainView(), "\n", 2)[0]); !strings.Contains(header, "tokens 2k(57%)/150 · 0.50¢") {
		t.Errorf("session total missing from header: %s", header)
	}
	wire, err := json.Marshal(m.request(m.modelID, slices.Clone(m.msgs), nil))
	if err != nil || strings.Contains(string(wire), "usage") || strings.Contains(string(wire), "cached_tokens") || strings.Contains(string(wire), "cost_cents") {
		t.Fatalf("display usage leaked into request: %s (%v)", wire, err)
	}

	m.removeMessages(3, 5)
	dir := t.TempDir()
	id, err := session.Save(dir, "", m.Session())
	if err != nil {
		t.Fatal(err)
	}
	state, err := session.Load(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	resumed := New(Config{Resume: &state}).(*model)
	if got := formatUsage(resumed.sessionUsage()); got != "2k(57%)/150 · 0.50¢" || resumed.msgs[1].Usage != first {
		t.Fatalf("resume lost usage: total %s, row %+v", got, resumed.msgs[1].Usage)
	}
	typeAndEnter(t, resumed, "/clear")
	if got := formatUsage(resumed.sessionUsage()); got != "0(0%)/0" {
		t.Fatalf("clear left usage: %s", got)
	}
}

func TestFormatUsageDistinguishesUnreportedFreeAndSmallCosts(t *testing.T) {
	for _, tc := range []struct {
		usage chat.Usage
		want  string
	}{
		{chat.Usage{InputTokens: 10}, "10(0%)/0"},
		{chat.Usage{InputTokens: 10, CostReported: true}, "10(0%)/0 · 0.00¢"},
		{chat.Usage{InputTokens: 10, CostCents: 0.004, CostReported: true}, "10(0%)/0 · <0.01¢"},
	} {
		if got := formatUsage(tc.usage); got != tc.want {
			t.Errorf("formatUsage(%+v) = %q; want %q", tc.usage, got, tc.want)
		}
	}
}
