// Package tui implements the Bubble Tea dashboard for T-Agent.
package tui

import (
	stdctx "context"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/user/t-agent/internal/fsm"
	"github.com/user/t-agent/internal/orchestrator"
)

const (
	accentColor = "#b294bb"
	bgColor     = "#1d1f21"
)

// Source provides pane snapshots and update stream from orchestrator.
type Source interface {
	Snapshot() []orchestrator.PaneStatus
	Subscribe(buffer int) <-chan orchestrator.Update
}

// Controller executes user actions from TUI commands/keys.
type Controller interface {
	FocusPane(ctx stdctx.Context, paneID string) error
	Spawn(ctx stdctx.Context, agentType, prompt string) error
	Send(ctx stdctx.Context, fromPaneID, toPaneID string) error
	OpenLogs(ctx stdctx.Context, paneID string) error
	KillPane(ctx stdctx.Context, paneID string) error
}

// Config wires the TUI model.
type Config struct {
	Source     Source
	Controller Controller
	Title      string
	Now        func() time.Time
}

// Model is the Bubble Tea dashboard model.
type Model struct {
	source     Source
	controller Controller
	updates    <-chan orchestrator.Update

	title        string
	now          func() time.Time
	panes        []orchestrator.PaneStatus
	selected     int
	inputMode    bool
	commandInput string
	statusLine   string

	styles styles
}

type styles struct {
	panel    lipgloss.Style
	title    lipgloss.Style
	header   lipgloss.Style
	row      lipgloss.Style
	selected lipgloss.Style
	command  lipgloss.Style
	input    lipgloss.Style
	status   lipgloss.Style
	waiting  lipgloss.Style
	working  lipgloss.Style
	done     lipgloss.Style
	error    lipgloss.Style
	idle     lipgloss.Style
}

// New constructs a dashboard model.
func New(cfg Config) (*Model, error) {
	if cfg.Source == nil {
		return nil, fmt.Errorf("tui: source is nil")
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	title := strings.TrimSpace(cfg.Title)
	if title == "" {
		title = "T-Agent"
	}

	model := &Model{
		source:     cfg.Source,
		controller: cfg.Controller,
		updates:    cfg.Source.Subscribe(128),
		title:      title,
		now:        now,
		panes:      normalizePanes(cfg.Source.Snapshot()),
		styles:     newStyles(),
	}
	return model, nil
}

// Run starts the Bubble Tea program.
func Run(ctx stdctx.Context, cfg Config) error {
	model, err := New(cfg)
	if err != nil {
		return err
	}
	if ctx == nil {
		ctx = stdctx.Background()
	}
	program := tea.NewProgram(model, tea.WithContext(ctx))
	_, err = program.Run()
	return err
}

func newStyles() styles {
	accent := lipgloss.Color(accentColor)
	bg := lipgloss.Color(bgColor)
	fg := lipgloss.Color("#c5c8c6")

	return styles{
		panel: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(accent).
			Background(bg).
			Foreground(fg).
			Padding(1, 2),
		title:    lipgloss.NewStyle().Foreground(accent).Bold(true),
		header:   lipgloss.NewStyle().Foreground(accent).Bold(true),
		row:      lipgloss.NewStyle().Foreground(fg),
		selected: lipgloss.NewStyle().Foreground(fg).Background(lipgloss.Color("#282a2e")).Bold(true),
		command:  lipgloss.NewStyle().Foreground(accent),
		input:    lipgloss.NewStyle().Foreground(fg).Background(lipgloss.Color("#282a2e")).Padding(0, 1),
		status:   lipgloss.NewStyle().Foreground(lipgloss.Color("#81a2be")),
		waiting:  lipgloss.NewStyle().Foreground(accent),
		working:  lipgloss.NewStyle().Foreground(lipgloss.Color("#8abeb7")),
		done:     lipgloss.NewStyle().Foreground(lipgloss.Color("#b5bd68")),
		error:    lipgloss.NewStyle().Foreground(lipgloss.Color("#cc6666")),
		idle:     lipgloss.NewStyle().Foreground(lipgloss.Color("#969896")),
	}
}

func (m *Model) Init() tea.Cmd {
	return tea.Batch(waitForOrchestratorUpdate(m.updates), tickCmd())
}

type tickMsg struct{}

type orchestratorUpdateMsg struct {
	update orchestrator.Update
	ok     bool
}

type actionResultMsg struct {
	status string
	err    error
}

func tickCmd() tea.Cmd {
	return tea.Tick(time.Second, func(_ time.Time) tea.Msg {
		return tickMsg{}
	})
}

func waitForOrchestratorUpdate(ch <-chan orchestrator.Update) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		update, ok := <-ch
		return orchestratorUpdateMsg{update: update, ok: ok}
	}
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		return m.handleKey(msg)
	case orchestratorUpdateMsg:
		if !msg.ok {
			m.updates = nil
			return m, nil
		}
		m.applyUpdate(msg.update)
		return m, waitForOrchestratorUpdate(m.updates)
	case actionResultMsg:
		if msg.err != nil {
			m.statusLine = "error: " + msg.err.Error()
		} else {
			m.statusLine = msg.status
		}
		return m, nil
	case tickMsg:
		return m, tickCmd()
	default:
		return m, nil
	}
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.inputMode {
		switch msg.Type {
		case tea.KeyEsc:
			m.inputMode = false
			m.commandInput = ""
			return m, nil
		case tea.KeyEnter:
			cmdText := strings.TrimSpace(m.commandInput)
			m.inputMode = false
			m.commandInput = ""
			if cmdText == "" {
				return m, nil
			}
			return m, m.executeCommand(cmdText)
		case tea.KeyBackspace, tea.KeyDelete:
			if len(m.commandInput) > 0 {
				runes := []rune(m.commandInput)
				m.commandInput = string(runes[:len(runes)-1])
			}
			return m, nil
		case tea.KeySpace:
			m.commandInput += " "
			return m, nil
		case tea.KeyRunes:
			m.commandInput += string(msg.Runes)
			return m, nil
		default:
			return m, nil
		}
	}

	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "j", "down":
		if m.selected < len(m.panes)-1 {
			m.selected++
		}
		return m, nil
	case "k", "up":
		if m.selected > 0 {
			m.selected--
		}
		return m, nil
	case "/":
		m.inputMode = true
		m.commandInput = ""
		return m, nil
	case "enter":
		if len(m.panes) == 0 {
			m.statusLine = "no pane selected"
			return m, nil
		}
		paneID := m.panes[m.selected].PaneID
		return m, m.focusPaneCommand(paneID)
	default:
		return m, nil
	}
}

func (m *Model) executeCommand(input string) tea.Cmd {
	parsed, err := parseCommand(input)
	if err != nil {
		return func() tea.Msg {
			return actionResultMsg{err: err}
		}
	}
	if m.controller == nil {
		return func() tea.Msg {
			return actionResultMsg{err: fmt.Errorf("controller is nil")}
		}
	}

	return func() tea.Msg {
		ctx := stdctx.Background()
		switch parsed.kind {
		case commandSpawn:
			err := m.controller.Spawn(ctx, parsed.agentType, parsed.prompt)
			return actionResultMsg{status: fmt.Sprintf("spawn: %s", parsed.agentType), err: err}
		case commandSend:
			err := m.controller.Send(ctx, parsed.fromPaneID, parsed.toPaneID)
			return actionResultMsg{status: fmt.Sprintf("send: %s -> %s", parsed.fromPaneID, parsed.toPaneID), err: err}
		case commandLogs:
			err := m.controller.OpenLogs(ctx, parsed.paneID)
			return actionResultMsg{status: fmt.Sprintf("logs: %s", parsed.paneID), err: err}
		case commandKill:
			err := m.controller.KillPane(ctx, parsed.paneID)
			return actionResultMsg{status: fmt.Sprintf("kill: %s", parsed.paneID), err: err}
		default:
			return actionResultMsg{err: fmt.Errorf("unsupported command")}
		}
	}
}

func (m *Model) focusPaneCommand(paneID string) tea.Cmd {
	if m.controller == nil {
		return func() tea.Msg {
			return actionResultMsg{err: fmt.Errorf("controller is nil")}
		}
	}
	return func() tea.Msg {
		err := m.controller.FocusPane(stdctx.Background(), paneID)
		return actionResultMsg{status: fmt.Sprintf("focus: %s", paneID), err: err}
	}
}

func (m *Model) applyUpdate(update orchestrator.Update) {
	switch update.Type {
	case orchestrator.UpdatePaneAdded, orchestrator.UpdatePaneStateChanged:
		m.upsertPane(update.Pane)
	case orchestrator.UpdatePaneRemoved:
		m.removePane(update.Pane.PaneID)
	case orchestrator.UpdateSpawned:
		m.statusLine = fmt.Sprintf("spawned %s in %s", update.Spawn.AgentType, update.Spawn.PaneID)
	case orchestrator.UpdateError:
		if update.Err != nil {
			m.statusLine = "error: " + update.Err.Error()
		}
	}
	if m.selected >= len(m.panes) {
		m.selected = len(m.panes) - 1
	}
	if m.selected < 0 {
		m.selected = 0
	}
}

func (m *Model) upsertPane(pane orchestrator.PaneStatus) {
	for i := range m.panes {
		if m.panes[i].PaneID == pane.PaneID {
			m.panes[i] = pane
			sortPanes(m.panes)
			return
		}
	}
	m.panes = append(m.panes, pane)
	sortPanes(m.panes)
}

func (m *Model) removePane(paneID string) {
	for i := range m.panes {
		if m.panes[i].PaneID == paneID {
			m.panes = append(m.panes[:i], m.panes[i+1:]...)
			return
		}
	}
}

func normalizePanes(in []orchestrator.PaneStatus) []orchestrator.PaneStatus {
	out := make([]orchestrator.PaneStatus, len(in))
	copy(out, in)
	sortPanes(out)
	return out
}

func sortPanes(panes []orchestrator.PaneStatus) {
	sort.Slice(panes, func(i, j int) bool {
		return panes[i].PaneID < panes[j].PaneID
	})
}

func (m *Model) View() string {
	lines := make([]string, 0, len(m.panes)+8)
	lines = append(lines, m.styles.title.Render(m.title))
	lines = append(lines, "")
	lines = append(lines, m.styles.header.Render(fmt.Sprintf("%-8s %-10s %-14s %-10s", "Pane", "Agent", "State", "Duration")))

	now := m.now()
	for i, pane := range m.panes {
		icon, stateText, style := m.stateDisplay(pane.State)
		duration := "—"
		if !pane.StartedAt.IsZero() {
			duration = formatDuration(now.Sub(pane.StartedAt))
		}
		row := fmt.Sprintf("%-8s %-10s %s %-12s %-10s", pane.PaneID, pane.AgentType, icon, stateText, duration)
		row = style.Render(row)
		if i == m.selected {
			row = m.styles.selected.Render(row)
		} else {
			row = m.styles.row.Render(row)
		}
		lines = append(lines, row)
	}

	lines = append(lines, "")
	if m.inputMode {
		lines = append(lines, m.styles.command.Render("Command"))
		lines = append(lines, m.styles.input.Render("> "+m.commandInput+"█"))
	} else {
		lines = append(lines, m.styles.command.Render("/ command | j/k select | Enter focus | q quit"))
	}
	if strings.TrimSpace(m.statusLine) != "" {
		lines = append(lines, m.styles.status.Render(m.statusLine))
	}

	return m.styles.panel.Render(strings.Join(lines, "\n"))
}

func (m *Model) stateDisplay(state fsm.State) (icon, text string, style lipgloss.Style) {
	switch state {
	case fsm.StateWorking:
		return "●", "WORKING", m.styles.working
	case fsm.StateWaitingInput:
		return "○", "WAITING", m.styles.waiting
	case fsm.StateDone:
		return "✓", "DONE", m.styles.done
	case fsm.StateError:
		return "✗", "ERROR", m.styles.error
	default:
		return "·", "IDLE", m.styles.idle
	}
}

func formatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	seconds := int(d.Seconds())
	if seconds < 60 {
		return fmt.Sprintf("%ds", seconds)
	}
	minutes := seconds / 60
	seconds = seconds % 60
	if minutes < 60 {
		return fmt.Sprintf("%dm %02ds", minutes, seconds)
	}
	hours := minutes / 60
	minutes = minutes % 60
	return fmt.Sprintf("%dh %02dm", hours, minutes)
}

type commandKind uint8

const (
	commandSpawn commandKind = iota + 1
	commandSend
	commandLogs
	commandKill
)

type parsedCommand struct {
	kind commandKind

	agentType  string
	prompt     string
	fromPaneID string
	toPaneID   string
	paneID     string
}

func parseCommand(input string) (parsedCommand, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return parsedCommand{}, fmt.Errorf("command is empty")
	}
	parts := strings.Fields(input)
	if len(parts) == 0 {
		return parsedCommand{}, fmt.Errorf("command is empty")
	}

	switch parts[0] {
	case "spawn":
		if len(parts) < 2 {
			return parsedCommand{}, fmt.Errorf("usage: spawn <type> [prompt]")
		}
		agent := parts[1]
		idx := strings.Index(input, agent)
		prompt := ""
		if idx >= 0 {
			prompt = strings.TrimSpace(input[idx+len(agent):])
		}
		return parsedCommand{kind: commandSpawn, agentType: agent, prompt: prompt}, nil
	case "send":
		if len(parts) != 3 {
			return parsedCommand{}, fmt.Errorf("usage: send <from> <to>")
		}
		return parsedCommand{kind: commandSend, fromPaneID: parts[1], toPaneID: parts[2]}, nil
	case "logs":
		if len(parts) != 2 {
			return parsedCommand{}, fmt.Errorf("usage: logs <pane>")
		}
		return parsedCommand{kind: commandLogs, paneID: parts[1]}, nil
	case "kill":
		if len(parts) != 2 {
			return parsedCommand{}, fmt.Errorf("usage: kill <pane>")
		}
		return parsedCommand{kind: commandKill, paneID: parts[1]}, nil
	default:
		return parsedCommand{}, fmt.Errorf("unknown command: %s", parts[0])
	}
}
