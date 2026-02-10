// Package context handles cross-pane log extraction and closed-loop context injection.
package context

import (
	stdctx "context"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/user/t-agent/internal/fsm"
)

const (
	DefaultExtractLines = 80
	DefaultPollInterval = 250 * time.Millisecond
	DefaultWaitTimeout  = 30 * time.Second
)

// TmuxClient is the tmux subset needed to inject context into a pane.
type TmuxClient interface {
	SendKeys(paneID, text string, literal bool) error
}

// PaneStateReader provides the target pane state for closed-loop injection.
type PaneStateReader interface {
	PaneState(paneID string) (fsm.State, bool)
}

// Config configures context sender behavior.
type Config struct {
	ExtractLines int
	PollInterval time.Duration
	WaitTimeout  time.Duration
}

// SendRequest is one context-pass action from source pane to target pane.
type SendRequest struct {
	FromPaneID  string
	FromLogPath string
	ToPaneID    string
	Lines       int
}

// Sender extracts context from logs and injects it to target pane when ready.
type Sender struct {
	tmux         TmuxClient
	states       PaneStateReader
	extractLines int
	pollInterval time.Duration
	waitTimeout  time.Duration
}

// NewSender creates a context sender.
func NewSender(tmux TmuxClient, states PaneStateReader, cfg Config) (*Sender, error) {
	if tmux == nil {
		return nil, fmt.Errorf("context sender: tmux client is nil")
	}
	if states == nil {
		return nil, fmt.Errorf("context sender: pane state reader is nil")
	}

	extractLines := cfg.ExtractLines
	if extractLines <= 0 {
		extractLines = DefaultExtractLines
	}
	pollInterval := cfg.PollInterval
	if pollInterval <= 0 {
		pollInterval = DefaultPollInterval
	}
	waitTimeout := cfg.WaitTimeout
	if waitTimeout <= 0 {
		waitTimeout = DefaultWaitTimeout
	}

	return &Sender{
		tmux:         tmux,
		states:       states,
		extractLines: extractLines,
		pollInterval: pollInterval,
		waitTimeout:  waitTimeout,
	}, nil
}

// Send performs extract + closed-loop wait + literal paste + enter.
func (s *Sender) Send(ctx stdctx.Context, req SendRequest) (string, error) {
	if ctx == nil {
		ctx = stdctx.Background()
	}

	fromPane := strings.TrimSpace(req.FromPaneID)
	toPane := strings.TrimSpace(req.ToPaneID)
	logPath := strings.TrimSpace(req.FromLogPath)
	if fromPane == "" {
		return "", fmt.Errorf("context send: source pane ID is empty")
	}
	if toPane == "" {
		return "", fmt.Errorf("context send: target pane ID is empty")
	}
	if logPath == "" {
		return "", fmt.Errorf("context send %s -> %s: source log path is empty", fromPane, toPane)
	}

	lines := req.Lines
	if lines <= 0 {
		lines = s.extractLines
	}
	summary, err := ExtractRecentLines(logPath, lines)
	if err != nil {
		return "", fmt.Errorf("context send %s -> %s: extract logs: %w", fromPane, toPane, err)
	}
	if strings.TrimSpace(summary) == "" {
		return "", fmt.Errorf("context send %s -> %s: no meaningful lines found in source log", fromPane, toPane)
	}

	if err := s.waitForInput(ctx, toPane); err != nil {
		return "", err
	}

	payload := formatPayload(fromPane, summary)
	if err := s.tmux.SendKeys(toPane, payload, true); err != nil {
		return "", fmt.Errorf("context send %s -> %s: inject payload: %w", fromPane, toPane, err)
	}
	if err := s.tmux.SendKeys(toPane, "Enter", false); err != nil {
		return "", fmt.Errorf("context send %s -> %s: send enter: %w", fromPane, toPane, err)
	}
	return payload, nil
}

func (s *Sender) waitForInput(ctx stdctx.Context, paneID string) error {
	timeout := time.NewTimer(s.waitTimeout)
	defer timeout.Stop()
	ticker := time.NewTicker(s.pollInterval)
	defer ticker.Stop()

	lastState := fsm.StateUnknown
	for {
		state, ok := s.states.PaneState(paneID)
		if ok {
			lastState = state
			if state == fsm.StateWaitingInput {
				return nil
			}
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout.C:
			return fmt.Errorf("context send to %s: timeout waiting for WAITING_INPUT (last state=%q)", paneID, lastState)
		case <-ticker.C:
		}
	}
}

func formatPayload(fromPaneID, body string) string {
	return fmt.Sprintf("Context from %s:\n%s", fromPaneID, body)
}

// ExtractRecentLines reads cleaned log file and returns last N meaningful lines.
func ExtractRecentLines(path string, maxLines int) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("extract lines: log path is empty")
	}
	if maxLines <= 0 {
		return "", fmt.Errorf("extract lines: max lines must be > 0")
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}

	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if isSpinnerLine(trimmed) {
			continue
		}
		cleaned = append(cleaned, trimmed)
	}
	if len(cleaned) > maxLines {
		cleaned = cleaned[len(cleaned)-maxLines:]
	}
	return strings.Join(cleaned, "\n"), nil
}

func isSpinnerLine(line string) bool {
	if line == "" {
		return false
	}
	for _, r := range line {
		if unicode.IsSpace(r) {
			continue
		}
		if _, ok := spinnerRunes[r]; !ok {
			return false
		}
	}
	return true
}

var spinnerRunes = map[rune]struct{}{
	'|':  {},
	'/':  {},
	'\\': {},
	'-':  {},
	'⠋':  {},
	'⠙':  {},
	'⠹':  {},
	'⠸':  {},
	'⠼':  {},
	'⠴':  {},
	'⠦':  {},
	'⠧':  {},
	'⠇':  {},
	'⠏':  {},
}
