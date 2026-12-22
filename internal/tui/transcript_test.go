package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/krilor/kikka/internal/chat"
)

func TestMessageMetadataColumns(t *testing.T) {
	m := newPicked(&fakeProvider{}, "system")
	call := chat.FunctionCall{CallID: "prefix-你好1234", Name: chat.BashTool, Arguments: `{"intent":"verification"}`}
	items := []chat.Item{
		call.Item(),
		chat.ToolResult(call.CallID, "hidden output"),
		{Type: "reasoning"},
		chat.TextMessage(chat.Assistant, "expanded answer"),
		chat.TextMessage(chat.User, "user text"),
	}
	at := time.Date(2026, 1, 1, 10, 0, 0, 0, time.Local)
	m.systemTiming = chat.Timing{At: at.Add(-time.Second), Elapsed: time.Second}
	items[0].Usage = chat.Usage{InputTokens: 17410, OutputTokens: 30}
	items[0].Timing = chat.Timing{At: at, Elapsed: 1953 * time.Millisecond}
	items[0].Summary = strings.Repeat("summary words ", 12) + "summary end"
	items[1].Timing = chat.Timing{At: at.Add(time.Second), Elapsed: 75 * time.Millisecond}
	items[2].Usage = chat.Usage{InputTokens: 10, OutputTokens: 1}
	items[3].Timing = chat.Timing{At: at.Add(2 * time.Second), Elapsed: 225 * time.Millisecond}
	items[3].Usage = chat.Usage{InputTokens: 312, OutputTokens: 8}
	items[4].Timing = chat.Timing{At: at.Add(3 * time.Second), Elapsed: 0}
	m.msgs = items
	m.selected = 2

	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	text, lines := m.transcript()
	rows := strings.Split(ansi.Strip(text), "\n")
	column := func(row, field string) int {
		t.Helper()
		pos := strings.Index(row, field)
		if pos < 0 {
			t.Fatalf("missing %q in %q", field, row)
		}
		return lipgloss.Width(row[:pos])
	}
	first := rows[lines[0]]
	fields := []string{"▸", "10:00:00", "1.953s", "17.41k(0%)/30"}
	var columns []int
	for _, field := range fields {
		col := column(first, field)
		if len(columns) != 0 && col <= columns[len(columns)-1] {
			t.Fatalf("metadata is out of order in %q", first)
		}
		columns = append(columns, col)
	}
	for _, tt := range []struct {
		row    string
		fields [4]string
	}{
		{rows[lines[1]], [4]string{"▸", "10:00:01", "75ms", ""}},
		{rows[lines[2]], [4]string{"▸", "", "", "10(0%)/1"}},
		{rows[lines[3]], [4]string{"▾", "10:00:02", "225ms", "312(0%)/8"}},
		{rows[lines[4]], [4]string{"", "10:00:03", "0s", ""}},
		{rows[0], [4]string{"", "09:59:59", "1s", ""}},
	} {
		for i, field := range tt.fields {
			if field != "" {
				if got := column(tt.row, field); got != columns[i] {
					t.Errorf("%q is at column %d, want %d in %q", field, got, columns[i], tt.row)
				}
			}
		}
	}
	if strings.Contains(text, "collapsed") || strings.ContainsAny(rows[lines[4]], "▸▾") ||
		!strings.HasPrefix(rows[lines[1]], "> [2] tool result [id: 你好1234]") ||
		!strings.Contains(strings.Join(rows[lines[0]:lines[1]], "\n"), "summary end") ||
		!strings.Contains(rows[lines[3]+1], "expanded answer") {
		t.Fatalf("incorrect arrows, selection, summary or expanded message:\n%s", ansi.Strip(text))
	}

	m.Update(tea.WindowSizeMsg{Width: 48, Height: 30})
	text, lines = m.transcript()
	rows = strings.Split(ansi.Strip(text), "\n")
	if got := rows[lines[2]]; !strings.HasPrefix(got, "  [3] reasoning ▸  10(0%)/1") {
		t.Errorf("expected compact metadata in narrow pane, got %q", got)
	}
	if got := strings.Join(strings.Fields(strings.Join(rows[lines[0]:lines[1]], " ")), " "); !strings.Contains(got, "▸ 10:00:00 · 1.953s 17.41k(0%)/30") || !strings.Contains(got, "summary end") {
		t.Errorf("wrapping hid or reordered metadata or summary: %q", got)
	}
}
