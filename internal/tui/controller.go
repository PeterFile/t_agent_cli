package tui

import (
	stdctx "context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	agentctx "github.com/user/t-agent/internal/context"
	"github.com/user/t-agent/internal/dispatch"
	"github.com/user/t-agent/internal/fsm"
	"github.com/user/t-agent/internal/orchestrator"
)

// PaneOps controls pane focus and lifecycle through tmux.
type PaneOps interface {
	SelectPane(paneID string) error
	KillPane(paneID string) error
}

// SpawnDispatcher creates new panes and launches agent processes.
type SpawnDispatcher interface {
	Spawn(ctx stdctx.Context, req dispatch.SpawnRequest) (dispatch.SpawnResult, error)
}

// ContextSender sends extracted context from one pane to another.
type ContextSender interface {
	Send(ctx stdctx.Context, req agentctx.SendRequest) (string, error)
}

// PaneStateSource exposes pane state and log metadata.
type PaneStateSource interface {
	PaneLogPath(paneID string) (string, bool)
	PaneState(paneID string) (fsm.State, bool)
	Snapshot() []orchestrator.PaneStatus
}

// RuntimeControllerConfig wires production dependencies for TUI commands.
type RuntimeControllerConfig struct {
	PaneOps    PaneOps
	Dispatcher SpawnDispatcher
	Sender     ContextSender
	Source     PaneStateSource
	OpenLog    func(ctx stdctx.Context, path string) error
}

// RuntimeController is the production implementation of Controller.
type RuntimeController struct {
	paneOps    PaneOps
	dispatcher SpawnDispatcher
	sender     ContextSender
	source     PaneStateSource
	openLog    func(ctx stdctx.Context, path string) error
}

// NewRuntimeController creates a production-grade controller for TUI actions.
func NewRuntimeController(cfg RuntimeControllerConfig) (*RuntimeController, error) {
	openLog := cfg.OpenLog
	if openLog == nil {
		openLog = defaultOpenLog
	}
	return &RuntimeController{
		paneOps:    cfg.PaneOps,
		dispatcher: cfg.Dispatcher,
		sender:     cfg.Sender,
		source:     cfg.Source,
		openLog:    openLog,
	}, nil
}

func (c *RuntimeController) FocusPane(_ stdctx.Context, paneID string) error {
	if c.paneOps == nil {
		return fmt.Errorf("focus pane %s: pane ops unavailable", paneID)
	}
	paneID = strings.TrimSpace(paneID)
	if paneID == "" {
		return fmt.Errorf("focus pane: pane ID is empty")
	}
	if err := c.paneOps.SelectPane(paneID); err != nil {
		return fmt.Errorf("focus pane %s: %w", paneID, err)
	}
	return nil
}

func (c *RuntimeController) Spawn(ctx stdctx.Context, agentType, prompt string) error {
	if c.dispatcher == nil {
		return fmt.Errorf("spawn %s: dispatcher unavailable", agentType)
	}
	agentType = strings.TrimSpace(agentType)
	if agentType == "" {
		return fmt.Errorf("spawn: agent type is empty")
	}
	_, err := c.dispatcher.Spawn(ctx, dispatch.SpawnRequest{
		AgentType: agentType,
		Prompt:    strings.TrimSpace(prompt),
	})
	if err != nil {
		return fmt.Errorf("spawn %s: %w", agentType, err)
	}
	return nil
}

func (c *RuntimeController) Send(ctx stdctx.Context, fromPaneID, toPaneID string) error {
	if c.sender == nil {
		return fmt.Errorf("send %s -> %s: sender unavailable", fromPaneID, toPaneID)
	}
	if c.source == nil {
		return fmt.Errorf("send %s -> %s: source unavailable", fromPaneID, toPaneID)
	}

	fromPaneID = strings.TrimSpace(fromPaneID)
	toPaneID = strings.TrimSpace(toPaneID)
	if fromPaneID == "" || toPaneID == "" {
		return fmt.Errorf("send: pane IDs must be non-empty")
	}

	fromLogPath, ok := c.source.PaneLogPath(fromPaneID)
	if !ok || strings.TrimSpace(fromLogPath) == "" {
		fromLogPath, ok = findLogPathFromSnapshot(c.source.Snapshot(), fromPaneID)
		if !ok {
			return fmt.Errorf("send %s -> %s: source pane log path not found", fromPaneID, toPaneID)
		}
	}
	if _, ok := c.source.PaneState(toPaneID); !ok {
		return fmt.Errorf("send %s -> %s: target pane not tracked", fromPaneID, toPaneID)
	}

	_, err := c.sender.Send(ctx, agentctx.SendRequest{
		FromPaneID:  fromPaneID,
		FromLogPath: fromLogPath,
		ToPaneID:    toPaneID,
	})
	if err != nil {
		return fmt.Errorf("send %s -> %s: %w", fromPaneID, toPaneID, err)
	}
	return nil
}

func (c *RuntimeController) OpenLogs(ctx stdctx.Context, paneID string) error {
	paneID = strings.TrimSpace(paneID)
	if paneID == "" {
		return fmt.Errorf("open logs: pane ID is empty")
	}
	if c.source == nil {
		return fmt.Errorf("open logs %s: source unavailable", paneID)
	}
	path, ok := c.source.PaneLogPath(paneID)
	if !ok || strings.TrimSpace(path) == "" {
		path, ok = findLogPathFromSnapshot(c.source.Snapshot(), paneID)
		if !ok {
			return fmt.Errorf("open logs %s: pane log path not found", paneID)
		}
	}
	if err := c.openLog(ctx, path); err != nil {
		return fmt.Errorf("open logs %s: %w", paneID, err)
	}
	return nil
}

func (c *RuntimeController) KillPane(_ stdctx.Context, paneID string) error {
	if c.paneOps == nil {
		return fmt.Errorf("kill pane %s: pane ops unavailable", paneID)
	}
	paneID = strings.TrimSpace(paneID)
	if paneID == "" {
		return fmt.Errorf("kill pane: pane ID is empty")
	}
	if err := c.paneOps.KillPane(paneID); err != nil {
		return fmt.Errorf("kill pane %s: %w", paneID, err)
	}
	return nil
}

func findLogPathFromSnapshot(panes []orchestrator.PaneStatus, paneID string) (string, bool) {
	for _, pane := range panes {
		if pane.PaneID != paneID {
			continue
		}
		if strings.TrimSpace(pane.LogPath) == "" {
			return "", false
		}
		return pane.LogPath, true
	}
	return "", false
}

func defaultOpenLog(ctx stdctx.Context, path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return fmt.Errorf("log path is empty")
	}

	editor := strings.TrimSpace(os.Getenv("EDITOR"))
	if editor == "" {
		editor = "less"
	}
	cmd := exec.CommandContext(ctx, editor, path)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("run %s %s: %w", editor, path, err)
	}
	return nil
}
