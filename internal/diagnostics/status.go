package diagnostics

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Status describes the connection and the last known LSP document state.
// It doesn't rescan Git or wait for an in-progress edit to finish.
func (s *Service) Status() string {
	s.mu.Lock()
	files := make([]trackedFile, 0, len(s.files))
	for _, file := range s.files {
		files = append(files, file)
	}
	s.mu.Unlock()
	slices.SortFunc(files, func(a, b trackedFile) int { return strings.Compare(a.name, b.name) })

	var out strings.Builder
	select {
	case <-s.done:
		fmt.Fprintln(&out, "LSP: gopls disconnected")
	default:
		if s.client == nil {
			fmt.Fprintln(&out, "LSP: gopls connected")
		} else {
			fmt.Fprintf(&out, "LSP: gopls connected (PID %d)\nSocket: %q\n",
				s.client.cmd.Process.Pid, s.client.conn.RemoteAddr().String())
		}
	}
	fmt.Fprintf(&out, "Workspace: %q\n", s.root)
	if len(s.edit) != 0 {
		fmt.Fprintln(&out, "An edit is in progress; the tracked state may still change.")
	}
	if s.startupTrackingError != nil {
		fmt.Fprintf(&out, "Initial file scan: %v\n", s.startupTrackingError)
	}
	fmt.Fprintf(&out, "Tracked documents: %d (checked at startup and on bash edit calls)", len(files))
	for _, file := range files {
		fmt.Fprintf(&out, "\n  %q (v%d, SHA-256 %.6x)", file.name, file.version, file.hash)
		report := file.report
		if report.version != file.version {
			out.WriteString(" — no diagnostics received for this version")
		}
		if !report.received.IsZero() {
			fmt.Fprintf(&out, " — last report: v%d at %s (diagnostic count: %d)", report.version, report.received.Local().Format(time.RFC3339), len(report.items))
		}
	}
	return out.String()
}

// Current returns the cached findings for current versions of tracked files.
// An empty string means no such findings are available. It doesn't wait for
// new publications or reuse stale findings from earlier document versions.
func (s *Service) Current() string {
	byName := make(map[string][]diagnostic)
	s.mu.Lock()
	for _, file := range s.files {
		if file.report.version == file.version && len(file.report.items) > 0 {
			byName[file.name] = file.report.items
		}
	}
	s.mu.Unlock()
	return formatDiagnostics("", byName)
}
