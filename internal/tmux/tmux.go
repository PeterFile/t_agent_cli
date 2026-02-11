// Package tmux provides a thin wrapper around the tmux CLI.
// All tmux interactions in the project MUST go through this package.
package tmux

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// Pane represents a single tmux pane with its metadata.
type Pane struct {
	ID             string // e.g. %3
	SessionID      string // e.g. $1
	SessionName    string // e.g. 1-main
	WindowIndex    int
	PaneIndex      int
	CurrentCommand string // e.g. codex, gemini, bash
	CurrentPath    string
	PID            int
	Active         bool
}

// Commander abstracts tmux command execution for testability.
type Commander interface {
	Run(args ...string) ([]byte, error)
}

// ExecCommander executes real tmux commands via exec.Command.
type ExecCommander struct{}

func (e *ExecCommander) Run(args ...string) ([]byte, error) {
	return exec.Command("tmux", args...).CombinedOutput()
}

// Client wraps a Commander to provide high-level tmux operations.
type Client struct {
	cmd Commander
}

// NewClient creates a Client with the given Commander.
func NewClient(cmd Commander) *Client {
	return &Client{cmd: cmd}
}

// New creates a Client using the real ExecCommander.
func New() *Client {
	return NewClient(&ExecCommander{})
}

// pane format fields, tab-separated
const paneFormat = "#{pane_id}\t#{session_id}\t#{session_name}\t#{window_index}\t#{pane_index}\t#{pane_current_command}\t#{pane_current_path}\t#{pane_pid}\t#{pane_active}"

// ListPanes returns all panes across all sessions (session==""),
// or panes within a specific session.
func (c *Client) ListPanes(session string) ([]Pane, error) {
	args := []string{"list-panes", "-F", paneFormat}
	if session == "" {
		args = append(args, "-a")
	} else {
		args = append(args, "-t", session)
	}

	out, err := c.cmd.Run(args...)
	if err != nil {
		return nil, fmt.Errorf("list-panes: %w (%s)", err, strings.TrimSpace(string(out)))
	}

	lines := strings.Split(strings.TrimRight(string(out), "\r\n"), "\n")
	var panes []Pane
	var malformedCount int
	var firstParseErr error
	for i, line := range lines {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		p, err := parsePaneLine(line)
		if err != nil {
			malformedCount++
			if firstParseErr == nil {
				firstParseErr = fmt.Errorf("line %d: %w", i+1, err)
			}
			continue
		}
		panes = append(panes, p)
	}
	if malformedCount > 0 {
		return panes, fmt.Errorf("list-panes: %d malformed pane line(s), first error: %w", malformedCount, firstParseErr)
	}
	return panes, nil
}

func parsePaneLine(line string) (Pane, error) {
	fields := strings.Split(line, "\t")
	if len(fields) != 9 {
		return Pane{}, fmt.Errorf("expected 9 fields, got %d", len(fields))
	}

	winIdx, err := strconv.Atoi(fields[3])
	if err != nil {
		return Pane{}, fmt.Errorf("parse window_index: %w", err)
	}
	paneIdx, err := strconv.Atoi(fields[4])
	if err != nil {
		return Pane{}, fmt.Errorf("parse pane_index: %w", err)
	}
	pid, err := strconv.Atoi(fields[7])
	if err != nil {
		return Pane{}, fmt.Errorf("parse pane_pid: %w", err)
	}

	return Pane{
		ID:             fields[0],
		SessionID:      fields[1],
		SessionName:    fields[2],
		WindowIndex:    winIdx,
		PaneIndex:      paneIdx,
		CurrentCommand: fields[5],
		CurrentPath:    fields[6],
		PID:            pid,
		Active:         fields[8] == "1",
	}, nil
}

// PipePane attaches a pipe-pane to capture output to logPath.
func (c *Client) PipePane(paneID, logPath string) error {
	out, err := c.cmd.Run("pipe-pane", "-t", paneID, fmt.Sprintf("cat >> %s", shellSingleQuote(logPath)))
	if err != nil {
		return fmt.Errorf("pipe-pane %s: %w (%s)", paneID, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

// UnpipePane detaches pipe-pane from a pane.
func (c *Client) UnpipePane(paneID string) error {
	out, err := c.cmd.Run("pipe-pane", "-t", paneID)
	if err != nil {
		return fmt.Errorf("unpipe-pane %s: %w (%s)", paneID, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// SendKeys sends text to a pane. If literal is true, uses -l flag
// for safe pasting of arbitrary text (avoids interpreting special keys).
func (c *Client) SendKeys(paneID, text string, literal bool) error {
	args := []string{"send-keys", "-t", paneID}
	if literal {
		args = append(args, "-l")
	}
	args = append(args, text)

	out, err := c.cmd.Run(args...)
	if err != nil {
		return fmt.Errorf("send-keys %s: %w (%s)", paneID, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// SplitWindow creates a new pane by splitting target, optionally running cmd
// in the given cwd. Returns the new pane ID.
func (c *Client) SplitWindow(target, cmd, cwd string) (string, error) {
	args := []string{"split-window", "-h", "-P", "-F", "#{pane_id}", "-t", target}
	if cwd != "" {
		args = append(args, "-c", cwd)
	}
	if cmd != "" {
		args = append(args, cmd)
	}

	out, err := c.cmd.Run(args...)
	if err != nil {
		return "", fmt.Errorf("split-window %s: %w (%s)", target, err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// CapturePane captures the visible content (last N lines) of a pane.
// This is a fallback mechanism; prefer pipe-pane for continuous capture.
func (c *Client) CapturePane(paneID string, lines int) (string, error) {
	if lines <= 0 {
		return "", fmt.Errorf("capture-pane %s: lines must be > 0 (got %d)", paneID, lines)
	}
	startLine := fmt.Sprintf("-%d", lines)
	out, err := c.cmd.Run("capture-pane", "-p", "-t", paneID, "-S", startLine)
	if err != nil {
		return "", fmt.Errorf("capture-pane %s: %w (%s)", paneID, err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// SelectPane focuses the target pane in tmux.
func (c *Client) SelectPane(paneID string) error {
	out, err := c.cmd.Run("select-pane", "-t", paneID)
	if err != nil {
		return fmt.Errorf("select-pane %s: %w (%s)", paneID, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// KillPane terminates one pane.
func (c *Client) KillPane(paneID string) error {
	out, err := c.cmd.Run("kill-pane", "-t", paneID)
	if err != nil {
		return fmt.Errorf("kill-pane %s: %w (%s)", paneID, err, strings.TrimSpace(string(out)))
	}
	return nil
}
