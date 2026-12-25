// Package diagnostics collects gopls feedback on files changed by shell edits.
package diagnostics

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	startupTimeout  = 5 * time.Second
	feedbackTimeout = 5 * time.Second
	maxFeedback     = 12000
)

type feedback struct {
	version  int
	received time.Time
	items    []diagnostic
}

type trackedFile struct {
	name    string
	hash    fileHash
	version int
	report  feedback
}

// Service owns a gopls session and serializes the before/run/after sequence
// across the parent and minions so concurrent edits aren't misattributed.
type Service struct {
	root                 string
	client               *lspClient
	edit                 chan struct{}
	version              int
	startupTrackingError error // Set before Start returns.

	mu    sync.Mutex
	files map[string]trackedFile // keyed by document URI
	ready chan struct{}
	done  chan struct{}
}

// Start starts gopls if available and there is a module in or below dir,
// then opens existing unstaged and untracked Go documents.
// A nil service with a nil error means diagnostics are not applicable.
func Start(ctx context.Context, dir string) (*Service, error) {
	exe, err := exec.LookPath("gopls")
	if err != nil {
		return nil, nil
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	found, err := hasModule(ctx, root)
	if err != nil || !found {
		return nil, err
	}
	client, err := startLSP(ctx, exe, root)
	if err != nil {
		return nil, err
	}
	s := &Service{
		root: root, client: client, edit: make(chan struct{}, 1),
		files: make(map[string]trackedFile),
		ready: make(chan struct{}, 1), done: make(chan struct{}),
	}
	go s.receive(client.updates)
	// Seed the open documents without waiting for diagnostic publications.
	// A failed Git scan (e.g. outside a repository) need not stop gopls.
	files, err := snapshot(ctx, root, true)
	if err != nil {
		s.startupTrackingError = fmt.Errorf("snapshot unstaged Go files: %w", err)
	} else if _, err := s.syncDocuments(ctx, files, nil); err != nil {
		s.startupTrackingError = fmt.Errorf("open Go documents: %w", err)
	}
	return s, nil
}

func hasModule(ctx context.Context, root string) (bool, error) {
	if info, err := os.Stat(filepath.Join(root, "go.mod")); err == nil && info.Mode().IsRegular() {
		return true, nil
	}
	found := false
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if path == root {
				return err
			}
			return nil // An inaccessible subdirectory need not prevent startup.
		}
		if entry.IsDir() {
			if path != root && entry.Name() == ".git" {
				return fs.SkipDir
			}
		} else if entry.Name() == "go.mod" && entry.Type().IsRegular() {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found, err
}

func (s *Service) Close() {
	s.client.close()
	<-s.done
}

// AroundEdit runs the command even if snapshots or diagnostics fail.
func (s *Service) AroundEdit(ctx context.Context, run func() string) (string, string) {
	select {
	case s.edit <- struct{}{}:
		defer func() { <-s.edit }()
	case <-s.done:
		return run(), "gopls connection closed."
	case <-ctx.Done():
		return run(), "Diagnostics cancelled."
	}
	beforeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	before, err := snapshot(beforeCtx, s.root, false)
	cancel()
	output := run()
	if ctx.Err() != nil {
		return output, "Diagnostics cancelled."
	}
	if err != nil {
		return output, "Could not snapshot unstaged Go files: " + err.Error()
	}

	ctx, cancel = context.WithTimeout(ctx, feedbackTimeout)
	defer cancel()
	after, err := snapshot(ctx, s.root, true)
	if err != nil {
		return output, "Could not snapshot unstaged Go files: " + err.Error()
	}
	changed, err := changes(ctx, s.root, before, after)
	if err != nil {
		return output, "Could not compare Go files: " + err.Error()
	}
	pending, err := s.syncDocuments(ctx, after, changed)
	if err != nil {
		return output, "Could not update gopls: " + err.Error()
	}
	if len(pending) == 0 {
		if len(changed) != 0 {
			return output, "No remaining changed Go documents to diagnose."
		}
		return output, "No unstaged Go files changed."
	}
	return output, s.wait(ctx, pending)
}

func (s *Service) syncDocuments(ctx context.Context, after, changed map[string]diskFile) (map[string]int, error) {
	// Include temporarily clean files (e.g. a reverted edit) long enough to
	// diagnose their new contents. Reconcile them on the next edit.
	want := maps.Clone(after)
	maps.Copy(want, changed)
	s.mu.Lock()
	current := maps.Clone(s.files)
	s.mu.Unlock()
	for uri, doc := range current {
		if want[doc.name].exists {
			continue
		}
		if err := s.client.notify(ctx, "textDocument/didClose", map[string]any{"textDocument": map[string]any{"uri": uri}}); err != nil {
			return nil, err
		}
		s.mu.Lock()
		delete(s.files, uri)
		s.mu.Unlock()
	}

	var deleted []map[string]any
	for name, file := range changed {
		if !file.exists {
			deleted = append(deleted, map[string]any{"uri": fileURI(filepath.Join(s.root, name)), "type": 3})
		}
	}
	if len(deleted) > 0 {
		if err := s.client.notify(ctx, "workspace/didChangeWatchedFiles", map[string]any{"changes": deleted}); err != nil {
			return nil, err
		}
	}

	pending := make(map[string]int)
	for _, name := range slices.Sorted(maps.Keys(want)) {
		file := want[name]
		if !file.exists {
			continue
		}
		uri := fileURI(filepath.Join(s.root, name))
		old, opened := current[uri]
		_, edited := changed[name]
		if opened && old.hash == file.hash && !edited {
			continue
		}
		s.version++ // Monotonic even across didClose/didOpen of the same URI.
		doc := map[string]any{"uri": uri, "version": s.version}
		method := "textDocument/didOpen"
		params := map[string]any{"textDocument": doc}
		if opened {
			method = "textDocument/didChange"
			params["contentChanges"] = []map[string]string{{"text": string(file.text)}}
		} else {
			doc["languageId"], doc["text"] = language(name), string(file.text)
		}
		s.mu.Lock()
		previous := s.files[uri]
		s.files[uri] = trackedFile{name, file.hash, s.version, previous.report}
		s.mu.Unlock()
		if err := s.client.notify(ctx, method, params); err != nil {
			s.mu.Lock()
			if opened {
				s.files[uri] = previous
			} else {
				delete(s.files, uri)
			}
			s.mu.Unlock()
			return nil, err
		}
		if edited {
			pending[name] = s.version
		}
	}
	return pending, nil
}

func (s *Service) receive(updates <-chan publication) {
	defer close(s.done)
	for pub := range updates {
		s.mu.Lock()
		current, ok := s.files[pub.URI]
		// An unversioned publication cannot be attributed to an edit.
		if ok && pub.Version != nil && *pub.Version == current.version {
			current.report = feedback{current.version, time.Now(), pub.Diagnostics}
			s.files[pub.URI] = current
			select {
			case s.ready <- struct{}{}:
			default:
			}
		}
		s.mu.Unlock()
	}
}

func (s *Service) wait(ctx context.Context, pending map[string]int) string {
	// gopls can publish an empty report while loading a new package and
	// follow it with diagnostics for the same version. Push diagnostics have
	// no final-report flag, so wait briefly for the current reports to settle.
	const quietPeriod = 250 * time.Millisecond
	byName := make(map[string][]diagnostic)
	var missing []string
	status := ""
	for {
		missing = missing[:0]
		var last time.Time
		s.mu.Lock()
		for name, version := range pending {
			report := s.files[fileURI(filepath.Join(s.root, name))].report
			if report.version != version || report.received.IsZero() {
				missing = append(missing, name)
				continue
			}
			byName[name] = report.items
			if report.received.After(last) {
				last = report.received
			}
		}
		s.mu.Unlock()
		if status != "" {
			break
		}
		var timer *time.Timer
		var settled <-chan time.Time
		if len(missing) == 0 {
			remaining := time.Until(last.Add(quietPeriod))
			if remaining <= 0 {
				break
			}
			timer = time.NewTimer(remaining)
			settled = timer.C
		}
		select {
		case <-s.ready:
		case <-settled:
		case <-s.done:
			status = "gopls connection closed before diagnostics arrived for: "
		case <-ctx.Done():
			status = "Timed out waiting for gopls diagnostics for: "
			if ctx.Err() == context.Canceled {
				status = "Diagnostics cancelled for: "
			}
		}
		if timer != nil {
			timer.Stop()
		}
	}
	header := ""
	if len(missing) > 0 {
		slices.Sort(missing)
		header = status + strings.Join(missing, ", ")
	}
	if report := formatDiagnostics(header, byName); report != "" {
		return report
	}
	return "No gopls diagnostics for changed Go files."
}

func formatDiagnostics(header string, byName map[string][]diagnostic) string {
	var out strings.Builder
	if header != "" {
		fmt.Fprintln(&out, header)
	}
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		for _, d := range byName[name] {
			severity := "diagnostic"
			if d.Severity >= 1 && d.Severity <= 4 {
				severity = []string{"error", "warning", "information", "hint"}[d.Severity-1]
			}
			fmt.Fprintf(&out, "%s:%d:%d: %s: %s\n", name, d.Range.Start.Line+1, d.Range.Start.Character+1, severity, d.Message)
			if out.Len() > maxFeedback {
				return out.String()[:maxFeedback] + "\n[diagnostics truncated]"
			}
		}
	}
	if out.Len() > maxFeedback {
		return out.String()[:maxFeedback] + "\n[diagnostics truncated]"
	}
	return strings.TrimRight(out.String(), "\n")
}
