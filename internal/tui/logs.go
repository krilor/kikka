package tui

import (
	"strings"
	"time"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

type logPane struct {
	open       bool
	generation uint64
	count      uint64
	vp         viewport.Model
}

type logTickMsg struct{ generation uint64 }

func logTick(generation uint64) tea.Cmd {
	return tea.Tick(500*time.Millisecond, func(time.Time) tea.Msg { return logTickMsg{generation} })
}

func (m *model) toggleLogs() tea.Cmd {
	b := &m.logs
	b.open = !b.open
	if !b.open {
		return nil
	}
	b.generation++
	b.count, b.vp = 0, viewport.New()
	m.refreshLogs()
	b.vp.GotoBottom()
	if m.cfg.Log != nil {
		return logTick(b.generation)
	}
	return nil
}

func (m *model) refreshLogs() {
	b := &m.logs
	follow := b.vp.AtBottom()
	b.vp.SetWidth(max(1, m.width))
	b.vp.SetHeight(max(1, m.height-2))
	if m.cfg.Log == nil {
		b.vp.SetContent("Logging is disabled.")
		return
	}
	lines, count := m.cfg.Log.Recent()
	if count == 0 {
		b.vp.SetContent("No log records yet.")
	} else if count != b.count {
		// Keep the same record in view as old records roll out of the tail.
		previousSize := min(b.count, uint64(len(lines)))
		dropped := count - b.count + previousSize - uint64(len(lines))
		top := b.vp.YOffset() - int(dropped)
		for i, line := range lines {
			lines[i] = colorLogLevel(line)
		}
		b.vp.SetContentLines(lines)
		b.vp.SetYOffset(top)
		b.count = count
	}
	if follow {
		b.vp.GotoBottom()
	}
}

func colorLogLevel(line string) string {
	// The JSON handler puts the level before the message and its attributes.
	before, rest, ok := strings.Cut(line, `,"level":"`)
	if !ok {
		return line
	}
	level, after, ok := strings.Cut(rest, `"`)
	if !ok {
		return line
	}
	var color string
	switch level {
	case "DEBUG":
		return before + `,"level":"` + dim.Render(level) + `"` + after
	case "INFO":
		color = "4" // Blue
	case "WARN":
		color = "3" // Yellow
	case "ERROR":
		color = "1" // Red
	default:
		return line
	}
	return before + `,"level":"` + lipgloss.NewStyle().Foreground(lipgloss.Color(color)).Render(level) + `"` + after
}

func (m *model) logsKey(k string) tea.Cmd {
	vp := &m.logs.vp
	switch k {
	case "esc":
		return m.toggleLogs()
	case "ctrl+c":
		return m.quit()
	case "up":
		vp.ScrollUp(1)
	case "down":
		vp.ScrollDown(1)
	case "left":
		vp.ScrollLeft(8)
	case "right":
		vp.ScrollRight(8)
	case "pgup":
		vp.PageUp()
	case "pgdown":
		vp.PageDown()
	case "home":
		vp.GotoTop()
	case "end":
		vp.GotoBottom()
	}
	return nil
}

func (m *model) logsView() string {
	clip := lipgloss.NewStyle().MaxWidth(max(1, m.width))
	header := "Logs"
	if m.cfg.Log != nil {
		header += " · " + m.cfg.Log.Level().String() + "+ · recent records"
	}
	return strings.Join([]string{
		clip.Render(bold.Render(header)), m.logs.vp.View(),
		clip.Render(dim.Render("↑/↓/←/→ scroll · pgup/pgdn page · Esc / Ctrl+L close")),
	}, "\n")
}
