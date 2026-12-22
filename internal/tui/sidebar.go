package tui

import (
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
)

const (
	sidebarWidth    = 30
	sidebarMinWidth = 80
)

// A sidebar section can mix selectable rows (keyed) with informational rows.
// Session state and navigation actions are owned by the caller, not the renderer.
type sidebarSection struct {
	title string
	rows  []sidebarRow
}

type sidebarRow struct {
	key, label, detail, prefix string
}

type sidebar struct {
	focused  bool
	selected string
}

func (s *sidebar) move(sections []sidebarSection, delta int) {
	var keys []string
	for _, section := range sections {
		for _, row := range section.rows {
			if row.key != "" {
				keys = append(keys, row.key)
			}
		}
	}
	if len(keys) > 0 {
		i := slices.Index(keys, s.selected)
		s.selected = keys[max(0, min(i+delta, len(keys)-1))]
	}
}

func (s sidebar) view(sections []sidebarSection, active string, width, height int) string {
	header := "Sidebar · Ctrl+G focus"
	if s.focused {
		header = "↑/↓ move · Enter open · Esc"
	}
	lines := []string{bold.Render(header)}
	var body []string
	first, end := 0, 0
	for _, section := range sections {
		body = append(body, bold.Render(section.title))
		for _, row := range section.rows {
			marker := "  "
			focused := s.focused && row.key != "" && row.key == s.selected
			current := row.key != "" && row.key == active
			if focused {
				marker = "> "
			} else if current {
				marker = "● "
			}
			start := len(body)
			label := marker + row.prefix + row.label
			if focused {
				label = bold.Render(label)
			} else if current {
				label = bold.Render(label)
			}
			body = append(body, label)
			if row.detail != "" {
				indent := 2 + lipgloss.Width(row.prefix)
				for _, line := range strings.Split(lipgloss.Wrap(row.detail, max(width-indent, 1), ""), "\n") {
					body = append(body, dim.Render(strings.Repeat(" ", indent)+line))
				}
			}
			if focused || (!s.focused && current) {
				first, end = start, len(body)
			}
		}
	}
	visible := max(height-len(lines), 1)
	offset := min(first, max(0, end-visible))
	lines = append(lines, body[offset:min(offset+visible, len(body))]...)
	return lipgloss.NewStyle().Width(width).MaxWidth(width).Height(height).MaxHeight(height).Render(strings.Join(lines, "\n"))
}

func (m *model) paneWidth() int {
	if m.width >= sidebarMinWidth {
		return m.width - sidebarWidth - 1 // The separator takes one column.
	}
	return m.width
}
