package tui

import (
	"log/slog"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/krilor/kikka/internal/calllog"
)

func TestLogPaneTogglesOverModelPickerAndShowsNewRecords(t *testing.T) {
	log, err := calllog.Open(t.TempDir(), slog.LevelInfo)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := log.Close(); err != nil {
			t.Error(err)
		}
	})
	m := New(Config{Log: log, PrekConfig: ".pre-commit-config.yaml"}).(*model)
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 20})
	ctrlL := tea.KeyPressMsg{Code: 'l', Mod: tea.ModCtrl}
	m.Update(ctrlL)
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "INFO+") || !strings.Contains(got, "Added final-review developer prompt") {
		t.Fatalf("log pane missing startup info: %s", got)
	}
	log.Slog().Debug("hidden api trace")
	log.Slog().Warn("new warning")
	log.Slog().Error("new error")
	m.Update(logTickMsg{generation: m.logs.generation})
	got := ansi.Strip(m.View().Content)
	if !strings.Contains(got, "new warning") || !strings.Contains(got, "new error") || strings.Contains(got, "hidden api trace") {
		t.Fatalf("unexpected log pane content: %s", got)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.logs.open || !m.picking || !strings.Contains(m.View().Content, "Select the main model") {
		t.Fatal("closing logs should return to the model picker")
	}
	m.Update(ctrlL)
	m.Update(ctrlL)
	if m.logs.open {
		t.Fatal("Ctrl+L should also close the log pane")
	}
}

func TestColorLogLevel(t *testing.T) {
	for level, color := range map[string]string{"INFO": "34", "WARN": "33", "ERROR": "31"} {
		line := `{"time":"timestamp","level":"` + level + `","msg":"test"}`
		got := colorLogLevel(line)
		if ansi.Strip(got) != line || !strings.Contains(got, "\x1b["+color+"m"+level) {
			t.Errorf("unexpected %s styling: %q", level, got)
		}
	}
}
