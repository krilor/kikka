package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/krilor/kikka/internal/chat"
)

func TestPriceColorScaleFollowsDataRange(t *testing.T) {
	m := New(Config{Provider: &fakeProvider{}, Model: "cheap"}).(*model)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	m.Update(modelsMsg{models: []chat.Model{
		{ID: "cheap", Selectable: true, Cost: &chat.ModelCost{Input: "$0.10", Output: "$1.00", CacheWrite: "Not applicable", CacheRead: "$0.01"}},
		{ID: "mid", Selectable: true, Cost: &chat.ModelCost{Input: "$1.00", Output: "$10.00", CacheWrite: "$1.25", CacheRead: "$0.10"}},
		{ID: "expensive", Selectable: true, Cost: &chat.ModelCost{Input: "$10.00", Output: "$100.00", CacheWrite: "$12.50", CacheRead: "$1.00"}},
	}})

	green := lipgloss.NewStyle().Foreground(lipgloss.Color(priceColorHex(0)))
	yellow := lipgloss.NewStyle().Foreground(lipgloss.Color(priceColorHex(0.5)))
	red := lipgloss.NewStyle().Foreground(lipgloss.Color(priceColorHex(1)))

	cheapRow := m.modelRow(0)
	midRow := m.modelRow(1)
	expRow := m.modelRow(2)

	if !strings.Contains(cheapRow, green.Render(" $0.10")) {
		t.Errorf("expected cheapest input price to be green, got %q", cheapRow)
	}
	if !strings.Contains(midRow, yellow.Render(" $1.00")) {
		t.Errorf("expected geometric-midpoint input price to be yellow, got %q", midRow)
	}
	if !strings.Contains(expRow, red.Render("$10.00")) {
		t.Errorf("expected most expensive input price to be red, got %q", expRow)
	}
	// Missing / not-applicable prices stay dimmed rather than colored on the scale.
	if !strings.Contains(cheapRow, dim.Render("          —")) {
		t.Errorf("expected missing cache write price to be dimmed, got %q", cheapRow)
	}
}

func TestPriceColorScaleEdgeCases(t *testing.T) {
	// Identical prices collapse to the green end of the scale.
	if got := pricePosition(2.0, priceRange{min: 2.0, max: 2.0, ok: true}); got != 0 {
		t.Errorf("equal min/max position = %v, want 0", got)
	}
	// Zero minimum falls back to linear scaling.
	if got := pricePosition(5.0, priceRange{min: 0, max: 10.0, ok: true}); got != 0.5 {
		t.Errorf("zero-min midpoint position = %v, want 0.5", got)
	}
	// Unselectable models keep dimmed prices and preserve alignment.
	m := New(Config{Provider: &fakeProvider{}, Model: "a"}).(*model)
	m.Update(modelsMsg{models: []chat.Model{
		{ID: "a", Selectable: true, Cost: &chat.ModelCost{Input: "$1.00", Output: "$5.00"}},
		{ID: "b", Selectable: false, Cost: &chat.ModelCost{Input: "$10.00", Output: "$50.00"}},
	}})
	unselectableRow := m.modelRow(1)
	if !strings.Contains(unselectableRow, dim.Render("$10.00")) {
		t.Errorf("expected unselectable model price to be dimmed, got %q", unselectableRow)
	}
	rowA, rowB := ansi.Strip(m.modelRow(0)), ansi.Strip(unselectableRow)
	if strings.Index(rowA, "$1.00")+len("$1.00") != strings.Index(rowB, "$10.00")+len("$10.00") {
		t.Errorf("prices not aligned:\n%s\n%s", rowA, rowB)
	}
}
