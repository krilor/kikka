package skills

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSkill(t *testing.T, root, client, dir, text string) string {
	t.Helper()
	path := filepath.Join(root, client, "skills", dir, filename)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDiscoverPrecedenceAndFiltering(t *testing.T) {
	project, home := t.TempDir(), t.TempDir()
	winner := writeSkill(t, project, ".kikka", "review", "---\r\nname: review\r\ndescription: >-\r\n  Review changes:\r\n  use for code review.\r\n---\r\nPrivate body")
	writeSkill(t, project, ".agents", "review", "---\nname: review\ndescription: Project convention\n---\n")
	writeSkill(t, home, ".kikka", "review", "---\nname: review\ndescription: Home native\n---\n")
	writeSkill(t, home, ".agents", "check", "---\nname: check\ndescription: Home convention\n---\n")
	writeSkill(t, project, ".agents", "hidden", "---\nname: hidden\ndescription: Hidden description\ndisable-model-invocation: true\n---\nPrivate explicit body")
	writeSkill(t, project, ".agents", "nested/ignored", "---\nname: ignored\ndescription: Ignored\n---\n")
	catalog, warnings := Discover(project, home)
	list := catalog.List()
	if len(list) != 2 || list[0].Name != "check" || list[1].Location != winner ||
		list[1].Description != "Review changes: use for code review." {
		t.Fatalf("unexpected catalog: %+v", list)
	}
	if len(warnings) != 2 || !strings.Contains(fmt.Sprint(warnings), "shadowed") {
		t.Fatalf("unexpected diagnostics: %v", warnings)
	}
	prompt := Prompt(catalog.List())
	if !strings.Contains(prompt, winner) || strings.Contains(prompt, "Private") || strings.Contains(prompt, "Hidden description") {
		t.Fatalf("catalog should contain only visible metadata: %s", prompt)
	}
	userOnly, _ := Discover("", home)
	if got := userOnly.List(); len(got) != 2 || got[1].Description != "Home native" {
		t.Fatalf("unexpected user-only catalog: %+v", got)
	}
}

func TestDiscoverDiagnosesInvalidAndNonstandardSkills(t *testing.T) {
	project := t.TempDir()
	writeSkill(t, project, ".kikka", "missing-desc", "---\nname: missing-desc\n---\n")
	writeSkill(t, project, ".kikka", "bad-yaml", "---\nname: bad-yaml\ndescription: broken: yaml\n---\n")
	writeSkill(t, project, ".agents", "mismatch", "---\nname: long-"+strings.Repeat("a", 64)+"\ndescription: Still usable\n---\n")
	catalog, warnings := Discover(project, "")
	if len(catalog.List()) != 1 || len(warnings) != 4 {
		t.Fatalf("catalog: %+v; diagnostics: %v", catalog.List(), warnings)
	}
	for _, want := range []string{"description must be", "invalid YAML", "does not match", "nonstandard skill name"} {
		if !strings.Contains(fmt.Sprint(warnings), want) {
			t.Errorf("missing diagnostic %q: %v", want, warnings)
		}
	}
}

func TestEmptyCatalogPrompt(t *testing.T) {
	project := t.TempDir()
	catalog, warnings := Discover(project, "")
	if len(warnings) != 0 || Prompt(catalog.List()) != "" {
		t.Fatalf("unexpected empty-catalog output: %v, %q", warnings, Prompt(catalog.List()))
	}
	writeSkill(t, project, ".agents", "hidden", "---\nname: hidden\ndescription: Hidden\ndisable-model-invocation: true\n---\n")
	catalog, _ = Discover(project, "")
	if Prompt(catalog.List()) != "" {
		t.Fatalf("unexpected prompt for explicit-only catalog: %q", Prompt(catalog.List()))
	}
}

func TestDiscoveryReadsMetadataIndependentlyOfBodySize(t *testing.T) {
	project := t.TempDir()
	writeSkill(t, project, ".agents", "big", "---\nname: big\ndescription: Large body\n---\n"+strings.Repeat("x", 2*maxHeaderSize))
	catalog, warnings := Discover(project, "")
	if len(warnings) != 0 || len(catalog.List()) != 1 {
		t.Fatalf("catalog: %+v; diagnostics: %v", catalog.List(), warnings)
	}
}
