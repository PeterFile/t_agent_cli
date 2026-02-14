// Package tmux provides a thin wrapper around the tmux CLI.
// All tmux interactions in the project MUST go through this package.
package tmux

import (
	"fmt"
	"os/exec"
	"sort"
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
	runSplit := func(t string) (string, []byte, error) {
		out, err := c.cmd.Run(splitWindowArgs(t, cmd, cwd)...)
		if err == nil {
			return strings.TrimSpace(string(out)), out, nil
		}
		return "", out, err
	}

	origID, origOut, origErr := runSplit(target)
	if origErr == nil {
		return origID, nil
	}

	lastTarget := target
	lastOut := origOut
	lastErr := origErr

	missing := extractMissingSessionName(string(lastOut))
	if missing != "" {
		if retryTarget, ok := c.resolveSessionTargetAlias(lastTarget, missing); ok && retryTarget != lastTarget {
			retryID, retryOut, retryErr := runSplit(retryTarget)
			if retryErr == nil {
				return retryID, nil
			}
			lastTarget = retryTarget
			lastOut = retryOut
			lastErr = retryErr
		}
	}

	if isMissingWindowOrPaneError(string(lastOut)) {
		if paneTarget, ok := c.resolveSessionAnchorPaneTarget(lastTarget); ok && paneTarget != lastTarget {
			retryID, retryOut, retryErr := runSplit(paneTarget)
			if retryErr == nil {
				return retryID, nil
			}
			return "", fmt.Errorf(
				"split-window %s: %w (%s); retry split-window %s: %w (%s)",
				lastTarget,
				lastErr,
				strings.TrimSpace(string(lastOut)),
				paneTarget,
				retryErr,
				strings.TrimSpace(string(retryOut)),
			)
		}
	}

	if lastTarget != target {
		return "", fmt.Errorf(
			"split-window %s: %w (%s); retry split-window %s: %w (%s)",
			target,
			origErr,
			strings.TrimSpace(string(origOut)),
			lastTarget,
			lastErr,
			strings.TrimSpace(string(lastOut)),
		)
	}
	return "", fmt.Errorf("split-window %s: %w (%s)", target, lastErr, strings.TrimSpace(string(lastOut)))
}

func splitWindowArgs(target, cmd, cwd string) []string {
	args := []string{"split-window", "-h", "-P", "-F", "#{pane_id}", "-t", target}
	if cwd != "" {
		args = append(args, "-c", cwd)
	}
	if cmd != "" {
		args = append(args, cmd)
	}
	return args
}

func (c *Client) resolveSessionTargetAlias(target, missing string) (string, bool) {
	sessionPart, suffix, hasSuffix := strings.Cut(target, ":")
	sessionPart = strings.TrimSpace(sessionPart)
	if sessionPart == "" {
		return "", false
	}
	if !isSameSessionToken(sessionPart, missing) {
		return "", false
	}

	panes, err := c.ListPanes("")
	if err != nil {
		return "", false
	}
	sessionSet := make(map[string]struct{})
	for _, pane := range panes {
		name := strings.TrimSpace(pane.SessionName)
		if name == "" {
			continue
		}
		sessionSet[name] = struct{}{}
	}
	sessions := make([]string, 0, len(sessionSet))
	for name := range sessionSet {
		sessions = append(sessions, name)
	}
	sort.Strings(sessions)

	resolved, ok := selectSessionAlias(sessions, missing)
	if !ok {
		return "", false
	}
	if hasSuffix {
		return resolved + ":" + suffix, true
	}
	return resolved, true
}

func extractMissingSessionName(out string) string {
	const marker = "can't find session:"
	lower := strings.ToLower(out)
	idx := strings.Index(lower, marker)
	if idx < 0 {
		return ""
	}
	raw := strings.TrimSpace(out[idx+len(marker):])
	if raw == "" {
		return ""
	}
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return ""
	}
	return strings.Trim(fields[0], `"'`)
}

func isMissingWindowOrPaneError(out string) bool {
	lower := strings.ToLower(out)
	return strings.Contains(lower, "can't find window:") || strings.Contains(lower, "can't find pane:")
}

func isSameSessionToken(targetSession, missing string) bool {
	targetSession = strings.TrimSpace(targetSession)
	missing = strings.TrimSpace(missing)
	if targetSession == "" || missing == "" {
		return false
	}
	if targetSession == missing {
		return true
	}
	return normalizeSessionAlias(targetSession) == normalizeSessionAlias(missing)
}

func selectSessionAlias(sessions []string, missing string) (string, bool) {
	missing = strings.TrimSpace(missing)
	if missing == "" {
		return "", false
	}
	for _, name := range sessions {
		if name == missing {
			return name, true
		}
	}

	wantAlias := normalizeSessionAlias(missing)
	if wantAlias == "" {
		return "", false
	}
	candidates := make([]string, 0, 4)
	for _, name := range sessions {
		if normalizeSessionAlias(name) == wantAlias {
			candidates = append(candidates, name)
		}
	}
	if len(candidates) == 1 {
		return candidates[0], true
	}
	return "", false
}

func normalizeSessionAlias(session string) string {
	session = strings.TrimSpace(session)
	for {
		idx := strings.IndexAny(session, "-_")
		if idx <= 0 {
			return session
		}
		prefix := session[:idx]
		if strings.Trim(prefix, "0123456789") != "" {
			return session
		}
		session = session[idx+1:]
	}
}

func (c *Client) resolveSessionAnchorPaneTarget(target string) (string, bool) {
	session, ok := parseTargetSessionName(target)
	if !ok {
		return "", false
	}
	panes, err := c.ListPanes(session)
	if err != nil || len(panes) == 0 {
		return "", false
	}
	anchorID := pickSessionAnchorPaneID(panes)
	if strings.TrimSpace(anchorID) == "" {
		return "", false
	}
	return anchorID, true
}

func parseTargetSessionName(target string) (string, bool) {
	target = strings.TrimSpace(target)
	if target == "" || strings.HasPrefix(target, "%") || strings.HasPrefix(target, "@") {
		return "", false
	}
	session, _, _ := strings.Cut(target, ":")
	session = strings.TrimSpace(session)
	if session == "" {
		return "", false
	}
	return session, true
}

func pickSessionAnchorPaneID(panes []Pane) string {
	sorted := make([]Pane, len(panes))
	copy(sorted, panes)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].WindowIndex != sorted[j].WindowIndex {
			return sorted[i].WindowIndex < sorted[j].WindowIndex
		}
		if sorted[i].PaneIndex != sorted[j].PaneIndex {
			return sorted[i].PaneIndex < sorted[j].PaneIndex
		}
		return sorted[i].ID < sorted[j].ID
	})
	for _, pane := range sorted {
		if pane.Active && strings.TrimSpace(pane.ID) != "" {
			return pane.ID
		}
	}
	return strings.TrimSpace(sorted[0].ID)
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
