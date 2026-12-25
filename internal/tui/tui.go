// Package tui is the terminal interface of the harness.
package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/glamour/v2"
	"charm.land/lipgloss/v2"

	"github.com/krilor/kikka/internal/calllog"
	"github.com/krilor/kikka/internal/chat"
	"github.com/krilor/kikka/internal/minion"
	"github.com/krilor/kikka/internal/session"
	"github.com/krilor/kikka/internal/skills"
	"github.com/krilor/kikka/internal/tools"
	"github.com/krilor/kikka/prompts"
)

const helpText = `commands:
  /system [text]  show-and-edit the system message, or set it directly
  /tools          show tools available in this harness
  /lsp            show language server and tracked documents
  /diagnostics    show current diagnostics and offer to send them
  /skills         show which skills are enabled
  /edit N         edit message N (the number in brackets)
  /undo           remove the last message
  /retry          ask the model again (or run pending tool calls)
  /model [id]     choose a model, or switch to an ID
  /minions        focus the session tree (ctrl+g also works while busy)
  /clear          start a new session and choose both models
  /log            show the log file path
  /quit           exit
Assistant text starts expanded. Tool calls and results start collapsed and appear on separate rows.
Press ↑ from an empty composer to browse with ↑/↓ or pgup/pgdn. Space toggles a message, dd deletes, and i edits.
o/O opens a blank message below/above the selection; cc clears the selected message for editing.
New messages are inserted as user messages without sending a request. Tool calls and their results stay together.
Deleting a tool call or result removes the whole call/result group. Esc or ↓ past the newest message returns to composing.
Enter sends, ctrl+j inserts a newline, ctrl+r opens the slash-command palette, ctrl+l toggles logs, pgup/pgdn scroll, and ctrl+c quits.
Esc cancels a running request or command. The model's bash commands run automatically. Start a message with // to send a literal leading slash.`

// Config is what the TUI needs to run.
type Config struct {
	Provider        chat.Provider
	SummarizeTool   func(chat.FunctionCall) string // Optional, display-only.
	Log             *calllog.Logger
	Model           string
	MinionModel     string
	System          string
	Agents          string // Raw startup contents of .AGENTS.md.
	PrekConfig      string // Pre-commit config detected at startup with prek available.
	Skills          skills.Catalog
	Resume          *session.State
	BashEnvironment string // Startup snapshot of the shell environment.
	BashExecutor    tools.Executor
	LSPStatus       func() string // Optional, local diagnostics status.
	Diagnostics     func() string // Optional, current findings for tracked files.
	NoSandbox       bool          // Omit the sandbox developer message.
}

type editTarget int

const (
	editNone editTarget = iota
	editSystem
	editMessage
	insertMessage
)

type completionMsg struct {
	resp   chat.Response
	err    error
	timing chat.Timing
}

type waitTickMsg struct{ started time.Time }

type toolResultMsg struct {
	callID string
	output string
	timing chat.Timing
}

type toolSummaryMsg struct {
	call chat.FunctionCall
	text string
}

type modelsMsg struct {
	models []chat.Model
	err    error
}

type slashCommand struct {
	name        string
	description string
}

var slashCommands = []slashCommand{
	{"/help", "Show command help"},
	{"/system", "Show or edit the system message"},
	{"/tools", "Show tools available in this harness"},
	{"/lsp", "Show language server and tracked documents"},
	{"/diagnostics", "Show diagnostics and offer to send them"},
	{"/skills", "Show which skills are enabled"},
	{"/edit", "Edit a message by its number"},
	{"/undo", "Remove the last message"},
	{"/retry", "Ask the model again or run pending tool calls"},
	{"/model", "Choose or switch the main model"},
	{"/minions", "Focus the session tree"},
	{"/clear", "Start a new session and choose both models"},
	{"/log", "Show the log file path"},
	{"/quit", "Exit kikka"},
}

type model struct {
	cfg Config

	modelID       string
	minionModelID string
	minions       minionState
	minionPane    minionPane
	logs          logPane
	sidebar       sidebar
	system        string
	msgs          []chat.Item
	models        []chat.Model
	notes         []string
	systemTiming  chat.Timing
	usage         chat.Usage // Parent requests plus any usage restored from disk.
	draftStarted  time.Time

	searching    bool
	searchQuery  string
	searchCursor int

	diagnosticsToSend string // Frozen preview awaiting explicit confirmation.

	selected     int          // One-based row selection; zero focuses the composer.
	toggled      map[int]bool // Rows whose expansion differs from the default.
	messageLines []int        // Header line for each transcript row.
	pendingOp    string

	edit    editTarget
	editIdx int

	skillPicker skillPicker

	// The picker requires a main model and then a minion model.
	picking           bool
	pickingMinion     bool
	pickingAfterClear bool
	pickingMainOnly   bool
	modelsDone        bool
	modelsErr         error
	cursor            int

	busy         bool
	activity     string
	activeIntent chat.Intent // Intent of the parent tool call currently being handled.
	cancel       context.CancelFunc
	waitStarted  time.Time

	ta     textarea.Model
	vp     viewport.Model
	width  int
	height int

	markdown *glamour.TermRenderer
}

var (
	dim       = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	bold      = lipgloss.NewStyle().Bold(true)
	roleStyle = map[chat.Role]lipgloss.Style{
		chat.User:      lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("4")),
		chat.Assistant: lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("2")),
		toolRole:       lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("5")),
		chat.System:    lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("3")),
		chat.Developer: lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6")),
	}
	errStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
)

const toolRole chat.Role = "tool" // Transcript styling only.

// New creates the TUI model.
func New(cfg Config) tea.Model {
	ta := textarea.New()
	ta.ShowLineNumbers = false
	ta.SetVirtualCursor(true)
	ta.SetHeight(5)
	ta.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("ctrl+j", "alt+enter", "shift+enter"))
	ta.Focus()
	if cfg.MinionModel == "" {
		cfg.MinionModel = cfg.Model
	}
	m := &model{
		cfg:           cfg,
		modelID:       cfg.Model,
		minionModelID: cfg.MinionModel,
		system:        cfg.System,
		systemTiming:  chat.Timing{At: time.Now()},
		picking:       true,
		skillPicker:   newSkillPicker(cfg.Skills.List()),
		toggled:       make(map[int]bool),
		ta:            ta,
		vp:            viewport.New(),
	}
	if cfg.Resume != nil {
		m.modelID, m.system = cfg.Resume.Model, cfg.Resume.Instructions
		if cfg.Resume.MinionModel != "" {
			m.minionModelID = cfg.Resume.MinionModel
		}
		if m.minionModelID == "" {
			m.minionModelID = m.modelID
		}
		m.msgs = slices.Clone(cfg.Resume.Input)
		m.systemTiming = cfg.Resume.SystemTiming
		m.usage = cfg.Resume.Usage
		for i, usage := range cfg.Resume.InputUsage {
			if i >= 0 && i < len(m.msgs) {
				m.msgs[i].Usage = usage
			}
		}
		for i, timing := range cfg.Resume.InputTiming[:min(len(m.msgs), len(cfg.Resume.InputTiming))] {
			m.msgs[i].Timing = timing
		}
		for i, summary := range cfg.Resume.InputSummaries {
			if i >= 0 && i < len(m.msgs) && m.msgs[i].Type == chat.FunctionCallItem {
				m.msgs[i].Summary = summary
			}
		}
		m.ta.SetValue(cfg.Resume.Draft)
		if cfg.Resume.Draft != "" {
			m.draftStarted = time.Now()
		}
	}
	if cfg.PrekConfig != "" {
		cfg.Log.Slog().Info("Added final-review developer prompt after detecting prek", "tool", "prek", "config", cfg.PrekConfig)
	}
	if cfg.Agents != "" {
		cfg.Log.Slog().Info("Added project instructions developer prompt", "source", ".AGENTS.md")
	}
	return m
}

// Session returns the state to save after the program exits.
func (m *model) Session() session.State {
	if m.cancel != nil {
		m.cancel()
	}
	m.cancelMinions()
	state := session.State{Model: m.modelID, MinionModel: m.minionModelID, Instructions: m.system, Input: slices.Clone(m.msgs), SystemTiming: m.systemTiming, Usage: m.sessionUsage()}
	for i, item := range m.msgs {
		if item.Usage != (chat.Usage{}) {
			if state.InputUsage == nil {
				state.InputUsage = make(map[int]chat.Usage)
			}
			state.InputUsage[i] = item.Usage
			state.Input[i].Usage = chat.Usage{}
		}
		if item.Summary != "" {
			if state.InputSummaries == nil {
				state.InputSummaries = make(map[int]string)
			}
			state.InputSummaries[i] = item.Summary
			state.Input[i].Summary = ""
		}
		if !item.Timing.At.IsZero() {
			if state.InputTiming == nil {
				state.InputTiming = make([]chat.Timing, len(m.msgs))
			}
			state.InputTiming[i] = item.Timing
			state.Input[i].Timing = chat.Timing{}
		}
	}
	if m.edit == editNone {
		state.Draft = m.ta.Value()
	}
	return state
}

func (m *model) Init() tea.Cmd {
	return tea.Batch(textarea.Blink, m.loadModels, m.summarizeTools(m.msgs))
}

// Capture only the calls, not the mutable transcript, in background commands.
func (m *model) summarizeTools(items []chat.Item) tea.Cmd {
	summarize := m.cfg.SummarizeTool
	if summarize == nil {
		return nil
	}
	var cmds []tea.Cmd
	for _, item := range items {
		if item.Type == chat.FunctionCallItem && item.Summary == "" {
			call := item.Call()
			cmds = append(cmds, func() tea.Msg {
				return toolSummaryMsg{call, summarize(call)}
			})
		}
	}
	return tea.Sequence(cmds...)
}

func (m *model) loadModels() tea.Msg {
	models, err := m.cfg.Provider.Models(context.Background())
	return modelsMsg{models, err}
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		oldWidth := m.paneWidth()
		m.width, m.height = msg.Width, msg.Height
		if width := m.paneWidth(); width != oldWidth && width > 0 {
			// An unavailable style leaves the plain-text transcript usable.
			m.markdown, _ = glamour.NewTermRenderer(
				glamour.WithEnvironmentConfig(),
				glamour.WithWordWrap(width),
			)
		}
		m.layout()
		m.refresh()
		if m.minionPane.active != nil {
			m.refreshMinionTranscript()
		}
		if m.logs.open {
			m.refreshLogs()
		}
		return m, nil

	case logTickMsg:
		if m.logs.open && msg.generation == m.logs.generation {
			m.refreshLogs()
			return m, logTick(m.logs.generation)
		}
		return m, nil

	case modelsMsg:
		m.modelsDone, m.modelsErr, m.models = true, msg.err, msg.models
		m.cursor = m.firstSelectable()
		if msg.err != nil {
			m.cfg.Log.Slog().Error("Could not load the model list; see the model picker for details")
		}
		return m, nil

	case waitTickMsg:
		if !m.waitStarted.IsZero() && msg.started.Equal(m.waitStarted) {
			return m, waitTick(m.waitStarted)
		}
		return m, nil

	case completionMsg:
		m.finishWait()
		m.usage.Add(msg.resp.Usage)
		if msg.err == nil && (msg.resp.Status == "" || msg.resp.Status == "completed") &&
			m.minions.lazy && len(chat.Pending(msg.resp.Output)) == 0 {
			if len(m.minions.running)+len(m.minions.ready) > 0 {
				return m, m.joinMinions()
			}
			m.minions.lazy = false
		}
		start := len(m.msgs)
		if msg.err != nil {
			if errors.Is(msg.err, context.Canceled) {
				m.cfg.Log.Slog().Debug("Model request canceled")
			} else {
				m.cfg.Log.Slog().Error("Model request failed; see the transcript for details", "model", m.modelID)
			}
			m.note(errStyle.Render("error: "+msg.err.Error()) + usageLabel(msg.resp.Usage) + timingLabel(msg.timing))
		} else {
			m.msgs = msg.resp.AppendOutput(m.msgs, msg.timing)
			for _, item := range m.msgs[start:] {
				if item.Type == chat.FunctionCallItem {
					m.debugTimed(msg.timing, "tool_call", item)
				}
			}
			if status := msg.resp.Status; status != "" && status != "completed" {
				m.cfg.Log.Slog().Warn("Model response did not complete", "model", m.modelID, "status", status)
				if details := msg.resp.IncompleteDetails; details != nil && details.Reason != "" {
					status += ": " + details.Reason
				}
				note := dim.Render("response " + status)
				if len(m.msgs) == start {
					note += usageLabel(msg.resp.Usage)
				}
				m.note(note + timingLabel(msg.timing))
			}
		}
		m.refresh()
		summary := m.summarizeTools(m.msgs[start:])
		if msg.err != nil || len(chat.Pending(m.msgs)) == 0 {
			m.minions.lazy = false
			return m, summary
		}
		return m, tea.Batch(m.advance(), summary)

	case toolSummaryMsg:
		if msg.text == "" {
			return m, nil
		}
		changed := false
		for i, item := range m.msgs {
			if item.Type == chat.FunctionCallItem && item.Call() == msg.call && item.Summary != msg.text {
				m.msgs[i].Summary = msg.text
				changed = true
			}
		}
		if changed {
			atBottom := m.vp.AtBottom()
			m.renderTranscript()
			if m.selected != 0 {
				m.vp.EnsureVisible(m.messageLines[m.selected-1], 0, 0)
			} else if atBottom {
				m.vp.GotoBottom()
			}
		}
		return m, nil

	case minionResultMsg:
		return m, m.receiveMinionResult(msg)

	case minionProgressMsg:
		if m.minionPane.active == msg.worker {
			m.refreshMinionTranscript()
		}
		if !msg.closed {
			return m, watchMinion(msg.worker)
		}
		return m, nil

	case toolResultMsg:
		return m, m.receiveToolResult(msg)

	case tea.KeyPressMsg:
		if msg.String() == "ctrl+l" {
			return m, m.toggleLogs()
		}
		if m.logs.open {
			return m, m.logsKey(msg.String())
		}
		if m.diagnosticsToSend != "" {
			return m, m.diagnosticsKey(msg.String())
		}
		if m.sidebar.focused {
			return m, m.sidebarKey(msg.String())
		}
		if m.minionPane.active != nil {
			return m, m.minionKey(msg.String())
		}
		if m.searching {
			return m.paletteKey(msg)
		}
		if m.skillPicker.active {
			return m, m.skillPicker.key(msg.String(), m.height)
		}
		if m.picking {
			return m.pick(msg.String())
		}
		pendingOp := m.pendingOp
		m.pendingOp = ""
		switch msg.String() {
		case "ctrl+g":
			m.focusSidebar()
			return m, nil
		case "ctrl+r":
			if !m.busy && m.edit == editNone {
				m.searching, m.searchQuery, m.searchCursor = true, "", 0
				if m.selected != 0 {
					return m, m.focusComposer()
				}
			}
			return m, nil
		case "ctrl+c":
			return m, m.quit()
		case "esc":
			if m.busy {
				if m.cancel != nil {
					m.cancel()
				}
				m.cancelMinions()
			} else if m.edit != editNone {
				m.edit = editNone
				m.resetComposer()
				m.refresh()
			} else if m.selected != 0 {
				return m, m.focusComposer()
			} else {
				m.cancelMinions()
			}
			return m, nil
		case "pgup":
			m.pageTranscript(-1)
			return m, nil
		case "pgdown":
			m.pageTranscript(1)
			return m, nil
		case "enter":
			if m.busy || m.selected != 0 {
				return m, nil
			}
			return m.submit()
		}
		if m.selected != 0 {
			return m, m.transcriptKey(msg.String(), pendingOp)
		}
		if msg.String() == "up" && m.edit == editNone && m.ta.Value() == "" && len(m.msgs) != 0 {
			m.selected = len(m.msgs)
			m.ta.Blur()
			m.refresh()
			return m, nil
		}
	}

	if m.sidebar.focused || m.minionPane.active != nil || m.diagnosticsToSend != "" {
		return m, nil
	}
	var cmd tea.Cmd
	before := m.ta.Value()
	m.ta, cmd = m.ta.Update(msg)
	if after := m.ta.Value(); after == "" {
		m.draftStarted = time.Time{}
	} else if after != before && m.draftStarted.IsZero() {
		m.draftStarted = time.Now()
	}
	cmds = append(cmds, cmd)
	return m, tea.Batch(cmds...)
}

func (m *model) quit() tea.Cmd {
	m.cancelMinions()
	if m.cancel != nil {
		m.cancel()
	}
	return tea.Quit
}

func (m *model) receiveToolResult(msg toolResultMsg) tea.Cmd {
	m.finishWait()
	item := chat.ToolResult(msg.callID, msg.output)
	item.Timing = msg.timing
	m.msgs = append(m.msgs, item)
	m.debugTimed(msg.timing, "tool_result", map[string]any{"call_id": msg.callID, "output": msg.output})
	m.refresh()
	return m.advance()
}

func (m *model) pageTranscript(direction int) {
	oldTop := m.vp.YOffset()
	m.vp.SetYOffset(oldTop + direction*m.vp.Height())
	if m.selected == 0 {
		return
	}
	top := m.vp.YOffset()
	previous := m.selected
	if top == oldTop {
		if direction < 0 {
			m.selected = 1
		} else {
			m.selected = len(m.msgs)
		}
	} else {
		// Select the first header on the new page. Pages inside long expanded
		// messages may have no headers; keep scrolling without snapping back.
		i, _ := slices.BinarySearch(m.messageLines, top)
		if i == len(m.messageLines) || m.messageLines[i] >= top+m.vp.Height() {
			return
		}
		m.selected = i + 1
	}
	if m.selected != previous {
		m.renderTranscript()
	}
}

func (m *model) focusComposer() tea.Cmd {
	m.selected = 0
	m.refresh()
	return m.ta.Focus()
}

func (m *model) transcriptKey(k, pendingOp string) tea.Cmd {
	i := m.selected - 1
	editable := isEditable(m.msgs[i])
	switch k {
	case "up":
		m.selected = max(1, m.selected-1)
	case "down":
		if m.selected == len(m.msgs) {
			return m.focusComposer()
		}
		m.selected++
	case "space":
		if !collapsible(m.msgs[i]) {
			return nil
		}
		if m.toggled[i] {
			delete(m.toggled, i)
		} else {
			m.toggled[i] = true
		}
		if m.isExpanded(i) {
			m.renderTranscript()
			m.vp.SetYOffset(m.messageLines[m.selected-1])
			return nil
		}
	case "i":
		if m.busy || !editable {
			return nil
		}
		m.editMessage(i)
		return m.focusComposer()
	case "o", "O":
		if m.busy {
			return nil
		}
		start, end := m.messageGroup(i)
		m.edit, m.editIdx = insertMessage, start
		if k == "o" {
			m.editIdx = end
		}
		m.resetComposer()
		return m.focusComposer()
	case "c", "d":
		if m.busy || (k == "c" && !editable) {
			return nil
		}
		if pendingOp != k {
			m.pendingOp = k
			return nil
		}
		if k == "c" {
			m.edit, m.editIdx = editMessage, i
			m.resetComposer()
			return m.focusComposer()
		}
		start, end := m.messageGroup(i)
		for j := start; j < end; j++ {
			m.cfg.Log.Slog().Debug("message_delete", "index", j+1, "message", m.msgs[j])
		}
		m.removeMessages(start, end)
		if len(m.msgs) == 0 {
			return m.focusComposer()
		}
		m.selected = min(start+1, len(m.msgs))
	default:
		return nil
	}
	m.refresh()
	return nil
}

// Keep function calls and their results together when inserting or deleting.
// A Responses reply may interleave other output items between parallel calls.
func (m *model) messageGroup(i int) (start, end int) {
	if m.msgs[i].Type != chat.FunctionCallItem && m.msgs[i].Type != chat.FunctionCallOutput {
		return i, i + 1
	}
	start, end = i, i+1
	for start > 0 && m.msgs[start-1].Type == chat.FunctionCallOutput {
		start--
	}
	for end < len(m.msgs) && m.msgs[end].Type == chat.FunctionCallOutput {
		end++
	}
	// Find the first call in this batch (after the previous results or user
	// message), without absorbing any preamble before the first call.
	for j := start; j > 0; {
		j--
		item := m.msgs[j]
		if item.Type == chat.FunctionCallOutput || (item.Type == chat.Message && item.Role != chat.Assistant) {
			break
		}
		if item.Type == chat.FunctionCallItem {
			start = j
		}
	}
	if m.msgs[end-1].Type == chat.FunctionCallOutput {
		return start, end
	}
	for j := end; j < len(m.msgs); j++ {
		item := m.msgs[j]
		if item.Type == chat.Message && item.Role != chat.Assistant {
			break
		}
		if item.Type == chat.FunctionCallOutput {
			end = j + 1
			for end < len(m.msgs) && m.msgs[end].Type == chat.FunctionCallOutput {
				end++
			}
			break
		}
		if item.Type == chat.FunctionCallItem {
			end = j + 1
		}
	}
	return start, end
}

func (m *model) removeMessages(start, end int) {
	m.msgs = slices.Delete(m.msgs, start, end)
	m.shiftToggles(start, end, 0)
}

// shiftToggles updates row state after replacing [start, end) with count messages.
func (m *model) shiftToggles(start, end, count int) {
	next := make(map[int]bool, len(m.toggled))
	for i := range m.toggled {
		switch {
		case i >= end:
			i += count - (end - start)
		case i >= start:
			continue
		}
		next[i] = true
	}
	m.toggled = next
}

func (m *model) editMessage(i int) {
	m.edit, m.editIdx = editMessage, i
	m.draftStarted = time.Time{}
	m.ta.SetValue(m.msgs[i].Text())
	m.ta.CursorEnd()
}

// fuzzyScore returns a subsequence score, favoring contiguous and early matches.
func fuzzyScore(query, candidate string) (int, bool) {
	q, c := []rune(strings.ToLower(query)), []rune(strings.ToLower(candidate))
	if len(q) == 0 {
		return 0, true
	}
	qi, score, previous := 0, 0, -2
	for i, r := range c {
		if qi < len(q) && r == q[qi] {
			score += 10
			if i == previous+1 {
				score += 8
			}
			if i == 0 || c[i-1] == ' ' || c[i-1] == '/' {
				score += 5
			}
			score -= i / 10
			previous = i
			qi++
		}
	}
	return score, qi == len(q)
}

func (m *model) matchingSlashCommands() []slashCommand {
	type match struct {
		command slashCommand
		score   int
	}
	matches := make([]match, 0, len(slashCommands))
	for _, command := range slashCommands {
		if score, ok := fuzzyScore(m.searchQuery, command.name); ok {
			matches = append(matches, match{command, score})
		}
	}
	slices.SortStableFunc(matches, func(a, b match) int { return b.score - a.score })
	out := make([]slashCommand, len(matches))
	for i := range matches {
		out[i] = matches[i].command
	}
	return out
}

func (m *model) paletteKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.searching = false
	case "ctrl+c":
		m.searching = false
		return m, tea.Quit
	case "up":
		m.searchCursor = max(m.searchCursor-1, 0)
	case "down":
		m.searchCursor = min(m.searchCursor+1, max(len(m.matchingSlashCommands())-1, 0))
	case "enter":
		matches := m.matchingSlashCommands()
		if len(matches) > 0 && m.searchCursor < len(matches) {
			return m, m.chooseSlashCommand(matches[m.searchCursor])
		}
	case "backspace", "ctrl+h":
		if len(m.searchQuery) > 0 {
			runes := []rune(m.searchQuery)
			m.searchQuery = string(runes[:len(runes)-1])
			m.searchCursor = 0
		}
	default:
		if msg.Text != "" {
			m.searchQuery += msg.Text
			m.searchCursor = 0
		}
	}
	return m, nil
}

func (m *model) chooseSlashCommand(command slashCommand) tea.Cmd {
	m.searching = false
	// These commands require a value; insert the command prefix for the user.
	if command.name == "/edit" {
		m.ta.SetValue(command.name + " ")
		m.draftStarted = time.Now()
		m.ta.CursorEnd()
		return nil
	}
	_, cmd := m.command(command.name)
	return cmd
}

func (m *model) paletteView() string {
	var b strings.Builder
	b.WriteString(bold.Render("Slash commands"))
	b.WriteByte('\n')
	b.WriteString(dim.Render("Type to fuzzy-search · ↑/↓ select · enter run · esc cancel"))
	b.WriteString("\n\n")
	b.WriteString("Search: ")
	b.WriteString(m.searchQuery)
	b.WriteString("▏\n\n")
	matches := m.matchingSlashCommands()
	if len(matches) == 0 {
		b.WriteString(dim.Render("No matching commands"))
		b.WriteByte('\n')
	} else {
		rows := max(m.height-7, 1)
		start := max(min(m.searchCursor-rows/2, len(matches)-rows), 0)
		for i := start; i < min(start+rows, len(matches)); i++ {
			command := matches[i]
			if i == m.searchCursor {
				b.WriteString(roleStyle[chat.User].Render("> " + command.name))
			} else {
				b.WriteString("  ")
				b.WriteString(command.name)
			}
			b.WriteString(dim.Render("  " + command.description))
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// pick handles a key press in the model picker.
func (m *model) pick(k string) (tea.Model, tea.Cmd) {
	switch k {
	case "ctrl+c", "esc", "q":
		return m, tea.Quit
	case "up", "k":
		m.moveCursor(-1)
	case "down", "j":
		m.moveCursor(1)
	case "enter":
		switch {
		case !m.modelsDone:
		case m.modelsErr != nil:
			// Without a model list the configured model is used unchecked.
			m.finishPick(m.modelPreference())
		case m.cursor < len(m.models) && m.models[m.cursor].Selectable:
			m.finishPick(m.models[m.cursor].ID)
		}
	}
	return m, nil
}

func (m *model) modelPreference() string {
	if m.pickingMinion {
		return m.minionModelID
	}
	return m.modelID
}

// firstSelectable returns the index of the configured model if it can be
// selected, else of the first selectable model.
func (m *model) firstSelectable() int {
	for i, mo := range m.models {
		if mo.ID == m.modelPreference() && mo.Selectable {
			return i
		}
	}
	return max(slices.IndexFunc(m.models, func(mo chat.Model) bool { return mo.Selectable }), 0)
}

// moveCursor moves to the next selectable model in direction dir, staying put
// when there is none.
func (m *model) moveCursor(dir int) {
	for i := m.cursor + dir; i >= 0 && i < len(m.models); i += dir {
		if m.models[i].Selectable {
			m.cursor = i
			return
		}
	}
}

func modelCostPrice(value string) string {
	if value == "" || strings.EqualFold(value, "Not applicable") {
		return "—"
	}
	return value
}

func (m *model) hasModelCosts() bool {
	return slices.ContainsFunc(m.models, func(mo chat.Model) bool { return mo.Cost != nil })
}

func (m *model) modelCostWidths() (int, [4]int) {
	modelWidth := len("Model")
	labels := [4]string{"Input", "Output", "Cache write", "Cache use"}
	widths := [4]int{}
	for i, label := range labels {
		widths[i] = len(label)
	}
	for _, mo := range m.models {
		modelWidth = max(modelWidth, len(mo.ID))
		if mo.Cost == nil {
			continue
		}
		values := modelCostValues(mo.Cost)
		for i, value := range values {
			widths[i] = max(widths[i], len(value))
		}
	}
	return modelWidth, widths
}

func (m *model) modelCostHeader() string {
	modelWidth, widths := m.modelCostWidths()
	var b strings.Builder
	fmt.Fprintf(&b, "  %-*s", modelWidth, "Model")
	for i, label := range [4]string{"Input", "Output", "Cache write", "Cache use"} {
		fmt.Fprintf(&b, "  %*s", widths[i], label)
	}
	return dim.Render(b.String())
}

func (m *model) modelRow(i int) string {
	mo := m.models[i]
	detail := mo.Note
	if len(mo.Endpoints) > 0 {
		detail = strings.Join(mo.Endpoints, ", ")
		if mo.Note != "" {
			detail += " · " + mo.Note
		}
	}
	var id string
	switch {
	case i == m.cursor:
		id = "> " + mo.ID
	case mo.Selectable:
		id = "  " + mo.ID
	default:
		id = "  " + mo.ID
	}
	var b strings.Builder
	if i == m.cursor {
		b.WriteString(roleStyle[chat.User].Render(id))
	} else if !mo.Selectable {
		b.WriteString(dim.Render(id))
	} else {
		b.WriteString(id)
	}
	if m.hasModelCosts() {
		modelWidth, widths := m.modelCostWidths()
		ranges := m.modelCostRanges()
		b.WriteString(strings.Repeat(" ", max(modelWidth+2-len(id), 0)))
		for n, value := range modelCostValues(mo.Cost) {
			b.WriteString("  ")
			b.WriteString(renderModelCostCell(value, widths[n], ranges[n], mo.Selectable))
		}
	}
	if detail != "" {
		b.WriteString(dim.Render("  " + detail))
	}
	return b.String()
}

func (m *model) finishPick(id string) {
	if !m.pickingMinion {
		m.modelID = id
		m.cfg.Log.Slog().Info("Selected main model", "model", id)
		if m.pickingMainOnly {
			m.picking, m.pickingMainOnly = false, false
			m.refresh()
			return
		}
		m.pickingMinion = true
		m.cursor = m.firstSelectable()
		return
	}
	m.minionModelID, m.picking, m.pickingMinion, m.pickingAfterClear = id, false, false, false
	m.cfg.Log.Slog().Info("Selected minion model", "model", id)
	m.refresh()
}

func (m *model) pickerView() string {
	var b strings.Builder
	title := "Select the main model"
	if m.pickingMinion {
		title = "Select the minion model (choose a faster, cheaper model)"
	}
	if m.pickingAfterClear {
		title = "New session · " + title
	}
	b.WriteString(bold.Render(title))
	b.WriteString(dim.Render(" (only models served by /chat/completions or /responses can be selected)"))
	b.WriteString("\n\n")
	switch {
	case !m.modelsDone:
		b.WriteString(dim.Render("loading models…"))
		b.WriteByte('\n')
	case m.modelsErr != nil:
		b.WriteString(errStyle.Render("could not list models: " + m.modelsErr.Error()))
		b.WriteString("\n\n")
		b.WriteString("enter uses ")
		b.WriteString(m.modelPreference())
		b.WriteString(" without checking it\n")
	case !slices.ContainsFunc(m.models, func(mo chat.Model) bool { return mo.Selectable }):
		b.WriteString(errStyle.Render("no models available through /chat/completions or /responses"))
		b.WriteByte('\n')
	default:
		// Scroll a window of rows around the cursor.
		rows := max(m.height-5, 5)
		start := max(min(m.cursor-rows/2, len(m.models)-rows), 0)
		if m.hasModelCosts() {
			b.WriteString(dim.Render("Prices per 1M tokens; default tier shown for tiered models"))
			b.WriteByte('\n')
			b.WriteString(m.modelCostHeader())
			b.WriteByte('\n')
		}
		for i := start; i < min(start+rows, len(m.models)); i++ {
			b.WriteString(m.modelRow(i))
			b.WriteByte('\n')
		}
	}
	b.WriteByte('\n')
	b.WriteString(dim.Render("↑/↓ move · enter select · esc quit"))
	return b.String()
}

func (m *model) note(s string) { m.notes = append(m.notes, s) }

func (m *model) resetComposer() {
	m.ta.Reset()
	m.draftStarted = time.Time{}
}

func finished(start time.Time) chat.Timing {
	at := time.Now()
	if start.IsZero() {
		start = at
	}
	return chat.Timing{At: at, Elapsed: at.Sub(start)}
}

func (m *model) debugTimed(timing chat.Timing, kind string, data any) {
	if timing.At.IsZero() {
		m.cfg.Log.Slog().Debug(kind, "data", data)
		return
	}
	m.cfg.Log.Slog().Debug(kind, "data", data, "duration_ms", timing.Elapsed.Milliseconds())
}

// submit handles the editor content according to the current mode.
func (m *model) submit() (tea.Model, tea.Cmd) {
	text := strings.TrimRight(m.ta.Value(), " \t\r\n")
	m.notes = nil

	switch {
	case m.edit == editSystem:
		m.system = text
		m.systemTiming = finished(m.draftStarted)
		m.debugTimed(m.systemTiming, "system_set", text)
		m.edit = editNone
	case m.edit == editMessage:
		item := m.msgs[m.editIdx]
		if item.Type == chat.FunctionCallOutput {
			m.msgs[m.editIdx] = chat.ToolResult(item.CallID, text)
		} else {
			m.msgs[m.editIdx] = chat.TextMessage(item.Role, text)
		}
		m.msgs[m.editIdx].Timing = item.Timing
		m.msgs[m.editIdx].Usage = item.Usage
		m.debugTimed(finished(m.draftStarted), "message_edit", map[string]any{"index": m.editIdx + 1, "content": text})
		m.edit = editNone
	case m.edit == insertMessage:
		if text == "" {
			return m, nil
		}
		m.shiftToggles(m.editIdx, m.editIdx, 1)
		msg := chat.TextMessage(chat.User, text)
		msg.Timing = finished(m.draftStarted)
		m.msgs = slices.Insert(m.msgs, m.editIdx, msg)
		m.debugTimed(msg.Timing, "message_insert", map[string]any{"index": m.editIdx + 1, "message": msg})
		m.edit = editNone
	case strings.HasPrefix(text, "/") && !strings.HasPrefix(text, "//"):
		return m.command(text)
	default:
		text = strings.TrimPrefix(text, "/")
		if text == "" {
			return m, nil
		}
		return m, m.sendUserMessage(text)
	}
	m.resetComposer()
	m.refresh()
	return m, nil
}

func (m *model) sendUserMessage(text string) tea.Cmd {
	if len(chat.Pending(m.msgs)) > 0 {
		m.note(errStyle.Render("tool calls are pending: /retry runs them, /undo drops them"))
		m.refresh()
		return nil
	}
	item := chat.TextMessage(chat.User, text)
	item.Timing = finished(m.draftStarted)
	m.msgs = append(m.msgs, item)
	m.debugTimed(item.Timing, "user_message", text)
	m.resetComposer()
	m.refresh()
	return m.send()
}

func (m *model) command(line string) (tea.Model, tea.Cmd) {
	name, arg, _ := strings.Cut(line, " ")
	arg = strings.TrimSpace(arg)
	draftStarted := m.draftStarted
	m.resetComposer()

	switch name {
	case "/quit", "/exit":
		return m, tea.Quit
	case "/help":
		m.note(helpText)
	case "/tools":
		m.note(formatTools(m.toolDefinitions()))
	case "/lsp":
		if m.cfg.LSPStatus == nil {
			m.note("LSP: gopls not running (requires gopls on PATH and a go.mod at startup)")
		} else {
			m.note(m.cfg.LSPStatus())
		}
	case "/diagnostics":
		m.previewDiagnostics()
	case "/skills":
		m.listSkills()
	case "/log":
		if m.cfg.Log == nil {
			m.note("logging is disabled")
		} else {
			m.note("log: " + m.cfg.Log.Path())
		}
	case "/system":
		if arg == "" {
			m.edit = editSystem
			m.ta.SetValue(m.system)
		} else {
			m.system = arg
			m.systemTiming = finished(draftStarted)
			m.debugTimed(m.systemTiming, "system_set", arg)
		}
	case "/edit":
		n, err := strconv.Atoi(arg)
		if err != nil || n < 1 || n > len(m.msgs) {
			m.note(errStyle.Render("usage: /edit N, where N is a message number"))
			break
		}
		if !isEditable(m.msgs[n-1]) {
			m.note(errStyle.Render("only message and tool result rows can be edited"))
			break
		}
		m.editMessage(n - 1)
	case "/undo":
		if len(m.msgs) == 0 {
			m.note("nothing to undo")
			break
		}
		last := m.msgs[len(m.msgs)-1]
		m.removeMessages(len(m.msgs)-1, len(m.msgs))
		m.cfg.Log.Slog().Debug("undo", "item", last)
	case "/retry":
		if len(chat.Pending(m.msgs)) == 0 {
			// Regenerate the whole last reply, including its reasoning or other
			// output items. A user message or tool result is an input boundary.
			end := len(m.msgs)
			start := end
			for start > 0 {
				item := m.msgs[start-1]
				if item.Type == chat.FunctionCallOutput || (item.Type == chat.Message && item.Role != chat.Assistant) {
					break
				}
				start--
			}
			for _, item := range m.msgs[start:end] {
				m.cfg.Log.Slog().Debug("undo", "item", item)
			}
			m.removeMessages(start, end)
		}
		if len(m.msgs) == 0 {
			m.note(errStyle.Render("nothing to retry"))
			break
		}
		m.refresh()
		return m, m.advance()
	case "/minions":
		m.focusSidebar()
	case "/clear":
		if m.busy {
			m.note(errStyle.Render("cannot clear while a request or command is running"))
			break
		}
		m.cancelMinions()
		m.minions.running, m.minions.ready, m.minions.sessions = nil, nil, nil
		clearedCount := len(m.msgs)
		m.usage = chat.Usage{}
		m.msgs = nil
		m.notes = nil
		m.toggled = make(map[int]bool)
		m.selected = 0
		m.pendingOp = ""
		m.edit = editNone
		m.systemTiming = chat.Timing{At: time.Now()}
		m.resetComposer()
		m.picking, m.pickingMinion, m.pickingAfterClear = true, false, true
		m.cursor = m.firstSelectable()
		if m.cfg.Log != nil {
			m.cfg.Log.Slog().Info("Cleared session", "model", m.modelID, "messages", clearedCount)
		}
		m.refresh()
		return m, nil
	case "/model":
		switch {
		case arg == "":
			m.picking, m.pickingMinion, m.pickingMainOnly = true, false, true
			m.cursor = m.firstSelectable()
		case !slices.ContainsFunc(m.models, func(mo chat.Model) bool { return mo.ID == arg && mo.Selectable }):
			m.note(errStyle.Render("unknown model " + arg + "; see /model"))
		default:
			m.modelID = arg
			m.cfg.Log.Slog().Info("Selected main model", "model", arg)
		}
	default:
		m.note(errStyle.Render("unknown command " + name + "; see /help"))
	}
	m.refresh()
	return m, nil
}

func (m *model) toolDefinitions() []chat.ToolDef {
	return append(m.bashDefinitions(), minion.Definition())
}

func (m *model) bashDefinitions() []chat.ToolDef {
	return chat.ToolDefinitions(m.cfg.BashEnvironment)
}

// formatTools describes the tools registered by the harness, including their input schema.
func formatTools(defs []chat.ToolDef) string {
	if len(defs) == 0 {
		return "No tools are available in this harness."
	}
	var b strings.Builder
	b.WriteString("Tools available in this harness:\n")
	for i, def := range defs {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%s (%s)\n%s\n", def.Name, def.Type, def.Description)
		if len(def.Parameters) > 0 {
			var schema any
			if json.Unmarshal(def.Parameters, &schema) == nil {
				if pretty, err := json.MarshalIndent(schema, "  ", "  "); err == nil {
					b.WriteString("  Parameters:\n  ")
					b.WriteString(strings.ReplaceAll(string(pretty), "\n", "\n  "))
					b.WriteByte('\n')
				}
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// advance runs the next pending tool call, or asks the model when there is none.
func (m *model) advance() tea.Cmd {
	pending := chat.Pending(m.msgs)
	if len(pending) == 0 {
		return m.send()
	}
	tc := pending[0]
	m.activeIntent = tc.Intent()
	if tc.Name == minion.Tool {
		return m.startMinion(tc)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.busy, m.cancel, m.activity = true, cancel, "running "+tc.Name
	m.waitStarted = time.Now()
	executor := m.cfg.BashExecutor
	return tea.Batch(func() tea.Msg {
		start := time.Now()
		output := executor.Execute(ctx, tc)
		return toolResultMsg{callID: tc.CallID, output: output, timing: finished(start)}
	}, waitTick(m.waitStarted))
}

// waitTick redraws the status once a second without rerendering the transcript.
func waitTick(started time.Time) tea.Cmd {
	delay := time.Second - time.Since(started)%time.Second
	return tea.Tick(delay, func(time.Time) tea.Msg { return waitTickMsg{started: started} })
}

func (m *model) finishWait() {
	if m.cancel != nil {
		m.cancel()
	}
	m.busy, m.cancel, m.activeIntent = false, nil, ""
	m.waitStarted = time.Time{}
}

// request builds the shared request setup for both the parent and minions.
func (m *model) developerMessages() []chat.Item {
	return m.developerMessagesFor(m.system, m.systemTiming)
}

func (m *model) developerMessagesFor(system string, systemTiming chat.Timing) []chat.Item {
	var messages []chat.Item
	if system != "" {
		message := chat.DeveloperMessage(prompts.System().Type, "", system)
		message.Timing = systemTiming
		messages = append(messages, message)
	}
	if !m.cfg.NoSandbox {
		sandbox := prompts.Sandbox()
		messages = append(messages, chat.DeveloperMessage(sandbox.Type, "", sandbox.Body))
	}
	if m.cfg.Agents != "" {
		section := `<section-agent-md>` + "\n" +
			strings.TrimSuffix(m.cfg.Agents, "\n") + "\n</section-agent-md>"
		messages = append(messages, chat.DeveloperMessage("project-instructions", ".AGENTS.md", section))
	}
	if m.cfg.PrekConfig != "" {
		messages = append(messages, chat.DeveloperMessage("final-review", "",
			"After changing files, run `prek run --files $(git diff --name-only HEAD; git ls-files -o --exclude-standard) --hide-status passed --hide-status skipped` as a final review step before responding."))
	}
	if catalog := m.skillPicker.prompt(); catalog != "" {
		messages = append(messages, chat.DeveloperMessage("available-skills", "", catalog))
	}
	return messages
}

func (m *model) request(modelID string, input []chat.Item, defs []chat.ToolDef) chat.Request {
	return chat.Request{
		Model:   modelID,
		Input:   chat.EnsureDeveloperContext(append(m.developerMessages(), input...)),
		Tools:   defs,
		Include: []string{"reasoning.encrypted_content"},
	}
}

// send starts a model call for the current history.
func (m *model) send() tea.Cmd {
	m.activeIntent = ""
	m.deliverMinionResults()
	ctx, cancel := context.WithCancel(context.Background())
	m.busy, m.cancel, m.activity = true, cancel, "waiting for "+m.modelID
	m.waitStarted = time.Now()
	req := m.request(m.modelID, slices.Clone(m.msgs), m.toolDefinitions())
	return tea.Batch(func() tea.Msg {
		start := time.Now()
		resp, err := m.cfg.Provider.Complete(ctx, req)
		return completionMsg{resp: resp, err: err, timing: finished(start)}
	}, waitTick(m.waitStarted))
}

func (m *model) layout() {
	m.ta.SetWidth(m.paneWidth())
	m.vp.SetWidth(m.paneWidth())
	// Reserve room for the header, status, composer, and wrapped key hints.
	m.vp.SetHeight(max(m.height-m.ta.Height()-2-lipgloss.Height(m.keyHints()), 1))
}

func (m *model) renderTranscript() {
	text, lines := m.transcript()
	m.messageLines = lines
	m.vp.SetContent(text)
}

func (m *model) refresh() {
	m.renderTranscript()
	if m.selected == 0 {
		m.vp.GotoBottom()
	} else {
		m.vp.EnsureVisible(m.messageLines[m.selected-1], 0, 0)
	}
}

func isEditable(item chat.Item) bool {
	return item.Type == chat.Message || item.Type == chat.FunctionCallOutput
}

func collapsible(item chat.Item) bool {
	return item.Type != chat.Message || item.Role == chat.Assistant
}

func (m *model) isExpanded(i int) bool {
	msg := m.msgs[i]
	defaultExpanded := msg.Type == chat.Message && msg.Role == chat.Assistant
	return defaultExpanded != m.toggled[i]
}

func messageType(item chat.Item) string {
	switch item.Type {
	case chat.FunctionCallItem:
		if item.Name != "" {
			return "tool call (" + item.Name + ")"
		}
		return "tool call"
	case chat.FunctionCallOutput:
		return "tool result"
	case chat.Message:
		return string(item.Role)
	default:
		return item.Type
	}
}

func messageLabel(number int, msg chat.Item) string {
	label := fmt.Sprintf("[%d] %s", number, messageType(msg))
	if msg.Type == chat.FunctionCallItem {
		call := msg.Call()
		if intent := call.Intent(); intent != "" {
			label += " [" + string(intent) + "]"
		}
		if call.Name == minion.Tool {
			var args struct {
				Mode string `json:"mode"`
			}
			if json.Unmarshal([]byte(call.Arguments), &args) == nil && args.Mode != "" {
				label += " [" + args.Mode + "]"
			}
		}
	}
	if msg.CallID != "" && (msg.Type == chat.FunctionCallItem || msg.Type == chat.FunctionCallOutput) {
		callID := []rune(msg.CallID)
		if len(callID) > 6 {
			callID = callID[len(callID)-6:]
		}
		label += " [id: " + string(callID) + "]"
	}
	return label
}

func itemRole(item chat.Item) chat.Role {
	if item.Type == chat.Message {
		return item.Role
	}
	if item.Type == chat.FunctionCallOutput {
		return toolRole
	}
	return chat.Assistant
}

func timingLabel(timing chat.Timing) string {
	if timing.At.IsZero() {
		return ""
	}
	elapsed := timing.Elapsed.Round(time.Millisecond).String()
	if timing.Elapsed > 0 && timing.Elapsed < time.Millisecond {
		elapsed = "<1ms"
	}
	return dim.Render("  " + timing.At.Local().Format(time.TimeOnly) + " · " + elapsed)
}

func (m *model) transcript() (string, []int) {
	return m.renderConversation(m.developerMessages(), m.msgs, m.notes, m.selected, m.isExpanded)
}

const (
	collapsedArrow = " ▸"
	expandedArrow  = " ▾"
	arrowWidth     = 2 // Leading space and one display cell.
)

type messageHeader struct {
	label, arrow, timing, usage string
}

func developerContextLabel(msg chat.Item) string {
	header, _, ok := strings.Cut(msg.Text(), "/>\n\n")
	if !ok || !strings.HasPrefix(header, `<context type="`) {
		return ""
	}
	if _, source, ok := strings.Cut(header, ` from="`); ok && source != `"` {
		return strings.TrimSuffix(source, `"`)
	}
	contextType, _, _ := strings.Cut(strings.TrimPrefix(header, `<context type="`), `"`)
	return contextType
}

func developerBody(msg chat.Item) string {
	text := msg.Text()
	if end := strings.Index(text, "/>\n\n"); end >= 0 {
		text = text[end+len("/>\n\n"):]
	}
	if strings.HasPrefix(text, "<section-agent-md>\n") && strings.HasSuffix(text, "\n</section-agent-md>") {
		text = strings.TrimSuffix(strings.TrimPrefix(text, "<section-agent-md>\n"), "\n</section-agent-md>")
	}
	return text
}

func (m *model) renderConversation(developers, items []chat.Item, notes []string, selected int, expanded func(int) bool) (string, []int) {
	w := max(m.paneWidth(), 20)
	wrap := lipgloss.NewStyle().Width(w)
	headers := make([]messageHeader, len(items))
	developerHeaders := make([]messageHeader, len(developers))
	labelWidth, timingWidth := 0, 0
	var usageWidth int
	for i, msg := range developers {
		label := "[developer"
		if contextLabel := developerContextLabel(msg); contextLabel != "" {
			label += " · " + contextLabel
		}
		row := messageHeader{label: label + "]", timing: timingLabel(msg.Timing)}
		developerHeaders[i] = row
		labelWidth = max(labelWidth, lipgloss.Width(row.label))
		timingWidth = max(timingWidth, lipgloss.Width(row.timing))
	}
	for i, msg := range items {
		prefix := "  "
		if selected == i+1 {
			prefix = "> "
		}
		row := messageHeader{label: prefix + messageLabel(i+1, msg), timing: timingLabel(msg.Timing), usage: usageLabel(msg.Usage)}
		if collapsible(msg) {
			row.arrow = collapsedArrow
			if expanded(i) {
				row.arrow = expandedArrow
			}
		}
		headers[i] = row
		labelWidth = max(labelWidth, lipgloss.Width(row.label))
		timingWidth = max(timingWidth, lipgloss.Width(row.timing))
		usageWidth = max(usageWidth, lipgloss.Width(row.usage))
	}
	// Use compact headers when padding would wrap the metadata. Summaries
	// follow the columns so a late or long summary cannot move the metadata.
	align := labelWidth+arrowWidth+timingWidth+usageWidth <= m.paneWidth()
	renderHeader := func(row messageHeader, style lipgloss.Style) string {
		label, arrow, timing := style.Render(row.label), dim.Render(row.arrow), row.timing
		if align {
			label += strings.Repeat(" ", labelWidth-lipgloss.Width(row.label))
			if row.arrow == "" {
				arrow = strings.Repeat(" ", arrowWidth)
			}
			if row.timing != "" || row.usage != "" {
				timing += strings.Repeat(" ", timingWidth-lipgloss.Width(row.timing))
			}
		}
		return label + arrow + timing + row.usage
	}

	var b strings.Builder
	lines := make([]int, 0, len(items))
	line, offset := 0, 0

	for i, msg := range developers {
		fmt.Fprintf(&b, "%s\n%s\n\n", wrap.Render(renderHeader(developerHeaders[i], roleStyle[chat.Developer])),
			wrap.Render(m.renderContent(developerBody(msg), chat.Developer, wrap)))
	}
	for i, msg := range items {
		// The viewport treats both CR and LF as line breaks.
		block := b.String()[offset:]
		line += strings.Count(block, "\n") + strings.Count(block, "\r")
		offset = b.Len()
		lines = append(lines, line)

		row := headers[i]
		style := roleStyle[itemRole(msg)]
		header := renderHeader(row, style)
		if row.arrow == collapsedArrow && msg.Summary != "" {
			header += style.Render(" — " + msg.Summary)
		}
		fmt.Fprintln(&b, wrap.Render(header))
		if row.arrow == collapsedArrow {
			continue
		}
		if msg.Type == chat.FunctionCallItem {
			tc := msg.Call()
			fmt.Fprintf(&b, "%s\n", wrap.Render(bold.Render("→ "+tc.Name+": ")+tc.Describe()))
		} else if text := msg.Text(); text != "" {
			fmt.Fprintln(&b, m.renderContent(text, msg.Role, wrap))
		}
		b.WriteString("\n")
	}
	for _, n := range notes {
		fmt.Fprintf(&b, "%s\n", wrap.Render(n))
	}
	return b.String(), lines
}

func (m *model) renderContent(text string, role chat.Role, wrap lipgloss.Style) string {
	if role == chat.Assistant && m.markdown != nil {
		if rendered, err := m.markdown.Render(text); err == nil {
			return strings.Trim(rendered, "\n")
		}
	}
	return wrap.Render(text)
}

func (m *model) status() string {
	if m.diagnosticsToSend != "" {
		return "Send diagnostics to the model? [y/N]"
	}
	switch m.edit {
	case editSystem:
		return "editing system message (enter saves, esc cancels)"
	case editMessage:
		return fmt.Sprintf("editing message %d (enter saves, esc cancels)", m.editIdx+1)
	case insertMessage:
		return fmt.Sprintf("inserting user message at %d (enter saves, esc cancels)", m.editIdx+1)
	}
	if !m.waitStarted.IsZero() {
		elapsed := time.Since(m.waitStarted).Truncate(time.Second).String()
		status := m.activity + " · " + elapsed
		if lipgloss.Width(status) > m.paneWidth() {
			// Keep the counter visible even when the activity text is clipped.
			status = elapsed + " · " + m.activity
		}
		return status + " (esc to cancel)"
	}
	if m.selected != 0 {
		switch m.pendingOp {
		case "c":
			return fmt.Sprintf("press c again to clear message %d for editing", m.selected)
		case "d":
			return fmt.Sprintf("press d again to delete message %d", m.selected)
		}
		return fmt.Sprintf("selected message %d", m.selected)
	}
	if len(chat.Pending(m.msgs)) > 0 {
		return "tool calls pending: /retry runs them, /undo drops them"
	}
	if running := len(m.minions.running); running > 0 {
		return fmt.Sprintf("your message · %d background minion(s) running", running)
	}
	if ready := len(m.minions.ready); ready > 0 {
		return fmt.Sprintf("your message · %d minion result(s) ready", ready)
	}
	return "your message"
}

func (m *model) keyHints() string {
	const hints = "↑/↓ browse (↑ from empty input) · pgup/pgdn page · space expand/collapse\n" +
		"dd delete · i edit\no/O insert below/above · cc clear and edit\n" +
		"esc back/cancel · enter send/save · ctrl+j newline · ctrl+r commands · ctrl+g session tree · ctrl+l logs · /help"
	return dim.Render(lipgloss.Wrap(hints, max(1, m.paneWidth()), ""))
}

func (m *model) View() tea.View {
	if m.logs.open {
		v := tea.NewView(m.logsView())
		v.AltScreen = true
		return v
	}
	if m.searching {
		v := tea.NewView(m.paletteView())
		v.AltScreen = true
		return v
	}
	if m.skillPicker.active {
		v := tea.NewView(m.skillPicker.view(m.width, m.height))
		v.AltScreen = true
		return v
	}
	if m.picking {
		v := tea.NewView(m.pickerView())
		v.AltScreen = true
		return v
	}
	wide := m.width >= sidebarMinWidth
	active := mainSessionKey
	if m.minionPane.active != nil {
		active = m.minionPane.active.id
	}
	var content string
	if m.sidebar.focused && !wide {
		content = m.sidebar.view(m.sidebarSections(), active, m.width, m.height)
	} else {
		if m.minionPane.active != nil {
			content = m.minionView()
		} else {
			content = m.mainView()
		}
		if wide {
			side := m.sidebar.view(m.sidebarSections(), active, sidebarWidth, m.height)
			divider := dim.Render(strings.TrimSuffix(strings.Repeat("│\n", max(m.height, 1)), "\n"))
			pane := lipgloss.NewStyle().MaxWidth(m.paneWidth()).MaxHeight(m.height).Render(content)
			content = lipgloss.JoinHorizontal(lipgloss.Top, side, divider, pane)
		}
	}
	v := tea.NewView(content)
	v.AltScreen = true
	return v
}

func (m *model) mainView() string {
	header := bold.Render("kikka") + dim.Render(" · tokens "+formatUsage(m.sessionUsage())+" · "+m.modelID)
	if m.cfg.Log != nil {
		header += dim.Render(" · log " + m.cfg.Log.Path())
	}
	status := roleStyle[toolRole].Render(m.status())

	return strings.Join([]string{
		lipgloss.NewStyle().MaxWidth(m.paneWidth()).Render(header),
		m.vp.View(),
		lipgloss.NewStyle().MaxWidth(m.paneWidth()).Render(status),
		m.ta.View(),
		m.keyHints(),
	}, "\n")
}
