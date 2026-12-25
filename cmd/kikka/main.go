package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/krilor/kikka/internal/calllog"
	"github.com/krilor/kikka/internal/copilot"
	"github.com/krilor/kikka/internal/diagnostics"
	"github.com/krilor/kikka/internal/session"
	"github.com/krilor/kikka/internal/skills"
	"github.com/krilor/kikka/internal/tools"
	"github.com/krilor/kikka/internal/toolsummary"
	"github.com/krilor/kikka/internal/tui"
	"github.com/krilor/kikka/prompts"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "kikka:", err)
		os.Exit(1)
	}
}

func run() (err error) {
	model := flag.String("model", "gpt-6-luna", "model preselected in the picker")
	minionModel := flag.String("minion-model", "gpt-6-luna", "minion model preselected in the picker")
	system := flag.String("system", prompts.System().Body, "initial system message")
	logDir := flag.String("log-dir", calllog.DefaultDir(), "directory for structured logs")
	var level slog.Level
	flag.TextVar(&level, "log-level", slog.LevelInfo, "minimum log level: debug, info, warn, error")
	resume := flag.String("resume", "", "resume a saved session by ID")
	noSandbox := flag.Bool("no-sandbox", false, "omit the sandbox developer message (does not change sandboxing)")
	summaryModel := flag.String("summary-model", "", "enable tool call summaries using the specified local llama model")
	noProjectSkills := flag.Bool("no-project-skills", false, "skip discovering skills in the working directory")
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

	log, err := calllog.Open(*logDir, level)
	if err != nil {
		return fmt.Errorf("open log: %w", err)
	}
	defer func() {
		if closeErr := log.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close log: %w", closeErr))
		}
	}()

	logger := log.Slog()
	home, _ := os.UserHomeDir()
	project := "."
	if *noProjectSkills {
		project = ""
	}
	catalog, skillWarnings := skills.Discover(project, home)
	for _, diagnostic := range skillWarnings {
		logger.Warn("Skill discovery warning", "error", diagnostic)
	}

	executor := tools.Executor{}
	var lspStatus, currentDiagnostics func() string
	goDiagnostics, startErr := diagnostics.Start(context.Background(), ".")
	if startErr != nil {
		logger.Warn("Could not start Go diagnostics", "error", startErr)
		lspStatus = func() string { return fmt.Sprintf("LSP: gopls startup failed: %v", startErr) }
	} else if goDiagnostics != nil {
		defer goDiagnostics.Close()
		executor.Diagnostics = goDiagnostics
		lspStatus = goDiagnostics.Status
		currentDiagnostics = goDiagnostics.Current
	}

	summaryCtx, cancelSummaries := context.WithCancel(context.Background())
	defer cancelSummaries()
	final, err := tea.NewProgram(tui.New(tui.Config{
		Provider:        copilot.New(logger),
		SummarizeTool:   toolsummary.Local(summaryCtx, logger, *summaryModel),
		Log:             log,
		Model:           *model,
		MinionModel:     *minionModel,
		System:          *system,
		Agents:          agents,
		PrekConfig:      detectPrekConfig("."),
		Skills:          catalog,
		Resume:          saved,
		BashEnvironment: tools.DiscoverBashEnvironment(context.Background()),
		BashExecutor:    executor,
		LSPStatus:       lspStatus,
		Diagnostics:     currentDiagnostics,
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
			fmt.Println("  " + resumeCommand(os.Args[0], os.Getenv("KIKKA_LAUNCHER"), id, *noSandbox, *summaryModel, *noProjectSkills))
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

// detectPrekConfig checks whether the working directory can use prek for review.
func detectPrekConfig(dir string) string {
	if _, err := exec.LookPath("prek"); err != nil {
		return ""
	}
	for _, name := range []string{".pre-commit-config.yaml", ".pre-commit-config.yml"} {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.Mode().IsRegular() {
			return name
		}
	}
	return ""
}

func resumeCommand(executable, launcher, id string, noSandbox bool, summaryModel string, noProjectSkills bool) string {
	args := " --resume " + id
	if noSandbox {
		args += " --no-sandbox"
	}
	if summaryModel != "" {
		args += " --summary-model=" + shellQuote(summaryModel)
	}
	if noProjectSkills {
		args += " --no-project-skills"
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
