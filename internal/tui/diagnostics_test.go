package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/krilor/kikka/internal/chat"
)

func TestDiagnosticsRequiresConfirmation(t *testing.T) {
	const report = "main.go:2:1: error: undefined: missing"
	for _, key := range []rune{'y', 'n', tea.KeyEscape, tea.KeyEnter} {
		t.Run((tea.KeyPressMsg{Code: key}).String(), func(t *testing.T) {
			fp := &fakeProvider{reply: chat.Response{Output: []chat.Item{chat.TextMessage(chat.Assistant, "reviewed")}}}
			m := newPicked(fp, "")
			m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
			current := report
			m.cfg.Diagnostics = func() string { return current }
			typeAndEnter(t, m, "/diagnostics")
			if view := m.View().Content; !strings.Contains(view, report) || !strings.Contains(view, "Send diagnostics to the model? [y/N]") {
				t.Fatalf("expected preview and confirmation, got %q", view)
			}
			if len(fp.reqs) != 0 || len(m.msgs) != 0 {
				t.Fatal("preview must stay local before confirmation")
			}
			current = "new report received after preview"
			_, cmd := m.Update(tea.KeyPressMsg{Code: key})
			run(m, cmd)
			if m.diagnosticsToSend != "" {
				t.Fatal("confirmation should have closed")
			}
			if key != 'y' {
				if len(fp.reqs) != 0 || len(m.msgs) != 0 || !strings.Contains(m.vp.GetContent(), "Diagnostics not sent.") {
					t.Fatal("declined preview must stay local")
				}
				return
			}
			if len(fp.reqs) != 1 {
				t.Fatalf("expected one request after confirming, got %d", len(fp.reqs))
			}
			input := fp.reqs[0].Input
			last := input[len(input)-1]
			if last.Role != chat.User || !strings.HasSuffix(last.Text(), report) || strings.Contains(last.Text(), current) {
				t.Fatalf("expected the preview as a user message, got %+v", last)
			}
		})
	}
}

func TestDiagnosticsWithoutFindings(t *testing.T) {
	fp := &fakeProvider{}
	m := newPicked(fp, "")
	typeAndEnter(t, m, "/diagnostics")
	if got := m.vp.GetContent(); !strings.Contains(got, "Diagnostics unavailable") {
		t.Fatalf("expected unavailable status, got %q", got)
	}
	m.cfg.Diagnostics = func() string { return "" }
	typeAndEnter(t, m, "/diagnostics")
	if got := m.vp.GetContent(); !strings.Contains(got, "No current diagnostic findings") {
		t.Fatalf("expected empty status, got %q", got)
	}
	if m.diagnosticsToSend != "" || len(fp.reqs) != 0 {
		t.Fatal("empty reports should not prompt or send")
	}
}
