// Package calllog stores structured harness logs and keeps a bounded tail for the TUI.
package calllog

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	tailSize     = 200
	previewBytes = 4096
)

var discard = slog.New(slog.DiscardHandler)

type Logger struct {
	logger *slog.Logger
	f      *os.File
	level  slog.Level

	mu    sync.Mutex
	tail  [tailSize]string
	count uint64
}

// Open creates a new timestamped JSONL log file in dir.
func Open(dir string, level slog.Level) (*Logger, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	name := time.Now().UTC().Format("20060102T150405.000000000Z") + ".jsonl"
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	l := &Logger{f: f, level: level}
	l.logger = slog.New(slog.NewJSONHandler(logWriter{l}, &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == slog.TimeKey && a.Value.Kind() == slog.KindTime {
				return slog.Time(a.Key, a.Value.Time().UTC())
			}
			return a
		},
	}))
	return l, nil
}

// Slog returns a no-op logger if logging is disabled.
func (l *Logger) Slog() *slog.Logger {
	if l == nil {
		return discard
	}
	return l.logger
}

func (l *Logger) Path() string      { return l.f.Name() }
func (l *Logger) Level() slog.Level { return l.level }
func (l *Logger) Close() error      { return l.f.Close() }

// Recent returns the latest previews in chronological order and the total
// record count. Previews may be truncated; the file keeps complete records.
func (l *Logger) Recent() ([]string, uint64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := min(l.count, tailSize)
	lines := make([]string, n)
	for i := range n {
		lines[i] = l.tail[(l.count-n+i)%tailSize]
	}
	return lines, l.count
}

// JSONHandler writes one complete record per Write, serialized across derived
// loggers as well. Keep the preview even if writing to disk fails.
type logWriter struct{ l *Logger }

func (w logWriter) Write(p []byte) (int, error) {
	line := bytes.TrimSuffix(p, []byte("\n"))
	var preview string
	if len(line) > previewBytes {
		preview = strings.ToValidUTF8(string(line[:previewBytes]), "") + " … (truncated; see /log)"
	} else {
		preview = string(line)
	}
	w.l.mu.Lock()
	w.l.tail[w.l.count%tailSize] = preview
	w.l.count++
	w.l.mu.Unlock()
	return w.l.f.Write(p)
}

// DefaultDir is where logs go unless overridden.
func DefaultDir() string {
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "kikka", "logs")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "logs"
	}
	return filepath.Join(home, ".local", "state", "kikka", "logs")
}
