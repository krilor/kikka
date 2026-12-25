package diagnostics

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, dir, name, text string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}

func TestUnstagedNames(t *testing.T) {
	status := "M  sub/staged.go\x00MM sub/both.go\x00 D sub/deleted.go\x00" +
		"?? sub/nested/with space\n.go\x00?? sub/notes.txt\x00?? elsewhere.go\x00"
	want := []string{"both.go", "deleted.go", "nested/with space\n.go"}
	if got := unstagedNames([]byte(status), "sub/"); !slices.Equal(got, want) {
		t.Fatalf("paths = %q; want %q", got, want)
	}
}

func TestSnapshotsFromSubdirectory(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	git(t, root, "init", "-q")
	write(t, root, "sub/reverted.go", "package p\n")
	write(t, root, "sub/deleted.go", "package p\n")
	git(t, root, "add", ".")
	write(t, root, "sub/reverted.go", "package broken\n")
	write(t, root, "sub/unchanged.go", "package p\n")
	write(t, root, "sub/removed untracked.go", "package p\n")
	write(t, root, "outside.go", "package p\n")
	dir := filepath.Join(root, "sub")
	before, err := snapshot(ctx, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != 3 || !before["reverted.go"].exists || !before["removed untracked.go"].exists || !before["unchanged.go"].exists {
		t.Fatalf("unexpected snapshot: %+v", before)
	}
	write(t, dir, "reverted.go", "package p\n")
	write(t, dir, "untracked/new.go", "package p\n")
	for _, name := range []string{"deleted.go", "removed untracked.go"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	after, err := snapshot(ctx, dir, true)
	if err != nil {
		t.Fatal(err)
	}
	got, err := changes(ctx, dir, before, after)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 || string(got["reverted.go"].text) != "package p\n" || !got["untracked/new.go"].exists {
		t.Fatalf("unexpected changes: %+v", got)
	}
	for _, name := range []string{"deleted.go", "removed untracked.go"} {
		if file, ok := got[name]; !ok || file.exists {
			t.Errorf("%q not marked deleted: %+v", name, got)
		}
	}
}

func TestReceiveRejectsStaleDiagnostics(t *testing.T) {
	root := t.TempDir()
	uri := fileURI(filepath.Join(root, "file.go"))
	s := &Service{root: root, files: map[string]trackedFile{uri: {version: 2}}, ready: make(chan struct{}, 1), done: make(chan struct{})}
	updates := make(chan publication, 3)
	old, current := 1, 2
	updates <- publication{URI: uri, Version: &current, Diagnostics: []diagnostic{{Severity: 1, Message: "fresh"}}}
	updates <- publication{URI: uri, Version: &old, Diagnostics: []diagnostic{{Message: "stale"}}}
	updates <- publication{URI: uri, Diagnostics: []diagnostic{{Message: "unversioned"}}}
	close(updates)
	s.receive(updates)
	if got := s.wait(context.Background(), map[string]int{"file.go": current}); got != "file.go:1:1: error: fresh" {
		t.Fatalf("unexpected diagnostics: %s", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	s.done = make(chan struct{})
	if got := s.wait(ctx, map[string]int{"other.go": 3}); !strings.Contains(got, "Timed out") || !strings.Contains(got, "other.go") {
		t.Fatalf("unexpected timeout report: %s", got)
	}
}

func TestGoplsEditFeedback(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls is not installed")
	}
	root := t.TempDir()
	git(t, root, "init", "-q")
	write(t, root, "nested/go.mod", "module example.com/test\n\ngo 1.24\n")
	git(t, root, "add", ".")
	s, err := Start(context.Background(), root)
	if err != nil || s == nil {
		t.Fatalf("start nested Go workspace: %v", err)
	}
	defer s.Close()
	name := "nested/main.go"
	edit := func(text string) (string, string) {
		return s.AroundEdit(context.Background(), func() string {
			write(t, root, name, text)
			return "command output"
		})
	}
	output, report := edit("package sample\nvar _ = missing\n")
	if output != "command output" || !strings.Contains(report, name+":2:9: error: undefined: missing") {
		t.Fatalf("output = %q, diagnostics = %q", output, report)
	}
	if status := s.Status(); !strings.Contains(status, "gopls connected (PID") ||
		!strings.Contains(status, "Socket:") || !strings.Contains(status, `"nested/main.go" (v1`) ||
		!strings.Contains(status, "diagnostic count: 1") {
		t.Fatalf("expected a connected server and tracked file, got:\n%s", status)
	}
	_, report = edit("package sample\nvar _ = alsoMissing\n")
	if !strings.Contains(report, "undefined: alsoMissing") || strings.Contains(report, "undefined: missing") {
		t.Fatalf("expected fresh diagnosis, got %q", report)
	}
	_, report = edit("package sample\nvar _ = 1\n")
	if report != "No gopls diagnostics for changed Go files." {
		t.Fatalf("expected cleared diagnostics, got %q", report)
	}
	_, report = edit("package sample\nvar _ = 1\n")
	if report != "No unstaged Go files changed." {
		t.Fatalf("expected no changes, got %q", report)
	}
	_, report = s.AroundEdit(context.Background(), func() string {
		if err := os.Remove(filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
		return "removed"
	})
	if report != "No remaining changed Go documents to diagnose." || !strings.Contains(s.Status(), "Tracked documents: 0") {
		t.Fatalf("expected deleted document to close, got %q; status: %s", report, s.Status())
	}
}

func TestStatusShowsTrackedVersionsAndLastReport(t *testing.T) {
	s := &Service{
		root: t.TempDir(), done: make(chan struct{}), edit: make(chan struct{}, 1),
		files: map[string]trackedFile{
			"z": {name: "z.go", version: 3},
			"a": {
				name: "a.go", hash: fileHash{0xab, 0xcd}, version: 2,
				report: feedback{version: 1, received: time.Now(), items: []diagnostic{{}}},
			},
		},
	}
	s.edit <- struct{}{}
	report := s.Status()
	for _, want := range []string{
		"LSP: gopls connected", "Workspace:", "An edit is in progress", "Tracked documents: 2",
		`"a.go" (v2, SHA-256 abcd00000000)`, `"z.go" (v3,`, "no diagnostics received for this version",
		"last report: v1 at", "diagnostic count: 1",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("status missing %q in:\n%s", want, report)
		}
	}
	if strings.Index(report, `"a.go"`) > strings.Index(report, `"z.go"`) {
		t.Errorf("tracked documents not sorted by path:\n%s", report)
	}
	close(s.done)
	if got := s.Status(); !strings.Contains(got, "LSP: gopls disconnected") {
		t.Errorf("closed connection not reflected in status:\n%s", got)
	}
}

func TestGoplsOpensExistingFilesAtStartup(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls is not installed")
	}
	root := t.TempDir()
	git(t, root, "init", "-q")
	write(t, root, "go.mod", "module example.com/test\n\ngo 1.24\n")
	write(t, root, "existing.go", "package sample\n")
	write(t, root, "staged.go", "package sample\n")
	git(t, root, "add", ".")
	write(t, root, "existing.go", "package sample\nvar _ = missing\n")
	write(t, root, "nested/new.go", "package nested\n")

	s, err := Start(context.Background(), root)
	if err != nil || s == nil {
		t.Fatalf("start workspace: %v", err)
	}
	defer s.Close()
	status := s.Status()
	if !strings.Contains(status, "Tracked documents: 2") ||
		!strings.Contains(status, `"existing.go" (v1`) || !strings.Contains(status, `"nested/new.go" (v2`) ||
		strings.Contains(status, `"staged.go"`) || strings.Contains(status, `"go.mod"`) {
		t.Fatalf("unexpected tracking at startup:\n%s", status)
	}
	ctx, cancel := context.WithTimeout(context.Background(), feedbackTimeout)
	defer cancel()
	if report := s.wait(ctx, map[string]int{"existing.go": 1}); !strings.Contains(report, "undefined: missing") {
		t.Fatalf("gopls did not diagnose the startup document: %q", report)
	}
	_, report := s.AroundEdit(ctx, func() string { return "no changes" })
	if report != "No unstaged Go files changed." || !strings.Contains(s.Status(), `"existing.go" (v1`) {
		t.Fatalf("unchanged startup document should keep its version: %q\n%s", report, s.Status())
	}
}

func TestCurrentDiagnosticsExcludesStaleReports(t *testing.T) {
	s := &Service{files: map[string]trackedFile{
		"b":     {name: "b.go", version: 3, report: feedback{version: 3, items: []diagnostic{{Message: "second"}}}},
		"stale": {name: "stale.go", version: 2, report: feedback{version: 1, items: []diagnostic{{Message: "stale"}}}},
		"a":     {name: "a.go", version: 4, report: feedback{version: 4, items: []diagnostic{{Severity: 2, Message: "first"}}}},
	}}
	const want = "a.go:1:1: warning: first\nb.go:1:1: diagnostic: second"
	if got := s.Current(); got != want {
		t.Fatalf("current diagnostics = %q; want %q", got, want)
	}
}
