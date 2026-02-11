package tui

import (
	"context"
	"errors"
	"testing"

	agentctx "github.com/user/t-agent/internal/context"
	"github.com/user/t-agent/internal/dispatch"
	"github.com/user/t-agent/internal/fsm"
	"github.com/user/t-agent/internal/orchestrator"
)

type fakePaneOps struct {
	focusPane string
	killPane  string
}

func (f *fakePaneOps) SelectPane(paneID string) error {
	f.focusPane = paneID
	return nil
}

func (f *fakePaneOps) KillPane(paneID string) error {
	f.killPane = paneID
	return nil
}

type fakeDispatch struct {
	req dispatch.SpawnRequest
	err error
}

func (f *fakeDispatch) Spawn(_ context.Context, req dispatch.SpawnRequest) (dispatch.SpawnResult, error) {
	f.req = req
	if f.err != nil {
		return dispatch.SpawnResult{}, f.err
	}
	return dispatch.SpawnResult{PaneID: "%9", AgentType: req.AgentType}, nil
}

type fakeSender struct {
	req agentctx.SendRequest
	err error
}

func (f *fakeSender) Send(_ context.Context, req agentctx.SendRequest) (string, error) {
	f.req = req
	if f.err != nil {
		return "", f.err
	}
	return "ok", nil
}

type fakePaneSource struct {
	logs  map[string]string
	state map[string]fsm.State
}

func (f *fakePaneSource) Snapshot() []orchestrator.PaneStatus {
	out := make([]orchestrator.PaneStatus, 0, len(f.logs))
	for paneID, logPath := range f.logs {
		out = append(out, orchestrator.PaneStatus{
			PaneID:    paneID,
			LogPath:   logPath,
			AgentType: "codex",
			State:     f.state[paneID],
		})
	}
	return out
}

func (f *fakePaneSource) Subscribe(_ int) <-chan orchestrator.Update {
	ch := make(chan orchestrator.Update)
	close(ch)
	return ch
}

func (f *fakePaneSource) PaneLogPath(paneID string) (string, bool) {
	logPath, ok := f.logs[paneID]
	return logPath, ok
}

func (f *fakePaneSource) PaneState(paneID string) (fsm.State, bool) {
	state, ok := f.state[paneID]
	return state, ok
}

func TestRuntimeController_FocusAndKill(t *testing.T) {
	paneOps := &fakePaneOps{}
	ctrl, err := NewRuntimeController(RuntimeControllerConfig{
		PaneOps: paneOps,
	})
	if err != nil {
		t.Fatalf("NewRuntimeController() error: %v", err)
	}

	if err := ctrl.FocusPane(context.Background(), "%3"); err != nil {
		t.Fatalf("FocusPane() error: %v", err)
	}
	if paneOps.focusPane != "%3" {
		t.Fatalf("focus pane=%q, want %%3", paneOps.focusPane)
	}

	if err := ctrl.KillPane(context.Background(), "%5"); err != nil {
		t.Fatalf("KillPane() error: %v", err)
	}
	if paneOps.killPane != "%5" {
		t.Fatalf("kill pane=%q, want %%5", paneOps.killPane)
	}
}

func TestRuntimeController_Spawn(t *testing.T) {
	dispatcher := &fakeDispatch{}
	ctrl, err := NewRuntimeController(RuntimeControllerConfig{
		Dispatcher: dispatcher,
	})
	if err != nil {
		t.Fatalf("NewRuntimeController() error: %v", err)
	}

	if err := ctrl.Spawn(context.Background(), "codex", "Fix lint"); err != nil {
		t.Fatalf("Spawn() error: %v", err)
	}
	if dispatcher.req.AgentType != "codex" {
		t.Fatalf("agent_type=%q, want codex", dispatcher.req.AgentType)
	}
	if dispatcher.req.Prompt != "Fix lint" {
		t.Fatalf("prompt=%q, want %q", dispatcher.req.Prompt, "Fix lint")
	}
}

func TestRuntimeController_Send(t *testing.T) {
	sender := &fakeSender{}
	source := &fakePaneSource{
		logs:  map[string]string{"%3": "/tmp/%3.log"},
		state: map[string]fsm.State{"%3": fsm.StateWorking, "%5": fsm.StateWaitingInput},
	}
	ctrl, err := NewRuntimeController(RuntimeControllerConfig{
		Source: source,
		Sender: sender,
	})
	if err != nil {
		t.Fatalf("NewRuntimeController() error: %v", err)
	}

	if err := ctrl.Send(context.Background(), "%3", "%5"); err != nil {
		t.Fatalf("Send() error: %v", err)
	}
	if sender.req.FromPaneID != "%3" || sender.req.ToPaneID != "%5" {
		t.Fatalf("send request=%+v", sender.req)
	}
	if sender.req.FromLogPath != "/tmp/%3.log" {
		t.Fatalf("from log path=%q", sender.req.FromLogPath)
	}
}

func TestRuntimeController_SendMissingPane(t *testing.T) {
	source := &fakePaneSource{
		logs:  map[string]string{},
		state: map[string]fsm.State{"%5": fsm.StateWaitingInput},
	}
	ctrl, err := NewRuntimeController(RuntimeControllerConfig{
		Source: source,
		Sender: &fakeSender{},
	})
	if err != nil {
		t.Fatalf("NewRuntimeController() error: %v", err)
	}

	err = ctrl.Send(context.Background(), "%3", "%5")
	if err == nil {
		t.Fatal("Send() expected error")
	}
}

func TestRuntimeController_OpenLogs(t *testing.T) {
	source := &fakePaneSource{
		logs:  map[string]string{"%8": "/tmp/%8.log"},
		state: map[string]fsm.State{},
	}

	var opened string
	ctrl, err := NewRuntimeController(RuntimeControllerConfig{
		Source: source,
		OpenLog: func(_ context.Context, path string) error {
			opened = path
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewRuntimeController() error: %v", err)
	}

	if err := ctrl.OpenLogs(context.Background(), "%8"); err != nil {
		t.Fatalf("OpenLogs() error: %v", err)
	}
	if opened != "/tmp/%8.log" {
		t.Fatalf("opened path=%q, want /tmp/%%8.log", opened)
	}
}

func TestRuntimeController_PropagatesDependencyError(t *testing.T) {
	ctrl, err := NewRuntimeController(RuntimeControllerConfig{
		Dispatcher: &fakeDispatch{err: errors.New("spawn failed")},
	})
	if err != nil {
		t.Fatalf("NewRuntimeController() error: %v", err)
	}

	err = ctrl.Spawn(context.Background(), "codex", "")
	if err == nil {
		t.Fatal("Spawn() expected error")
	}
}
