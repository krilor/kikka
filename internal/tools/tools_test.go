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
	for _, tc := range []struct{ args, want string }{
		{`{"command":"echo hi"}`, "missing intent"},
		{`{"command":"echo hi","intent":""}`, "missing intent"},
		{`{"command":"echo hi","intent":null}`, "missing intent"},
		{`{"command":"echo hi","intent":"testing"}`, `unknown intent "testing"`},
		{`{"command":"echo hi","intent":42}`, "intent"},
	} {
		if got := Execute(context.Background(), call(chat.BashTool, tc.args)); !strings.HasPrefix(got, "error:") || !strings.Contains(got, tc.want) {
			t.Errorf("Execute(%s) = %q; want an intent error containing %q", tc.args, got, tc.want)
		}
	}
	for _, intent := range []string{"discovery", "edit", "verification", "review"} {
		want := "<stdout>\nhi\n</stdout>\n<stderr>\n</stderr>\n<exit_code>0</exit_code>"
		if intent == "edit" {
			want += "\n<diagnostics>\nGo diagnostics unavailable.\n</diagnostics>"
		}
		if got := Execute(context.Background(), call(chat.BashTool, `{"command":"echo hi","intent":"`+intent+`"}`)); got != want {
			t.Errorf("Execute with intent %q returned %q", intent, got)
		}
	}
}
