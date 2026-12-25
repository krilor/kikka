package calllog

import (
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLevelsAndStructuredOutput(t *testing.T) {
	for i, minLevel := range []slog.Level{slog.LevelDebug, slog.LevelInfo, slog.LevelWarn, slog.LevelError} {
		t.Run(minLevel.String(), func(t *testing.T) {
			log, err := Open(t.TempDir(), minLevel)
			if err != nil {
				t.Fatal(err)
			}
			logger := log.Slog().With("component", "test")
			logger.Debug("request", "body", json.RawMessage(`{"secret":true}`))
			logger.Info("setup", "tool", "prek")
			logger.Warn("warning", "config", "config.yaml")
			logger.Error("failure", "duration_ms", 250)
			if err := log.Close(); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(log.Path())
			if err != nil {
				t.Fatal(err)
			}
			lines, count := log.Recent()
			if disk := strings.TrimSuffix(string(data), "\n"); disk != strings.Join(lines, "\n") {
				t.Fatalf("file and pane records differ: %s vs %v", disk, lines)
			}
			want := []string{"DEBUG", "INFO", "WARN", "ERROR"}[i:]
			if count != uint64(len(want)) {
				t.Fatalf("got %d records, want %d: %s", count, len(want), data)
			}
			for i, line := range lines {
				var entry struct {
					Time       time.Time `json:"time"`
					Level      string    `json:"level"`
					Message    string    `json:"msg"`
					Component  string    `json:"component"`
					DurationMS int       `json:"duration_ms"`
				}
				if err := json.Unmarshal([]byte(line), &entry); err != nil {
					t.Fatal(err)
				}
				if entry.Time.IsZero() || entry.Time.Location() != time.UTC || entry.Level != want[i] || entry.Message == "" || entry.Component != "test" {
					t.Errorf("unexpected structured record: %s", line)
				}
				if entry.Level == "ERROR" && entry.DurationMS != 250 {
					t.Errorf("unexpected duration: %s", line)
				}
			}
		})
	}
}

func TestRecentTailIsBounded(t *testing.T) {
	log, err := Open(t.TempDir(), slog.LevelInfo)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := log.Close(); err != nil {
			t.Error(err)
		}
	})
	logger := log.Slog()
	logger.Info("oldest")
	for range tailSize - 1 {
		logger.Info("middle")
	}
	logger.Info("latest", "data", strings.Repeat("é", previewBytes)+"end of full record")
	lines, count := log.Recent()
	if count != tailSize+1 || len(lines) != tailSize || !strings.Contains(lines[0], `"msg":"middle"`) {
		t.Fatalf("unexpected tail: count=%d, length=%d, first=%s", count, len(lines), lines[0])
	}
	if last := lines[len(lines)-1]; !strings.Contains(last, `"msg":"latest"`) || !strings.Contains(last, "truncated") {
		t.Fatalf("unexpected final preview: %s", last)
	}
	data, err := os.ReadFile(log.Path())
	if err != nil || !strings.Contains(string(data), "end of full record") {
		t.Fatalf("full record missing from file: %v", err)
	}
}
