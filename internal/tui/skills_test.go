package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/krilor/kikka/internal/chat"
	"github.com/krilor/kikka/internal/minion"
	"github.com/krilor/kikka/internal/session"
	"github.com/krilor/kikka/internal/skills"
)

const skillBody = "Specialized instructions for the fixture."

func fixtureCatalog(t *testing.T) (skills.Catalog, string) {
	t.Helper()
	project := t.TempDir()
	path := filepath.Join(project, ".agents", "skills", "fixture", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("---\nname: fixture\ndescription: Check the fixture.\n---\n"+skillBody+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(project, ".agents", "skills", "optional", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(other), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("---\nname: optional\ndescription: Optional instructions.\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	catalog, warnings := skills.Discover(project, "")
	if len(warnings) != 0 {
		t.Fatal(warnings)
	}
	return catalog, path
}

func TestSkillCatalogSharedWithMinionsAndLoadableViaBash(t *testing.T) {
	catalog, path := fixtureCatalog(t)
	args, _ := json.Marshal(map[string]string{
		"command": "cat -- '" + strings.ReplaceAll(path, "'", "'\"'\"'") + "'", "intent": "discovery",
	})
	read := chat.FunctionCall{CallID: "read-skill", Name: chat.BashTool, Arguments: string(args)}
	sp := &scriptedProvider{replies: []chat.Response{
		{Output: []chat.Item{delegate("worker", minion.Blocking)}},
		{Output: []chat.Item{read.Item()}},
		reply("fixture verified"), reply("parent done"),
	}}
	m := New(Config{Provider: sp, Model: "m1", System: "system", Skills: catalog}).(*model)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(m.loadModels())
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "[x] fixture") || !strings.Contains(got, "[x] optional") {
		t.Fatalf("skills must start selected: %q", got)
	}
	press(m, tea.KeyDown, tea.KeySpace)
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "[ ] optional") {
		t.Fatalf("skill was not unchecked: %q", got)
	}
	press(m, tea.KeyEnter)
	if got := m.View().Content; !strings.Contains(got, "Select the main model") || !m.picking || m.pickingMinion {
		t.Fatalf("confirming skills should show the main model picker: %q", got)
	}
	press(m, tea.KeyEnter, tea.KeyEnter)
	if m.picking || len(sp.reqs) != 0 {
		t.Fatal("startup should not send a model request")
	}
	typeAndEnter(t, m, "/skills")
	if got := strings.Join(m.notes, "\n"); !strings.Contains(got, `[x] "fixture"`) || !strings.Contains(got, `[ ] "optional"`) {
		t.Fatalf("/skills should list selected and unselected skills: %q", got)
	}
	typeAndEnter(t, m, "check the fixture")
	if len(sp.reqs) != 4 {
		t.Fatalf("got %d requests, want parent → worker → worker → parent", len(sp.reqs))
	}
	for i, req := range sp.reqs[:2] {
		var found bool
		for _, item := range req.Input {
			if strings.Contains(item.Text(), skillBody) || strings.Contains(item.Text(), "Optional instructions.") {
				t.Fatal("the initial catalog must omit bodies and unselected skills")
			}
			if item.Role == chat.Developer && strings.Contains(item.Text(), path) && strings.Contains(item.Text(), "Check the fixture.") {
				found = true
			}
		}
		if !found {
			t.Errorf("request %d is missing the catalog", i)
		}
	}
	worker := sp.reqs[2].Input
	if result := worker[len(worker)-1]; result.CallID != read.CallID || !strings.Contains(result.Text(), skillBody) {
		t.Fatalf("worker did not receive the skill from bash: %+v", result)
	}
}

func TestSkillPickerCanDisableAllOnResume(t *testing.T) {
	catalog, _ := fixtureCatalog(t)
	fp := &fakeProvider{reply: reply("done")}
	state := session.State{Model: "m1", Draft: "saved draft"}
	m := New(Config{Provider: fp, Skills: catalog, Resume: &state, NoSandbox: true}).(*model)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(m.loadModels())
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "[x] fixture") || !strings.Contains(got, "[x] optional") {
		t.Fatalf("resuming should start with all skills checked: %q", got)
	}
	press(m, tea.KeySpace, tea.KeyDown, tea.KeySpace, tea.KeyEnter, tea.KeyEnter, tea.KeyEnter)
	if m.picking || m.ta.Value() != state.Draft {
		t.Fatalf("startup did not preserve the saved draft: %q", m.ta.Value())
	}
	typeAndEnter(t, m, "/skill fixture")
	if got := strings.Join(m.notes, "\n"); !strings.Contains(got, "unknown command /skill;") || len(fp.reqs) != 0 || len(m.msgs) != 0 {
		t.Fatalf("removed /skill command should not activate a skill: %q", got)
	}
	typeAndEnter(t, m, "use no skills")
	if len(fp.reqs) != 1 || len(fp.reqs[0].Input) != 1 || fp.reqs[0].Input[0].Role != chat.User {
		t.Fatalf("all skills unchecked should omit the catalog: %+v", fp.reqs)
	}
}
