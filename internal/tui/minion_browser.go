package tui

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/krilor/kikka/internal/chat"
)

const mainSessionKey = "main"

type minionSession struct {
	id, mode, model, system, callID string
	systemTiming                    chat.Timing
	intent                          chat.Intent
	status, failure                 string // TUI-owned.

	mu      sync.Mutex
	items   []chat.Item
	usage   chat.Usage
	changed chan struct{} // Coalesces updates without blocking the worker.
}

func (s *minionSession) appendItems(items []chat.Item, usage chat.Usage) {
	if len(items) == 0 && usage == (chat.Usage{}) {
		return
	}
	s.mu.Lock()
	s.items = append(s.items, items...)
	s.usage.Add(usage)
	s.mu.Unlock()
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

func (s *minionSession) tokenUsage() chat.Usage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.usage
}

type minionProgressMsg struct {
	worker *minionSession
	closed bool
}

func watchMinion(worker *minionSession) tea.Cmd {
	return func() tea.Msg {
		_, ok := <-worker.changed
		return minionProgressMsg{worker: worker, closed: !ok}
	}
}

type minionPane struct {
	active *minionSession
	vp     viewport.Model
}

func (m *model) sidebarSections() []sidebarSection {
	status := "idle"
	switch {
	case m.busy:
		status = "busy"
	case len(chat.Pending(m.msgs)) > 0:
		status = "pending"
	}
	rows := []sidebarRow{{key: mainSessionKey, label: "Main session", detail: sessionDetail(status, m.activeIntent)}}
	for i, worker := range m.minions.sessions {
		branch := "├─ "
		if i == len(m.minions.sessions)-1 {
			branch = "└─ "
		}
		rows = append(rows, sidebarRow{
			key: worker.id, label: worker.id, prefix: branch, detail: minionSessionDetail(worker),
		})
	}
	return []sidebarSection{{title: "Sessions · status / intent / mode", rows: rows}}
}

func minionSessionDetail(worker *minionSession) string {
	return sessionDetail(worker.status, worker.intent) + " · " + worker.mode
}

func sessionDetail(status string, intent chat.Intent) string {
	if intent == "" {
		return status + " · no intent"
	}
	return status + " · " + string(intent)
}

func (m *model) focusSidebar() {
	m.sidebar.focused = true
	m.sidebar.selected = mainSessionKey
	if m.minionPane.active != nil {
		m.sidebar.selected = m.minionPane.active.id
	} else if len(m.minions.sessions) != 0 {
		m.sidebar.selected = m.minions.sessions[0].id
	}
}

func (m *model) openMainSession() {
	m.sidebar.focused = false
	m.minionPane = minionPane{}
}

func (m *model) sidebarKey(k string) tea.Cmd {
	switch k {
	case "ctrl+c":
		return m.quit()
	case "esc", "ctrl+g":
		m.openMainSession()
	case "up":
		m.sidebar.move(m.sidebarSections(), -1)
	case "down":
		m.sidebar.move(m.sidebarSections(), 1)
	case "enter":
		if m.sidebar.selected == mainSessionKey {
			m.openMainSession()
			break
		}
		for _, worker := range m.minions.sessions {
			if worker.id == m.sidebar.selected {
				m.sidebar.focused = false
				if m.minionPane.active != worker {
					m.minionPane = minionPane{active: worker, vp: viewport.New()}
					m.refreshMinionTranscript()
				}
				break
			}
		}
	}
	return nil
}

func (m *model) minionKey(k string) tea.Cmd {
	vp := &m.minionPane.vp
	top := vp.YOffset()
	switch k {
	case "ctrl+c":
		return m.quit()
	case "ctrl+g":
		m.openMainSession()
	case "esc":
		m.focusSidebar()
	case "up":
		vp.SetYOffset(top - 1)
	case "down":
		vp.SetYOffset(top + 1)
	case "pgup":
		vp.SetYOffset(top - vp.Height())
	case "pgdown":
		vp.SetYOffset(top + vp.Height())
	case "home":
		vp.GotoTop()
	case "end":
		vp.GotoBottom()
	}
	return nil
}

func (m *model) refreshMinionTranscript() {
	b := &m.minionPane
	s := b.active
	s.mu.Lock()
	items := slices.Clone(s.items)
	s.mu.Unlock()
	var notes []string
	if s.failure != "" {
		notes = []string{errStyle.Render(s.failure)}
	}
	follow := b.vp.AtBottom()
	b.vp.SetWidth(m.paneWidth())
	b.vp.SetHeight(max(m.height-2, 1))
	text, _ := m.renderConversation(m.developerMessagesFor(s.system, s.systemTiming), items, notes, 0, func(int) bool { return true })
	b.vp.SetContent(text)
	if follow {
		b.vp.GotoBottom()
	}
}

func (m *model) minionView() string {
	b := &m.minionPane
	s := b.active
	clip := lipgloss.NewStyle().MaxWidth(m.paneWidth())
	header := fmt.Sprintf("%s · tokens %s · %s · %s · %s · read-only", s.id, formatUsage(s.tokenUsage()), s.mode, sessionDetail(s.status, s.intent), s.model)
	return strings.Join([]string{
		clip.Render(bold.Render(header)), b.vp.View(),
		clip.Render(dim.Render("↑/↓ scroll · pgup/pgdn page · Esc tree · Ctrl+G parent")),
	}, "\n")
}
