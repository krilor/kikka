package tui

import (
	"fmt"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/krilor/kikka/internal/chat"
	"github.com/krilor/kikka/internal/skills"
)

type skillOption struct {
	skill   skills.Skill
	enabled bool
}

func (s skillOption) checkbox() string {
	if s.enabled {
		return "[x]"
	}
	return "[ ]"
}

type skillPicker struct {
	options []skillOption
	cursor  int
	active  bool
}

func newSkillPicker(list []skills.Skill) skillPicker {
	p := skillPicker{active: len(list) > 0}
	for _, skill := range list {
		p.options = append(p.options, skillOption{skill: skill, enabled: true})
	}
	return p
}

func (p *skillPicker) key(key string, height int) tea.Cmd {
	switch key {
	case "ctrl+c", "esc", "q":
		return tea.Quit
	case "up", "k":
		p.cursor = max(p.cursor-1, 0)
	case "down", "j":
		p.cursor = min(p.cursor+1, len(p.options)-1)
	case "pgup":
		p.cursor = max(p.cursor-skillPageSize(height), 0)
	case "pgdown":
		p.cursor = min(p.cursor+skillPageSize(height), len(p.options)-1)
	case "space":
		p.options[p.cursor].enabled = !p.options[p.cursor].enabled
	case "enter":
		p.active = false
	}
	return nil
}

func skillPageSize(height int) int { return max(height-5, 1) }

func (p skillPicker) view(width, height int) string {
	var b strings.Builder
	b.WriteString(bold.Render("Select skills for this run") + "\n\n")
	rows := skillPageSize(height)
	start := max(min(p.cursor-rows/2, len(p.options)-rows), 0)
	for i := start; i < min(start+rows, len(p.options)); i++ {
		option := p.options[i]
		prefix := "  "
		if i == p.cursor {
			prefix = "> "
		}
		line := fmt.Sprintf("%s%s %s — %s", prefix, option.checkbox(), displaySkillText(option.skill.Name), displaySkillText(option.skill.Description))
		if width > 0 {
			line = ansi.Truncate(line, width, "…")
		}
		if i == p.cursor {
			line = roleStyle[chat.User].Render(line)
		}
		b.WriteString(line + "\n")
	}
	b.WriteString("\n" + dim.Render("↑/↓ move · space toggle · enter continue · esc quit"))
	return b.String()
}

func (p skillPicker) prompt() string {
	var enabled []skills.Skill
	for _, option := range p.options {
		if option.enabled {
			enabled = append(enabled, option.skill)
		}
	}
	return skills.Prompt(enabled)
}

func (m *model) listSkills() {
	if len(m.skillPicker.options) == 0 {
		m.note("No skills are available.")
		return
	}
	var b strings.Builder
	b.WriteString("Skills ([x] enabled):")
	for _, option := range m.skillPicker.options {
		skill := option.skill
		fmt.Fprintf(&b, "\n%s %q — %s\n  %q", option.checkbox(), skill.Name, displaySkillText(skill.Description), skill.Location)
	}
	m.note(b.String())
}

// Keep metadata on one line and strip terminal control sequences.
func displaySkillText(text string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, ansi.Strip(text))), " ")
}
