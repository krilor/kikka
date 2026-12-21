// Package tui is the terminal interface of the harness.
package tui

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/glamour/v2"
	"charm.land/lipgloss/v2"

	"github.com/krilor/kikka/internal/calllog"
	"github.com/krilor/kikka/internal/chat"
	"github.com/krilor/kikka/internal/tools"
)

const helpText = `commands:
  /system [text]  show-and-edit the system message, or set it directly
  /edit N         edit message N (the number in brackets)
  /undo           remove the last message
  /retry          ask the model again (or run pending tool calls)
  /model [id]     list models, or switch model
  /log            show the log file path
  /quit           exit
Enter sends, ctrl+j inserts a newline, ctrl+r opens the slash-command palette, esc cancels a running request or
command, pgup/pgdn scroll. The model's bash commands run automatically. Start a message with // to send a literal leading slash.`

// Config is what the TUI needs to run.
type Config struct {
	Provider chat.Provider
	Log      *calllog.Logger
	Model    string
	System   string
}

type editTarget int

const (
	editNone editTarget = iota
	editSystem
	editMessage
)

type completionMsg struct {
	resp chat.Response
	err  error
}

type toolResultMsg struct {
	callID string
	output string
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
	{"/edit", "Edit a message by its number"},
	{"/undo", "Remove the last message"},
	{"/retry", "Ask the model again or run pending tool calls"},
	{"/model", "List or switch models"},
	{"/log", "Show the log file path"},
	{"/quit", "Exit kikka"},
}

type model struct {
	cfg Config

	modelID string
	system  string
	msgs    []chat.Message
	models  []chat.Model
	notes   []string

	searching    bool
	searchQuery  string
	searchCursor int

	edit    editTarget
	editIdx int

	// The model picker is shown on start until a model is chosen.
	picking    bool
	modelsDone bool
	modelsErr  error
	cursor     int

	busy     bool
	activity string
	cancel   context.CancelFunc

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
		chat.Tool:      lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("5")),
		chat.System:    lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("3")),
	}
	errStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
)

// New creates the TUI model.
func New(cfg Config) tea.Model {
	ta := textarea.New()
	ta.ShowLineNumbers = false
	ta.SetVirtualCursor(true)
	ta.SetHeight(5)
	ta.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("ctrl+j", "alt+enter", "shift+enter"))
	ta.Focus()
	return &model{
		cfg:     cfg,
		modelID: cfg.Model,
		system:  cfg.System,
		picking: true,
		ta:      ta,
		vp:      viewport.New(),
	}
}

func (m *model) Init() tea.Cmd {
	return tea.Batch(textarea.Blink, m.loadModels)
}

func (m *model) loadModels() tea.Msg {
	models, err := m.cfg.Provider.Models(context.Background())
	return modelsMsg{models, err}
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		if msg.Width != m.width && msg.Width > 0 {
			// An unavailable style leaves the plain-text transcript usable.
			m.markdown, _ = glamour.NewTermRenderer(
				glamour.WithEnvironmentConfig(),
				glamour.WithWordWrap(msg.Width),
			)
		}
		m.width, m.height = msg.Width, msg.Height
		m.layout()
		m.refresh()
		return m, nil

	case modelsMsg:
		m.modelsDone, m.modelsErr, m.models = true, msg.err, msg.models
		m.cursor = m.firstSelectable()
		return m, nil

	case completionMsg:
		m.busy, m.cancel = false, nil
		if msg.err != nil {
			m.note(errStyle.Render("error: " + msg.err.Error()))
		} else {
			m.msgs = append(m.msgs, msg.resp.Message)
			for _, tc := range msg.resp.Message.ToolCalls {
				m.cfg.Log.Log("tool_call", tc)
			}
			if msg.resp.FinishReason != "" && msg.resp.FinishReason != "stop" && msg.resp.FinishReason != "tool_calls" {
				m.note(dim.Render("finish reason: " + msg.resp.FinishReason))
			}
		}
		m.refresh()
		if msg.err != nil || len(chat.Pending(m.msgs)) == 0 {
			return m, nil
		}
		return m, m.advance()

	case toolResultMsg:
		m.busy, m.cancel = false, nil
		m.msgs = append(m.msgs, chat.Message{Role: chat.Tool, ToolCallID: msg.callID, Content: msg.output})
		m.cfg.Log.Log("tool_result", map[string]any{"tool_call_id": msg.callID, "content": msg.output})
		m.refresh()
		return m, m.advance()

	case tea.KeyPressMsg:
		if m.searching {
			return m.paletteKey(msg)
		}
		if m.picking {
			return m.pick(msg.String())
		}
		switch msg.String() {
		case "ctrl+r":
			if !m.busy {
				m.searching, m.searchQuery, m.searchCursor = true, "", 0
			}
			return m, nil
		case "ctrl+c":
			if m.cancel != nil {
				m.cancel()
			}
			return m, tea.Quit
		case "esc":
			if m.busy && m.cancel != nil {
				m.cancel()
			} else if m.edit != editNone {
				m.edit = editNone
				m.ta.Reset()
				m.refresh()
			}
			return m, nil
		case "pgup":
			m.vp.PageUp()
			return m, nil
		case "pgdown":
			m.vp.PageDown()
			return m, nil
		case "enter":
			if m.busy {
				return m, nil
			}
			return m.submit()
		}
	}

	var cmd tea.Cmd
	m.ta, cmd = m.ta.Update(msg)
	cmds = append(cmds, cmd)
	return m, tea.Batch(cmds...)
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
	if command.name == "/edit" || command.name == "/model" {
		m.ta.SetValue(command.name + " ")
		m.ta.CursorEnd()
		return nil
	}
	_, cmd := m.command(command.name)
	return cmd
}

func (m *model) paletteView() string {
	var b strings.Builder
	b.WriteString(bold.Render("Slash commands") + "\n")
	b.WriteString(dim.Render("Type to fuzzy-search · ↑/↓ select · enter run · esc cancel") + "\n\n")
	b.WriteString("Search: " + m.searchQuery + "▏\n\n")
	matches := m.matchingSlashCommands()
	if len(matches) == 0 {
		b.WriteString(dim.Render("No matching commands") + "\n")
	} else {
		rows := max(m.height-7, 1)
		start := max(min(m.searchCursor-rows/2, len(matches)-rows), 0)
		for i := start; i < min(start+rows, len(matches)); i++ {
			line := matches[i].name + dim.Render("  "+matches[i].description)
			if i == m.searchCursor {
				b.WriteString(roleStyle[chat.User].Render("> "+matches[i].name) + dim.Render("  "+matches[i].description) + "\n")
			} else {
				b.WriteString("  " + line + "\n")
			}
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
			m.finishPick(m.modelID)
		case m.cursor < len(m.models) && m.models[m.cursor].Selectable:
			m.finishPick(m.models[m.cursor].ID)
		}
	}
	return m, nil
}

// firstSelectable returns the index of the configured model if it can be
// selected, else of the first selectable model.
func (m *model) firstSelectable() int {
	for i, mo := range m.models {
		if mo.ID == m.modelID && mo.Selectable {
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

func (m *model) modelRow(i int) string {
	mo := m.models[i]
	detail := mo.Note
	if len(mo.Endpoints) > 0 {
		detail = strings.Join(mo.Endpoints, ", ")
		if mo.Note != "" {
			detail += " · " + mo.Note
		}
	}
	switch {
	case i == m.cursor:
		return roleStyle[chat.User].Render("> "+mo.ID) + dim.Render("  "+detail)
	case mo.Selectable:
		return "  " + mo.ID + dim.Render("  "+detail)
	default:
		return dim.Render("  " + mo.ID + "  " + detail)
	}
}

func (m *model) finishPick(id string) {
	m.modelID, m.picking = id, false
	m.cfg.Log.Log("model_set", id)
	m.refresh()
}

func (m *model) pickerView() string {
	var b strings.Builder
	b.WriteString(bold.Render("Select a model") + dim.Render(" (only models served by /chat/completions or /responses can be selected)") + "\n\n")
	switch {
	case !m.modelsDone:
		b.WriteString(dim.Render("loading models…") + "\n")
	case m.modelsErr != nil:
		b.WriteString(errStyle.Render("could not list models: "+m.modelsErr.Error()) + "\n\n")
		b.WriteString("enter uses " + m.modelID + " without checking it\n")
	case !slices.ContainsFunc(m.models, func(mo chat.Model) bool { return mo.Selectable }):
		b.WriteString(errStyle.Render("no models available through /chat/completions or /responses") + "\n")
	default:
		// Scroll a window of rows around the cursor.
		rows := max(m.height-5, 5)
		start := max(min(m.cursor-rows/2, len(m.models)-rows), 0)
		for i := start; i < min(start+rows, len(m.models)); i++ {
			b.WriteString(m.modelRow(i) + "\n")
		}
	}
	b.WriteString("\n" + dim.Render("↑/↓ move · enter select · esc quit"))
	return b.String()
}

func (m *model) note(s string) { m.notes = append(m.notes, s) }

// submit handles the editor content according to the current mode.
func (m *model) submit() (tea.Model, tea.Cmd) {
	text := strings.TrimRight(m.ta.Value(), " \t\r\n")
	m.notes = nil

	switch {
	case m.edit == editSystem:
		m.system = text
		m.cfg.Log.Log("system_set", text)
		m.edit = editNone
	case m.edit == editMessage:
		m.msgs[m.editIdx].Content = text
		m.cfg.Log.Log("message_edit", map[string]any{"index": m.editIdx + 1, "content": text})
		m.edit = editNone
	case strings.HasPrefix(text, "/") && !strings.HasPrefix(text, "//"):
		return m.command(text)
	default:
		text = strings.TrimPrefix(text, "/")
		if text == "" {
			return m, nil
		}
		if len(chat.Pending(m.msgs)) > 0 {
			m.note(errStyle.Render("tool calls are pending: /retry runs them, /undo drops them"))
			m.refresh()
			return m, nil
		}
		m.msgs = append(m.msgs, chat.Message{Role: chat.User, Content: text})
		m.cfg.Log.Log("user_message", text)
		m.ta.Reset()
		m.refresh()
		return m, m.send()
	}
	m.ta.Reset()
	m.refresh()
	return m, nil
}

func (m *model) command(line string) (tea.Model, tea.Cmd) {
	name, arg, _ := strings.Cut(line, " ")
	arg = strings.TrimSpace(arg)
	m.ta.Reset()

	switch name {
	case "/quit", "/exit":
		return m, tea.Quit
	case "/help":
		m.note(helpText)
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
			m.cfg.Log.Log("system_set", arg)
		}
	case "/edit":
		n, err := strconv.Atoi(arg)
		if err != nil || n < 1 || n > len(m.msgs) {
			m.note(errStyle.Render("usage: /edit N, where N is a message number"))
			break
		}
		m.edit, m.editIdx = editMessage, n-1
		m.ta.SetValue(m.msgs[n-1].Content)
	case "/undo":
		if len(m.msgs) == 0 {
			m.note("nothing to undo")
			break
		}
		last := m.msgs[len(m.msgs)-1]
		m.msgs = m.msgs[:len(m.msgs)-1]
		m.cfg.Log.Log("undo", last)
	case "/retry":
		if n := len(m.msgs); n > 0 && m.msgs[n-1].Role == chat.Assistant && len(chat.Pending(m.msgs)) == 0 {
			m.cfg.Log.Log("undo", m.msgs[n-1])
			m.msgs = m.msgs[:n-1]
		}
		if len(m.msgs) == 0 {
			m.note(errStyle.Render("nothing to retry"))
			break
		}
		m.refresh()
		return m, m.advance()
	case "/model":
		switch {
		case arg == "":
			var ids []string
			for _, mo := range m.models {
				if mo.Selectable {
					ids = append(ids, mo.ID)
				}
			}
			m.note("current: " + m.modelID + "\navailable: " + strings.Join(ids, ", "))
		case !slices.ContainsFunc(m.models, func(mo chat.Model) bool { return mo.ID == arg && mo.Selectable }):
			m.note(errStyle.Render("unknown model " + arg + "; see /model"))
		default:
			m.modelID = arg
			m.cfg.Log.Log("model_set", arg)
		}
	default:
		m.note(errStyle.Render("unknown command " + name + "; see /help"))
	}
	m.refresh()
	return m, nil
}

// advance runs the next pending tool call, or asks the model when there is none.
func (m *model) advance() tea.Cmd {
	pending := chat.Pending(m.msgs)
	if len(pending) == 0 {
		return m.send()
	}
	tc := pending[0]
	ctx, cancel := context.WithCancel(context.Background())
	m.busy, m.cancel, m.activity = true, cancel, "running "+tc.Function.Name
	m.refresh()
	return func() tea.Msg {
		return toolResultMsg{callID: tc.ID, output: tools.Execute(ctx, tc)}
	}
}

// send starts a model call for the current history.
func (m *model) send() tea.Cmd {
	ctx, cancel := context.WithCancel(context.Background())
	m.busy, m.cancel, m.activity = true, cancel, "waiting for "+m.modelID
	req := chat.Request{
		Model:    m.modelID,
		System:   m.system,
		Messages: slices.Clone(m.msgs),
		Tools:    []chat.ToolDef{chat.BashToolDef()},
	}
	return func() tea.Msg {
		resp, err := m.cfg.Provider.Complete(ctx, req)
		return completionMsg{resp, err}
	}
}

func (m *model) layout() {
	m.ta.SetWidth(m.width)
	m.vp.SetWidth(m.width)
	// header, status line, help line
	m.vp.SetHeight(max(m.height-m.ta.Height()-3, 1))
}

func (m *model) refresh() {
	m.vp.SetContent(m.transcript())
	m.vp.GotoBottom()
}

func (m *model) transcript() string {
	w := max(m.width, 20)
	wrap := lipgloss.NewStyle().Width(w)
	var b strings.Builder

	fmt.Fprintf(&b, "%s\n%s\n\n", roleStyle[chat.System].Render("[system]"), wrap.Render(m.system))
	for i, msg := range m.msgs {
		label := fmt.Sprintf("[%d] %s", i+1, msg.Role)
		if msg.Role == chat.Tool {
			label = fmt.Sprintf("[%d] tool result", i+1)
		}
		fmt.Fprintf(&b, "%s\n", roleStyle[msg.Role].Render(label))
		if msg.Content != "" {
			fmt.Fprintln(&b, m.renderContent(msg, wrap))
		}
		for _, tc := range msg.ToolCalls {
			fmt.Fprintf(&b, "%s\n", wrap.Render(bold.Render("→ "+tc.Function.Name+": ")+tc.Describe()))
		}
		b.WriteString("\n")
	}
	if m.busy {
		b.WriteString(dim.Render(m.activity+"… (esc to cancel)") + "\n")
	}
	for _, n := range m.notes {
		fmt.Fprintf(&b, "%s\n", wrap.Render(n))
	}
	return b.String()
}

func (m *model) renderContent(msg chat.Message, wrap lipgloss.Style) string {
	if msg.Role == chat.Assistant && m.markdown != nil {
		if rendered, err := m.markdown.Render(msg.Content); err == nil {
			return strings.Trim(rendered, "\n")
		}
	}
	return wrap.Render(msg.Content)
}

func (m *model) status() string {
	switch m.edit {
	case editSystem:
		return "editing system message (enter saves, esc cancels)"
	case editMessage:
		return fmt.Sprintf("editing message %d (enter saves, esc cancels)", m.editIdx+1)
	}
	if m.busy {
		return m.activity
	}
	if len(chat.Pending(m.msgs)) > 0 {
		return "tool calls pending: /retry runs them, /undo drops them"
	}
	return "your message"
}

func (m *model) View() tea.View {
	if m.searching {
		v := tea.NewView(m.paletteView())
		v.AltScreen = true
		return v
	}
	if m.picking {
		v := tea.NewView(m.pickerView())
		v.AltScreen = true
		return v
	}
	header := bold.Render("kikka") + dim.Render(" · "+m.modelID)
	if m.cfg.Log != nil {
		header += dim.Render(" · log " + m.cfg.Log.Path())
	}
	help := dim.Render("enter send · ctrl+j newline · ctrl+r commands · pgup/pgdn scroll · /help · ctrl+c quit")
	status := roleStyle[chat.Tool].Render(m.status())

	v := tea.NewView(strings.Join([]string{
		lipgloss.NewStyle().MaxWidth(m.width).Render(header),
		m.vp.View(),
		lipgloss.NewStyle().MaxWidth(m.width).Render(status),
		m.ta.View(),
		help,
	}, "\n"))
	v.AltScreen = true
	return v
}
