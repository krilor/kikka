package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiscoverBashEnvironment(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	for name, script := range map[string]string{
		"python3": `test "$1" = --version && printf 'Python 3.13.2\nextra line\n' >&2`,
		"jq":      `echo 'unknown option' >&2; exit 1`,
		"go":      `test "$1" = version && test "$GOTOOLCHAIN" = local && echo 'go version go1.27.5'`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	got := DiscoverBashEnvironment(context.Background())
	for _, want := range []string{"OS: ", "Detected tools (non-exhaustive):", "python3 (Python 3.13.2)", "jq,", "go (go version go1.27.5)"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	for _, unwanted := range []string{"extra line", "unknown option", "yq", dir} {
		if strings.Contains(got, unwanted) {
			t.Errorf("unexpected %q in %q", unwanted, got)
		}
	}
}

func TestReadOSRelease(t *testing.T) {
	dir := t.TempDir()
	primary := filepath.Join(dir, "etc-release")
	fallback := filepath.Join(dir, "usr-release")
	if err := os.WriteFile(fallback, []byte("NAME='Example Linux'\nVERSION_ID=12\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := readOSRelease(primary, fallback); got != "Example Linux 12" {
		t.Errorf("fallback release = %q", got)
	}
	if err := os.WriteFile(primary, []byte("NAME=Example\nPRETTY_NAME=\"Example 13 (\\\"Codename\\\")\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := readOSRelease(primary, fallback); got != `Example 13 ("Codename")` {
		t.Errorf("primary release = %q", got)
	}
}
