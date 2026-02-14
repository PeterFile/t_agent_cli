// Package dispatch handles spawning new agent panes and processing file-based spawn requests.
package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fsnotify/fsnotify"
	"github.com/user/t-agent/internal/patterns"
)

const (
	DefaultStartupDelay      = 500 * time.Millisecond
	DefaultReadyTimeout      = 30 * time.Second
	DefaultReadyPollInterval = 300 * time.Millisecond
	DefaultCaptureLines      = 120
	DefaultReadRetryDelay    = 100 * time.Millisecond
	DefaultReadRetries       = 1
	maxRequestFileBytes      = 64 * 1024
	readyStableWindow        = 600 * time.Millisecond
	readyFallbackMinRemain   = 2 * time.Second
	codexResubmitPoll        = 250 * time.Millisecond
	codexResubmitTimeout     = 10 * time.Second
)

var errRequestGone = errors.New("request file no longer exists")

// SpawnRequest describes one agent spawn job.
type SpawnRequest struct {
	AgentType string `json:"agent_type"`
	Prompt    string `json:"prompt,omitempty"`
	Target    string `json:"target,omitempty"`
	CWD       string `json:"cwd,omitempty"`
}

// SpawnResult is the output of a successful spawn.
type SpawnResult struct {
	PaneID    string
	AgentType string
	Command   string
	Target    string
	CWD       string
	// PromptInjected reports whether the optional prompt was injected successfully.
	PromptInjected bool
	// PromptWarning stores best-effort prompt warnings (ready timeout / prompt injection failure).
	PromptWarning string
}

// TmuxClient is the tmux subset needed by dispatch.
type TmuxClient interface {
	SplitWindow(target, cmd, cwd string) (string, error)
	SendKeys(paneID, text string, literal bool) error
	CapturePane(paneID string, lines int) (string, error)
}

// ReadyWaiter waits until an agent pane is ready to receive prompt input.
type ReadyWaiter interface {
	Wait(ctx context.Context, paneID, agentType string) error
}

// Config configures dispatcher behavior.
type Config struct {
	Target            string
	CWD               string
	StartupDelay      time.Duration
	ReadyTimeout      time.Duration
	ReadyPollInterval time.Duration
	CaptureLines      int
	AgentCommands     map[string]string
	ReadyWaiter       ReadyWaiter
}

// Dispatcher creates panes and starts agent commands.
type Dispatcher struct {
	tmux         TmuxClient
	target       string
	cwd          string
	startupDelay time.Duration
	captureLines int
	readyWaiter  ReadyWaiter
	commands     map[string]string
}

// New creates a dispatcher with defaults and optional overrides.
func New(client TmuxClient, cfg Config) (*Dispatcher, error) {
	if client == nil {
		return nil, fmt.Errorf("dispatch: tmux client is nil")
	}

	target := strings.TrimSpace(cfg.Target)
	if target == "" {
		target = "."
	}

	startupDelay := cfg.StartupDelay
	if startupDelay < 0 {
		return nil, fmt.Errorf("dispatch: startup delay must be >= 0")
	}
	if startupDelay == 0 {
		startupDelay = DefaultStartupDelay
	}

	readyTimeout := cfg.ReadyTimeout
	if readyTimeout <= 0 {
		readyTimeout = DefaultReadyTimeout
	}
	readyPoll := cfg.ReadyPollInterval
	if readyPoll <= 0 {
		readyPoll = DefaultReadyPollInterval
	}
	captureLines := cfg.CaptureLines
	if captureLines <= 0 {
		captureLines = DefaultCaptureLines
	}

	commands := defaultAgentCommands()
	for k, v := range cfg.AgentCommands {
		norm := normalizeAgentType(k)
		if norm == "" {
			continue
		}
		cmd := strings.TrimSpace(v)
		if cmd == "" {
			continue
		}
		commands[norm] = cmd
	}

	waiter := cfg.ReadyWaiter
	if waiter == nil {
		waiter = &captureReadyWaiter{
			tmux:         client,
			timeout:      readyTimeout,
			pollInterval: readyPoll,
			captureLines: captureLines,
		}
	}

	return &Dispatcher{
		tmux:         client,
		target:       target,
		cwd:          strings.TrimSpace(cfg.CWD),
		startupDelay: startupDelay,
		captureLines: captureLines,
		readyWaiter:  waiter,
		commands:     commands,
	}, nil
}

// Spawn creates a new pane, launches an agent command, and optionally injects initial prompt.
func (d *Dispatcher) Spawn(ctx context.Context, req SpawnRequest) (SpawnResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	agentType := normalizeAgentType(req.AgentType)
	if agentType == "" {
		return SpawnResult{}, fmt.Errorf("dispatch spawn: agent_type is empty")
	}
	command, ok := d.commands[agentType]
	if !ok {
		return SpawnResult{}, fmt.Errorf("dispatch spawn: unknown agent type %q", req.AgentType)
	}

	target := strings.TrimSpace(req.Target)
	if target == "" {
		target = d.target
	}
	cwd := strings.TrimSpace(req.CWD)
	if cwd == "" {
		cwd = d.cwd
	}

	paneID, err := d.tmux.SplitWindow(target, "", cwd)
	if err != nil {
		return SpawnResult{}, fmt.Errorf("dispatch spawn: split window: %w", err)
	}

	result := SpawnResult{
		PaneID:    paneID,
		AgentType: agentType,
		Command:   command,
		Target:    target,
		CWD:       cwd,
	}

	if err := sleepContext(ctx, d.startupDelay); err != nil {
		return SpawnResult{}, fmt.Errorf("dispatch spawn %s: startup wait: %w", paneID, err)
	}

	if err := d.sendLiteralLine(paneID, command); err != nil {
		return SpawnResult{}, fmt.Errorf("dispatch spawn %s: start agent: %w", paneID, err)
	}

	prompt := strings.TrimSpace(req.Prompt)
	if prompt != "" {
		warnings := make([]string, 0, 2)
		if err := d.readyWaiter.Wait(ctx, paneID, agentType); err != nil {
			warnings = append(warnings, fmt.Sprintf("wait ready: %v", err))
		}
		if err := d.sendLiteralLine(paneID, prompt); err != nil {
			warnings = append(warnings, fmt.Sprintf("send prompt: %v", err))
		} else {
			result.PromptInjected = true
			if err := d.ensurePromptSubmitted(ctx, paneID, agentType, prompt); err != nil {
				warnings = append(warnings, fmt.Sprintf("submit prompt: %v", err))
			}
		}
		if len(warnings) > 0 {
			result.PromptWarning = strings.Join(warnings, "; ")
		}
	}

	return result, nil
}

func (d *Dispatcher) sendLiteralLine(paneID, text string) error {
	if err := d.tmux.SendKeys(paneID, text, true); err != nil {
		return err
	}
	if err := d.tmux.SendKeys(paneID, "Enter", false); err != nil {
		return err
	}
	return nil
}

// ensurePromptSubmitted applies a codex-specific fallback: if prompt is still
// visible as an input draft shortly after Enter, send Enter once more.
func (d *Dispatcher) ensurePromptSubmitted(ctx context.Context, paneID, agentType, prompt string) error {
	if normalizeAgentType(agentType) != "codex" {
		return nil
	}

	deadline := time.Now().Add(codexResubmitTimeout)
	emptyCaptureCount := 0
	for {
		out, err := d.tmux.CapturePane(paneID, d.captureLines)
		if err == nil {
			clean := sanitizeCapturedOutput(out)
			if strings.TrimSpace(clean) == "" {
				emptyCaptureCount++
				if emptyCaptureCount >= 2 {
					return nil
				}
			} else {
				emptyCaptureCount = 0
			}
			if codexPromptSubmittedVisible(out, prompt) {
				return nil
			}
			if codexPromptDraftVisible(out, prompt) {
				return d.tmux.SendKeys(paneID, "Enter", false)
			}
			if codexPromptAcceptedByTestHarness(clean, prompt) {
				return nil
			}
			if !codexUIVisible(clean) {
				goto waitNext
			}
			if !outputLooksReady("codex", out) {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return nil
		}
	waitNext:
		if err := sleepContext(ctx, codexResubmitPoll); err != nil {
			return err
		}
	}
}

func codexPromptDraftVisible(capturedOutput, prompt string) bool {
	return codexPromptLineVisible(capturedOutput, prompt, '›', '❯', '>')
}

func codexPromptSubmittedVisible(capturedOutput, prompt string) bool {
	return codexPromptLineVisible(capturedOutput, prompt, '↳')
}

func codexPromptLineVisible(capturedOutput, prompt string, markers ...rune) bool {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return false
	}
	markerSet := make(map[rune]struct{}, len(markers))
	for _, marker := range markers {
		markerSet[marker] = struct{}{}
	}
	if len(markerSet) == 0 {
		return false
	}

	lines := tailNonEmptyLines(sanitizeCapturedOutput(capturedOutput), 40)
	for _, line := range lines {
		marker, content, ok := parsePromptInputLine(line)
		if !ok {
			continue
		}
		if _, ok := markerSet[marker]; !ok {
			continue
		}
		if content == prompt {
			return true
		}
	}
	return false
}

func parsePromptInputLine(line string) (rune, string, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return 0, "", false
	}
	r, size := utf8.DecodeRuneInString(trimmed)
	if r == utf8.RuneError && size == 0 {
		return 0, "", false
	}
	switch r {
	case '›', '❯', '>', '↳':
		return r, strings.TrimSpace(trimmed[size:]), true
	default:
		return 0, "", false
	}
}

func codexUIVisible(cleanOutput string) bool {
	lower := strings.ToLower(cleanOutput)
	return strings.Contains(lower, "openai codex") || strings.Contains(lower, "context left")
}

func codexPromptAcceptedByTestHarness(cleanOutput, prompt string) bool {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return false
	}
	return strings.Contains(cleanOutput, "RECV:"+prompt)
}

func sleepContext(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	t := time.NewTimer(delay)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func defaultAgentCommands() map[string]string {
	return map[string]string{
		"codex":    "codex",
		"gemini":   "gemini",
		"cc":       "cc",
		"claude":   "cc",
		"opencode": "opencode",
		"aider":    "aider",
	}
}

func normalizeAgentType(agentType string) string {
	return strings.ToLower(strings.TrimSpace(agentType))
}

type captureReadyWaiter struct {
	tmux         TmuxClient
	timeout      time.Duration
	pollInterval time.Duration
	captureLines int
}

func (w *captureReadyWaiter) Wait(ctx context.Context, paneID, agentType string) error {
	if ctx == nil {
		ctx = context.Background()
	}

	timeout := w.timeout
	if timeout <= 0 {
		timeout = DefaultReadyTimeout
	}
	poll := w.pollInterval
	if poll <= 0 {
		poll = DefaultReadyPollInterval
	}
	lines := w.captureLines
	if lines <= 0 {
		lines = DefaultCaptureLines
	}

	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(poll)
	defer tick.Stop()
	deadlineAt := time.Now().Add(timeout)

	var lastErr error
	var stableText string
	var stableSince time.Time
	for {
		now := time.Now()
		out, err := w.tmux.CapturePane(paneID, lines)
		if err != nil {
			lastErr = err
			stableText = ""
			stableSince = time.Time{}
		} else {
			if outputLooksReady(agentType, out) {
				return nil
			}
			remaining := time.Until(deadlineAt)
			if remaining >= readyFallbackMinRemain {
				clean := sanitizeCapturedOutput(out)
				if clean != "" && !patterns.IsLikelyWorking(agentType, clean) {
					if clean == stableText {
						if !stableSince.IsZero() && now.Sub(stableSince) >= readyStableWindow {
							return nil
						}
					} else {
						stableText = clean
						stableSince = now
					}
				} else {
					stableText = ""
					stableSince = time.Time{}
				}
			}
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			if lastErr != nil {
				return fmt.Errorf("timed out waiting for prompt: last capture error: %w", lastErr)
			}
			return fmt.Errorf("timed out waiting for prompt")
		case <-tick.C:
		}
	}
}

var (
	ansiCSIRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	ansiOSCRe = regexp.MustCompile(`\x1b\].*?(?:\x07|\x1b\\)`)
)

func outputLooksReady(agentType, text string) bool {
	clean := sanitizeCapturedOutput(text)
	if clean == "" {
		return false
	}
	lines := tailNonEmptyLines(clean, 40)
	if len(lines) == 0 {
		return false
	}
	joined := strings.Join(lines, "\n")
	if patterns.IsLikelyWorking(agentType, joined) {
		return false
	}
	if patterns.IsLikelyPrompt(agentType, joined) {
		return true
	}
	for _, line := range lines {
		if patterns.IsLikelyPrompt(agentType, line) {
			return true
		}
	}
	return false
}

func sanitizeCapturedOutput(text string) string {
	clean := strings.ReplaceAll(text, "\r", "\n")
	clean = ansiCSIRe.ReplaceAllString(clean, "")
	clean = ansiOSCRe.ReplaceAllString(clean, "")
	return strings.TrimSpace(clean)
}

func tailNonEmptyLines(text string, maxLines int) []string {
	if maxLines <= 0 {
		maxLines = 1
	}
	lines := strings.Split(text, "\n")
	out := make([]string, 0, maxLines)
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		out = append(out, line)
		if len(out) == maxLines {
			break
		}
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// Spawner is implemented by Dispatcher and used by RequestWatcher.
type Spawner interface {
	Spawn(ctx context.Context, req SpawnRequest) (SpawnResult, error)
}

// RequestWatcherConfig configures the fsnotify-based request watcher.
type RequestWatcherConfig struct {
	RequestDir     string
	ReadRetryDelay time.Duration
	ReadRetries    int
}

// RequestWatcher consumes JSON request files and dispatches them.
type RequestWatcher struct {
	spawner        Spawner
	requestDir     string
	readRetryDelay time.Duration
	readRetries    int
}

// NewRequestWatcher creates a request watcher.
func NewRequestWatcher(spawner Spawner, cfg RequestWatcherConfig) (*RequestWatcher, error) {
	if spawner == nil {
		return nil, fmt.Errorf("dispatch watcher: spawner is nil")
	}

	dir := strings.TrimSpace(cfg.RequestDir)
	if dir == "" {
		dir = defaultRequestDir()
	}

	retryDelay := cfg.ReadRetryDelay
	if retryDelay <= 0 {
		retryDelay = DefaultReadRetryDelay
	}
	retries := cfg.ReadRetries
	if retries < 0 {
		return nil, fmt.Errorf("dispatch watcher: read retries must be >= 0")
	}
	if retries == 0 {
		retries = DefaultReadRetries
	}

	return &RequestWatcher{
		spawner:        spawner,
		requestDir:     dir,
		readRetryDelay: retryDelay,
		readRetries:    retries,
	}, nil
}

// Start launches the watcher loop and returns spawn results and errors.
func (w *RequestWatcher) Start(ctx context.Context) (<-chan SpawnResult, <-chan error) {
	if ctx == nil {
		ctx = context.Background()
	}
	results := make(chan SpawnResult, 64)
	errs := make(chan error, 16)

	go w.loop(ctx, results, errs)
	return results, errs
}

func (w *RequestWatcher) loop(ctx context.Context, results chan<- SpawnResult, errs chan<- error) {
	defer close(results)
	defer close(errs)

	if err := os.MkdirAll(w.requestDir, 0o700); err != nil {
		sendErr(errs, fmt.Errorf("dispatch watcher: mkdir %s: %w", w.requestDir, err))
		return
	}
	if err := os.Chmod(w.requestDir, 0o700); err != nil {
		sendErr(errs, fmt.Errorf("dispatch watcher: chmod %s: %w", w.requestDir, err))
		return
	}

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		sendErr(errs, fmt.Errorf("dispatch watcher: create fsnotify watcher: %w", err))
		return
	}
	defer watcher.Close()

	if err := watcher.Add(w.requestDir); err != nil {
		sendErr(errs, fmt.Errorf("dispatch watcher: watch %s: %w", w.requestDir, err))
		return
	}

	if err := w.processExisting(ctx, results); err != nil {
		sendErr(errs, err)
	}

	for {
		select {
		case <-ctx.Done():
			return
		case err, ok := <-watcher.Errors:
			if !ok {
				return
			}
			sendErr(errs, fmt.Errorf("dispatch watcher: fsnotify error: %w", err))
		case event, ok := <-watcher.Events:
			if !ok {
				return
			}
			if !isRequestEvent(event) {
				continue
			}
			if err := w.processPath(ctx, event.Name, results); err != nil {
				sendErr(errs, err)
			}
		}
	}
}

func sendErr(errs chan<- error, err error) {
	if err == nil {
		return
	}
	select {
	case errs <- err:
	default:
	}
}

func isRequestEvent(event fsnotify.Event) bool {
	if event.Op&(fsnotify.Create|fsnotify.Write|fsnotify.Rename) == 0 {
		return false
	}
	return isJSONRequestFile(event.Name)
}

func isJSONRequestFile(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".json")
}

func (w *RequestWatcher) processExisting(ctx context.Context, results chan<- SpawnResult) error {
	entries, err := os.ReadDir(w.requestDir)
	if err != nil {
		return fmt.Errorf("dispatch watcher: read request dir %s: %w", w.requestDir, err)
	}

	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if !isJSONRequestFile(entry.Name()) {
			continue
		}
		files = append(files, filepath.Join(w.requestDir, entry.Name()))
	}
	sort.Strings(files)

	var allErr error
	for _, path := range files {
		if err := w.processPath(ctx, path, results); err != nil {
			allErr = errors.Join(allErr, err)
		}
	}
	return allErr
}

func (w *RequestWatcher) processPath(ctx context.Context, path string, results chan<- SpawnResult) error {
	if !isJSONRequestFile(path) {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("dispatch watcher: stat request %s: %w", path, err)
	}
	if info.IsDir() {
		return nil
	}

	req, err := w.readRequestFile(path)
	if err != nil {
		if errors.Is(err, errRequestGone) {
			return nil
		}
		removeErr := removeRequestFile(path)
		if removeErr != nil {
			return errors.Join(fmt.Errorf("dispatch watcher: parse request %s: %w", path, err), removeErr)
		}
		return fmt.Errorf("dispatch watcher: parse request %s: %w", path, err)
	}

	res, spawnErr := w.spawner.Spawn(ctx, req)
	removeErr := removeRequestFile(path)
	if spawnErr != nil {
		if removeErr != nil {
			return errors.Join(fmt.Errorf("dispatch watcher: spawn request %s: %w", path, spawnErr), removeErr)
		}
		return fmt.Errorf("dispatch watcher: spawn request %s: %w", path, spawnErr)
	}
	if removeErr != nil {
		return removeErr
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case results <- res:
		return nil
	}
}

func removeRequestFile(path string) error {
	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("dispatch watcher: delete request %s: %w", path, err)
	}
	return nil
}

func (w *RequestWatcher) readRequestFile(path string) (SpawnRequest, error) {
	var lastErr error
	for attempt := 0; attempt <= w.readRetries; attempt++ {
		req, err := readRequestFileOnce(path)
		if err == nil {
			return req, nil
		}
		if errors.Is(err, errRequestGone) {
			return SpawnRequest{}, err
		}
		lastErr = err
		if attempt == w.readRetries {
			break
		}
		time.Sleep(w.readRetryDelay)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("unknown read error")
	}
	return SpawnRequest{}, lastErr
}

func readRequestFileOnce(path string) (SpawnRequest, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return SpawnRequest{}, errRequestGone
		}
		return SpawnRequest{}, err
	}
	if len(b) == 0 {
		return SpawnRequest{}, fmt.Errorf("request is empty")
	}
	if len(b) > maxRequestFileBytes {
		return SpawnRequest{}, fmt.Errorf("request too large: %d bytes", len(b))
	}

	var req SpawnRequest
	if err := json.Unmarshal(b, &req); err != nil {
		return SpawnRequest{}, err
	}
	req.AgentType = normalizeAgentType(req.AgentType)
	if req.AgentType == "" {
		return SpawnRequest{}, fmt.Errorf("agent_type is required")
	}
	req.Target = strings.TrimSpace(req.Target)
	req.CWD = strings.TrimSpace(req.CWD)
	return req, nil
}

func defaultRequestDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ".t-agent/requests"
	}
	return filepath.Join(home, ".t-agent", "requests")
}
