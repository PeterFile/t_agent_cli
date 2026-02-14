package tui

import (
	"context"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/user/t-agent/internal/fsm"
	"github.com/user/t-agent/internal/orchestrator"
)

type fakeSource struct {
	snapshot []orchestrator.PaneStatus
	updates  chan orchestrator.Update
}

func (f *fakeSource) Snapshot() []orchestrator.PaneStatus {
	out := make([]orchestrator.PaneStatus, len(f.snapshot))
	copy(out, f.snapshot)
	return out
}

func (f *fakeSource) Subscribe(_ int) <-chan orchestrator.Update {
	return f.updates
}

type fakeController struct {
	focusPane string
	spawnCall struct {
		agent  string
		prompt string
	}
	sendCall struct {
		from string
		to   string
	}
	logsPane string
	killPane string
}

func (f *fakeController) FocusPane(_ context.Context, paneID string) error {
	f.focusPane = paneID
	return nil
}

func (f *fakeController) Spawn(_ context.Context, agentType, prompt string) error {
	f.spawnCall.agent = agentType
	f.spawnCall.prompt = prompt
	return nil
}

func (f *fakeController) Send(_ context.Context, fromPaneID, toPaneID string) error {
	f.sendCall.from = fromPaneID
	f.sendCall.to = toPaneID
	return nil
}

func (f *fakeController) OpenLogs(_ context.Context, paneID string) error {
	f.logsPane = paneID
	return nil
}

func (f *fakeController) KillPane(_ context.Context, paneID string) error {
	f.killPane = paneID
	return nil
}

func TestUpdate_NavigationAndFocus(t *testing.T) {
	source := &fakeSource{
		snapshot: []orchestrator.PaneStatus{
			{PaneID: "%1", AgentType: "codex", State: fsm.StateWorking, StartedAt: time.Now().Add(-1 * time.Minute)},
			{PaneID: "%2", AgentType: "gemini", State: fsm.StateIdle, StartedAt: time.Now().Add(-2 * time.Minute)},
		},
		updates: make(chan orchestrator.Update),
	}
	ctrl := &fakeController{}
	model, err := New(Config{Source: source, Controller: ctrl, Now: time.Now})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	m := mustUpdateKey(t, model, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if m.selected != 1 {
		t.Fatalf("selected=%d, want 1", m.selected)
	}

	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(*Model)
	if cmd != nil {
		msg := cmd()
		next, _ = m.Update(msg)
		m = next.(*Model)
	}
	if ctrl.focusPane != "%2" {
		t.Fatalf("FocusPane paneID=%q, want %%2", ctrl.focusPane)
	}
}

func TestUpdate_CommandModeExecutesCommands(t *testing.T) {
	source := &fakeSource{
		snapshot: []orchestrator.PaneStatus{{PaneID: "%1", AgentType: "codex", State: fsm.StateWorking, StartedAt: time.Now()}},
		updates:  make(chan orchestrator.Update),
	}
	ctrl := &fakeController{}
	model, err := New(Config{Source: source, Controller: ctrl, Now: time.Now})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	runCommand(t, model, "spawn codex Fix lint")
	if ctrl.spawnCall.agent != "codex" || ctrl.spawnCall.prompt != "Fix lint" {
		t.Fatalf("spawn call mismatch: %+v", ctrl.spawnCall)
	}

	runCommand(t, model, "send %1 %2")
	if ctrl.sendCall.from != "%1" || ctrl.sendCall.to != "%2" {
		t.Fatalf("send call mismatch: %+v", ctrl.sendCall)
	}

	runCommand(t, model, "logs %1")
	if ctrl.logsPane != "%1" {
		t.Fatalf("logs pane=%q, want %%1", ctrl.logsPane)
	}

	runCommand(t, model, "kill %2")
	if ctrl.killPane != "%2" {
		t.Fatalf("kill pane=%q, want %%2", ctrl.killPane)
	}
}

func TestUpdate_CommandModeAcceptsSpaceKey(t *testing.T) {
	source := &fakeSource{
		snapshot: []orchestrator.PaneStatus{{PaneID: "%1", AgentType: "codex", State: fsm.StateWorking, StartedAt: time.Now()}},
		updates:  make(chan orchestrator.Update),
	}
	model, err := New(Config{Source: source, Controller: &fakeController{}, Now: time.Now})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	model.inputMode = true
	model.commandInput = "spawn"
	next, _ := model.Update(tea.KeyMsg{Type: tea.KeySpace})
	m := next.(*Model)
	if m.commandInput != "spawn " {
		t.Fatalf("commandInput=%q, want %q", m.commandInput, "spawn ")
	}
}

func TestUpdate_AppliesOrchestratorUpdates(t *testing.T) {
	source := &fakeSource{snapshot: nil, updates: make(chan orchestrator.Update)}
	model, err := New(Config{Source: source, Controller: &fakeController{}, Now: time.Now})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	next, _ := model.Update(orchestratorUpdateMsg{update: orchestrator.Update{
		Type: orchestrator.UpdatePaneAdded,
		Pane: orchestrator.PaneStatus{PaneID: "%3", AgentType: "codex", State: fsm.StateIdle, StartedAt: time.Now()},
	}, ok: true})
	m := next.(*Model)
	if len(m.panes) != 1 || m.panes[0].PaneID != "%3" {
		t.Fatalf("panes after add: %+v", m.panes)
	}

	next, _ = m.Update(orchestratorUpdateMsg{update: orchestrator.Update{
		Type: orchestrator.UpdatePaneStateChanged,
		Pane: orchestrator.PaneStatus{PaneID: "%3", AgentType: "codex", State: fsm.StateWorking, StartedAt: time.Now()},
	}, ok: true})
	m = next.(*Model)
	if m.panes[0].State != fsm.StateWorking {
		t.Fatalf("state=%q, want %q", m.panes[0].State, fsm.StateWorking)
	}

	next, _ = m.Update(orchestratorUpdateMsg{update: orchestrator.Update{
		Type: orchestrator.UpdatePaneRemoved,
		Pane: orchestrator.PaneStatus{PaneID: "%3"},
	}, ok: true})
	m = next.(*Model)
	if len(m.panes) != 0 {
		t.Fatalf("panes after remove=%d, want 0", len(m.panes))
	}
}

func mustUpdateKey(t *testing.T, m *Model, msg tea.KeyMsg) *Model {
	t.Helper()
	next, _ := m.Update(msg)
	return next.(*Model)
}

func runCommand(t *testing.T, model *Model, cmdText string) {
	t.Helper()
	model.inputMode = true
	model.commandInput = cmdText
	next, cmd := model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m := next.(*Model)
	if cmd == nil {
		t.Fatalf("command %q should return cmd", cmdText)
	}
	msg := cmd()
	next, _ = m.Update(msg)
	m = next.(*Model)
	if m.inputMode {
		t.Fatalf("inputMode should exit after command: %q", cmdText)
	}
}
