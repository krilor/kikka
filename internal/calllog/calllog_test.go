package calllog

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestLogTimed(t *testing.T) {
	log, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("test", 3600))
	log.LogTimed(at, 250*time.Millisecond, "tool_result", "output")
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	line, err := os.ReadFile(log.Path())
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Time       time.Time `json:"time"`
		Kind       string    `json:"kind"`
		Data       string    `json:"data"`
		DurationMS *int64    `json:"duration_ms"`
	}
	if err := json.Unmarshal(line, &got); err != nil {
		t.Fatal(err)
	}
	if got.Time != at.UTC() || got.Kind != "tool_result" || got.Data != "output" || got.DurationMS == nil || *got.DurationMS != 250 {
		t.Errorf("unexpected log entry: %s", line)
	}
}
