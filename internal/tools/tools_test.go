package tools

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/krilor/kikka/internal/chat"
)

func TestRunBashOutputAndExitCode(t *testing.T) {
	got := RunBash(context.Background(), "echo out; echo err >&2; exit 3", time.Minute)
	if !strings.Contains(got, "out\n") || !strings.Contains(got, "err\n") || !strings.HasSuffix(got, "[exit code 3]") {
		t.Errorf("got %q", got)
	}
	if got := RunBash(context.Background(), "true", time.Minute); got != "[exit code 0]" {
		t.Errorf("got %q", got)
	}
}

func TestRunBashTimeoutKillsChildren(t *testing.T) {
	start := time.Now()
	got := RunBash(context.Background(), "sleep 30 & sleep 30", 200*time.Millisecond)
	if !strings.Contains(got, "timed out") {
		t.Errorf("got %q", got)
	}
	if time.Since(start) > 10*time.Second {
		t.Errorf("took %s", time.Since(start))
	}
}

func TestRunBashCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	if got := RunBash(ctx, "sleep 30", time.Minute); !strings.Contains(got, "cancelled") {
		t.Errorf("got %q", got)
	}
}

func TestRunBashTruncatesKeepingTail(t *testing.T) {
	got := RunBash(context.Background(), "head -c 100000 /dev/zero | tr '\\0' a; echo END", time.Minute)
	if !strings.HasPrefix(got, "[output truncated]") || !strings.Contains(got, "END\n") || len(got) > MaxOutput+100 {
		t.Errorf("len=%d prefix=%q", len(got), got[:30])
	}
}

func TestExecuteValidatesCall(t *testing.T) {
	call := func(name, args string) chat.ToolCall {
		return chat.ToolCall{Function: chat.Call{Name: name, Arguments: args}}
	}
	if got := Execute(context.Background(), call("nope", "{}")); !strings.Contains(got, "unknown tool") {
		t.Errorf("got %q", got)
	}
	if got := Execute(context.Background(), call(chat.BashTool, "not json")); !strings.HasPrefix(got, "error:") {
		t.Errorf("got %q", got)
	}
	if got := Execute(context.Background(), call(chat.BashTool, `{"command":"echo hi"}`)); got != "hi\n[exit code 0]" {
		t.Errorf("got %q", got)
	}
}
