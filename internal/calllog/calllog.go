// Package calllog records every model and tool call as JSON lines.
package calllog

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type Logger struct {
	mu   sync.Mutex
	f    *os.File
	path string
}

// Open creates a new timestamped log file in dir.
func Open(dir string) (*Logger, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	name := time.Now().UTC().Format("20060102T150405.000000000Z") + ".jsonl"
	path := filepath.Join(dir, name)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	return &Logger{f: f, path: path}, nil
}

func (l *Logger) Path() string { return l.path }

func (l *Logger) Close() error { return l.f.Close() }

// Log appends one event. data is serialized as JSON; a json.RawMessage is
// embedded as is. A nil Logger discards events.
func (l *Logger) Log(kind string, data any) {
	l.log(time.Now(), kind, data, nil)
}

// LogTimed appends an event with its completion time and elapsed milliseconds.
func (l *Logger) LogTimed(at time.Time, elapsed time.Duration, kind string, data any) {
	ms := elapsed.Milliseconds()
	l.log(at, kind, data, &ms)
}

func (l *Logger) log(at time.Time, kind string, data any, elapsed *int64) {
	if l == nil {
		return
	}
	line, err := json.Marshal(struct {
		Time       time.Time `json:"time"`
		Kind       string    `json:"kind"`
		Data       any       `json:"data"`
		DurationMS *int64    `json:"duration_ms,omitempty"`
	}{at.UTC(), kind, data, elapsed})
	if err != nil {
		line, _ = json.Marshal(map[string]string{"kind": "log_error", "error": err.Error()})
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	// Logging is best-effort and must not interrupt model or tool calls.
	_, _ = fmt.Fprintf(l.f, "%s\n", line)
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
