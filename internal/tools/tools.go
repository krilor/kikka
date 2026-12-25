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

// Executor runs model tool calls. The zero value works without a diagnostics server.
type Executor struct {
	Diagnostics interface {
		AroundEdit(context.Context, func() string) (output, diagnostics string)
	}
}

// Execute runs a tool call and returns the text to send back to the model.
// Failures are reported in the text so the model can react to them.
func Execute(ctx context.Context, tc chat.FunctionCall) string {
	return (Executor{}).Execute(ctx, tc)
}

func (e Executor) Execute(ctx context.Context, tc chat.FunctionCall) string {
	if tc.Name != chat.BashTool {
		return fmt.Sprintf("error: unknown tool %q", tc.Name)
	}
	var args struct {
		Command string      `json:"command"`
		Intent  chat.Intent `json:"intent"`
	}
	if err := json.Unmarshal([]byte(tc.Arguments), &args); err != nil || strings.TrimSpace(args.Command) == "" {
		return `error: expected a non-empty command and intent (discovery, edit, verification, or review)`
	}
	if err := args.Intent.Validate(); err != nil {
		return "error: " + err.Error()
	}
	run := func() string { return RunBash(ctx, args.Command, Timeout) }
	if args.Intent != chat.Edit {
		return run()
	}
	output, diagnostics := "", "Go diagnostics unavailable."
	if e.Diagnostics == nil {
		output = run()
	} else {
		output, diagnostics = e.Diagnostics.AroundEdit(ctx, run)
	}
	return output + "\n<diagnostics>\n" + diagnostics + "\n</diagnostics>"
}

// RunBash runs command with bash -c and returns tagged stdout, stderr, and exit status.
func RunBash(ctx context.Context, command string, timeout time.Duration) string {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "bash", "-c", command)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	killProcessGroupOnCancel(cmd)
	cmd.WaitDelay = 2 * time.Second

	err := cmd.Run()

	out, errOut := stdout.String(), stderr.String()
	out, errOut = truncateStreams(out, errOut, MaxOutput)

	code := "0"
	var exit *exec.ExitError
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		code = "timed out after " + timeout.String()
	case ctx.Err() != nil:
		code = "cancelled"
	case errors.As(err, &exit):
		code = fmt.Sprint(exit.ExitCode())
	case err != nil:
		errOut += "[error: " + err.Error() + "]"
		code = "error"
	}
	return fmt.Sprintf("<stdout>\n%s</stdout>\n<stderr>\n%s</stderr>\n<exit_code>%s</exit_code>", out, errOut, code)
}

// truncateStreams keeps the combined captured output within limit while retaining tails.
func truncateStreams(stdout, stderr string, limit int) (string, string) {
	total := len(stdout) + len(stderr)
	if total <= limit {
		return stdout, stderr
	}
	const marker = "[output truncated]\n"
	budget := max(0, limit-2*len(marker))
	outBudget := budget * len(stdout) / total
	errBudget := budget - outBudget
	if outBudget > len(stdout) {
		errBudget += outBudget - len(stdout)
		outBudget = len(stdout)
	}
	if errBudget > len(stderr) {
		outBudget += errBudget - len(stderr)
		errBudget = len(stderr)
	}
	if len(stdout) > outBudget {
		stdout = marker + stdout[len(stdout)-outBudget:]
	}
	if len(stderr) > errBudget {
		stderr = marker + stderr[len(stderr)-errBudget:]
	}
	return stdout, stderr
}

// Kill children as well as the command on cancellation.
func killProcessGroupOnCancel(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
