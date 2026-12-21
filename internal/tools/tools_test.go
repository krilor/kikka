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
	if !strings.Contains(got, "<stdout>\nout\n</stdout>") ||
		!strings.Contains(got, "<stderr>\nerr\n</stderr>") ||
		!strings.HasSuffix(got, "<exit_code>3</exit_code>") {
		t.Errorf("got %q", got)
	}
	if got := RunBash(context.Background(), "true", time.Minute); got != "<stdout>\n</stdout>\n<stderr>\n</stderr>\n<exit_code>0</exit_code>" {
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
	if !strings.Contains(got, "[output truncated]") || !strings.Contains(got, "END\n") || len(got) > MaxOutput+200 {
		t.Errorf("len=%d prefix=%q", len(got), got[:30])
	}
}

func TestExecuteValidatesCall(t *testing.T) {
	call := func(name, args string) chat.FunctionCall {
		return chat.FunctionCall{Name: name, Arguments: args}
	}
	if got := Execute(context.Background(), call("nope", "{}")); !strings.Contains(got, "unknown tool") {
		t.Errorf("got %q", got)
	}
	if got := Execute(context.Background(), call(chat.BashTool, "not json")); !strings.HasPrefix(got, "error:") {
		t.Errorf("got %q", got)
	}
	if got := Execute(context.Background(), call(chat.BashTool, `{"command":"echo hi"}`)); got != "<stdout>\nhi\n</stdout>\n<stderr>\n</stderr>\n<exit_code>0</exit_code>" {
		t.Errorf("got %q", got)
	}
}
