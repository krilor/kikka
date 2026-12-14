// Package tools executes the tool calls requested by the model.
package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/krilor/kikka/internal/chat"
)

const (
	// Timeout is how long a command may run.
	Timeout = 2 * time.Minute
	// MaxOutput is the most output (in bytes) returned to the model; the tail is kept.
	MaxOutput = 30000
)

// Execute runs a tool call and returns the text to send back to the model.
// Failures are reported in the text so the model can react to them.
func Execute(ctx context.Context, tc chat.ToolCall) string {
	if tc.Function.Name != chat.BashTool {
		return fmt.Sprintf("error: unknown tool %q", tc.Function.Name)
	}
	var args struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil || strings.TrimSpace(args.Command) == "" {
		return `error: expected arguments {"command": "<bash command>"}`
	}
	return RunBash(ctx, args.Command, Timeout)
}

// RunBash runs command with bash -c and returns its combined output followed
// by the exit status.
func RunBash(ctx context.Context, command string, timeout time.Duration) string {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, "bash", "-c", command)
	cmd.Stdout, cmd.Stderr = &out, &out
	// Run in its own process group so the whole tree dies on cancel.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second

	err := cmd.Run()

	text := out.String()
	if len(text) > MaxOutput {
		text = "[output truncated]\n" + text[len(text)-MaxOutput:]
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}

	var exit *exec.ExitError
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return text + fmt.Sprintf("[killed: timed out after %s]", timeout)
	case ctx.Err() != nil:
		return text + "[killed: cancelled by user]"
	case errors.As(err, &exit):
		return text + fmt.Sprintf("[exit code %d]", exit.ExitCode())
	case err != nil:
		return text + "[error: " + err.Error() + "]"
	}
	return text + "[exit code 0]"
}
