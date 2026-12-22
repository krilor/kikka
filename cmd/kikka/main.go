package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/krilor/kikka/internal/calllog"
	"github.com/krilor/kikka/internal/copilot"
	"github.com/krilor/kikka/internal/session"
	"github.com/krilor/kikka/internal/tools"
	"github.com/krilor/kikka/internal/toolsummary"
	"github.com/krilor/kikka/internal/tui"
)

const defaultSystem = `You are a coding assistant working in the user's current directory. Use bash to inspect files, edit them and run code. Keep commands small and explain briefly what you do. Declare the intent of each tool call: discovery, execution, verification, or review.`

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "kikka:", err)
		os.Exit(1)
	}
}

func run() (err error) {
	model := flag.String("model", "gpt-6-luna", "model preselected in the picker")
	minionModel := flag.String("minion-model", "gpt-6-luna", "minion model preselected in the picker")
	system := flag.String("system", defaultSystem, "initial system message")
	logDir := flag.String("log-dir", calllog.DefaultDir(), "directory for call logs")
	resume := flag.String("resume", "", "resume a saved session by ID")
	noSandbox := flag.Bool("no-sandbox", false, "omit the bash sandbox notice (does not change sandboxing)")
	summaryModel := flag.String("summary-model", "", "enable tool call summaries using the specified local llama model")
	flag.Parse()

	agents, err := loadAgents(".")
	if err != nil {
		return err
	}

	sessionDir := filepath.Join(filepath.Dir(calllog.DefaultDir()), "sessions")
	var saved *session.State
	if *resume != "" {
		state, loadErr := session.Load(sessionDir, *resume)
		if loadErr != nil {
			return fmt.Errorf("load session: %w", loadErr)
		}
		saved = &state
	}

	log, err := calllog.Open(*logDir)
	if err != nil {
		return fmt.Errorf("open log: %w", err)
	}
	defer func() {
		if closeErr := log.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close log: %w", closeErr))
		}
	}()

	summaryCtx, cancelSummaries := context.WithCancel(context.Background())
	defer cancelSummaries()
	final, err := tea.NewProgram(tui.New(tui.Config{
		Provider:        copilot.New(log),
		SummarizeTool:   toolsummary.Local(summaryCtx, *summaryModel),
		Log:             log,
		Model:           *model,
		MinionModel:     *minionModel,
		System:          *system,
		Agents:          agents,
		Resume:          saved,
		BashEnvironment: tools.DiscoverBashEnvironment(context.Background()),
		NoSandbox:       *noSandbox,
	})).Run()
	if m, ok := final.(interface{ Session() session.State }); ok {
		state := m.Session()
		if err == nil || errors.Is(err, tea.ErrInterrupted) {
			id, saveErr := session.Save(sessionDir, *resume, state)
			if saveErr != nil {
				return fmt.Errorf("save session: %w", saveErr)
			}
			fmt.Println("Resume this session with:")
			fmt.Println("  " + resumeCommand(os.Args[0], os.Getenv("KIKKA_LAUNCHER"), id, *noSandbox, *summaryModel))
			return nil
		}
	}
	return err
}

func loadAgents(dir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, ".AGENTS.md"))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("load .AGENTS.md: %w", err)
	}
	text := string(data)
	if strings.TrimSpace(text) == "" {
		return "", nil
	}
	return text, nil
}

func resumeCommand(executable, launcher, id string, noSandbox bool, summaryModel string) string {
	args := " --resume " + id
	if noSandbox {
		args += " --no-sandbox"
	}
	if summaryModel != "" {
		args += " --summary-model=" + shellQuote(summaryModel)
	}
	if launcher == "just" {
		return "just run" + args
	}
	return shellQuote(executable) + args
}

// Quote shell syntax while keeping common paths and model names readable.
func shellQuote(arg string) string {
	if strings.ContainsFunc(arg, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') &&
			(r < '0' || r > '9') && !strings.ContainsRune("_./-:", r)
	}) {
		return "'" + strings.ReplaceAll(arg, "'", "'\"'\"'") + "'"
	}
	return arg
}
