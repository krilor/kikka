package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/krilor/kikka/internal/chat"
	"github.com/krilor/kikka/internal/minion"
)

func TestSessionSidebarNewestFirstAndSelectionStaysOnSession(t *testing.T) {
	m := newPicked(&fakeProvider{reply: reply("parent response")}, "system")
	start := func(id string, intent chat.Intent) {
		t.Helper()
		call := delegate(id, minion.Eager).Call()
		call.Arguments = strings.Replace(call.Arguments, "verification", string(intent), 1)
		_, cmd := m.Update(completionMsg{resp: chat.Response{Output: []chat.Item{call.Item()}}})
		run(m, cmd().(tea.BatchMsg)[1])
	}
	defer m.cancelMinions()
	start("first", chat.Discovery)
	m.Update(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
	start("second", chat.Execution)

	got := ansi.Strip(m.View().Content)
	root, newer, older := strings.Index(got, "Main session"), strings.Index(got, "├─ minion-2"), strings.Index(got, "> └─ minion-1")
	if root < 0 || newer <= root || older <= newer || !strings.Contains(got, "running · execution") || !strings.Contains(got, "running · discovery") {
		t.Fatalf("expected root followed by newest-first children, with the original child selected:\n%s", got)
	}
	if !strings.Contains(got, "parent response") || lipgloss.Width(got) != 80 || lipgloss.Height(got) != 30 {
		t.Fatalf("sidebar and parent transcript must share the terminal: %dx%d", lipgloss.Width(got), lipgloss.Height(got))
	}
	press(m, tea.KeyUp, tea.KeyEnter)
	if m.minionPane.active == nil || m.minionPane.active.id != "minion-2" {
		t.Fatal("Enter should open the selected child")
	}
	press(m, tea.KeyEscape, tea.KeyUp, tea.KeyEnter)
	if m.minionPane.active != nil || m.sidebar.focused {
		t.Fatal("Enter on the root should return to the parent")
	}
}

func TestSessionSidebarOnNarrowTerminal(t *testing.T) {
	m := newPicked(&fakeProvider{}, "")
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 20})
	if strings.Contains(m.View().Content, "Main session") || m.vp.Width() != 40 {
		t.Fatal("unfocused transcript should use the full width")
	}
	m.Update(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
	if got := m.View().Content; !strings.Contains(got, "Main session") || strings.Contains(got, "│") {
		t.Fatalf("focused tree should open full-screen: %s", got)
	}
	press(m, tea.KeyEscape)
	if m.sidebar.focused || strings.Contains(m.View().Content, "Main session") {
		t.Fatal("Escape should restore the transcript")
	}
}

func TestSidebarCanRenderAdditionalSections(t *testing.T) {
	s := sidebar{focused: true, selected: mainSessionKey}
	sections := []sidebarSection{
		{title: "Sessions", rows: []sidebarRow{{key: mainSessionKey, label: "Main session"}}},
		{title: "Workspace", rows: []sidebarRow{{label: "Current directory"}, {key: "log", label: "Log file"}}},
	}
	s.move(sections, 1)
	if got := ansi.Strip(s.view(sections, mainSessionKey, 30, 10)); s.selected != "log" || !strings.Contains(got, "> Log file") || !strings.Contains(got, "Workspace") {
		t.Fatalf("expected navigation across sections to skip informational rows: %s", got)
	}
}
