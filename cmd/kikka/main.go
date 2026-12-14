package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	tea "charm.land/bubbletea/v2"

	"github.com/krilor/kikka/internal/calllog"
	"github.com/krilor/kikka/internal/copilot"
	"github.com/krilor/kikka/internal/tui"
)

const defaultSystem = `You are a coding assistant working in the user's current directory. Your only tool is "bash", which runs a command and returns its output. Use it to inspect files, edit them and run code. Keep commands small and explain briefly what you do.`

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "kikka:", err)
		os.Exit(1)
	}
}

func run() (err error) {
	model := flag.String("model", "gpt-6-luna", "model preselected in the picker")
	system := flag.String("system", defaultSystem, "initial system message")
	logDir := flag.String("log-dir", calllog.DefaultDir(), "directory for call logs")
	flag.Parse()

	log, err := calllog.Open(*logDir)
	if err != nil {
		return fmt.Errorf("open log: %w", err)
	}
	defer func() {
		if closeErr := log.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close log: %w", closeErr))
		}
	}()

	_, err = tea.NewProgram(tui.New(tui.Config{
		Provider: copilot.New(log),
		Log:      log,
		Model:    *model,
		System:   *system,
	})).Run()
	return err
}
