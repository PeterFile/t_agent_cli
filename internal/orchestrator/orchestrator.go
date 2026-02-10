// Package orchestrator ties all modules together and runs the main event loop.
package orchestrator

import (
	stdctx "context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/user/t-agent/internal/discovery"
	"github.com/user/t-agent/internal/dispatch"
	"github.com/user/t-agent/internal/fsm"
	"github.com/user/t-agent/internal/logpipe"
	"github.com/user/t-agent/internal/patterns"
	"github.com/user/t-agent/internal/registry"
	"github.com/user/t-agent/internal/tmux"
)

const (
	DefaultTailPoll   = 200 * time.Millisecond
	DefaultSummaryLen = 220
)

// UpdateType describes orchestrator output event kinds.
type UpdateType string

const (
	UpdatePaneAdded        UpdateType = "PaneAdded"
	UpdatePaneRemoved      UpdateType = "PaneRemoved"
	UpdatePaneStateChanged UpdateType = "PaneStateChanged"
	UpdateSpawned          UpdateType = "Spawned"
	UpdateError            UpdateType = "Error"
)

// PaneStatus is the in-memory snapshot used by TUI and context passing.
type PaneStatus struct {
	PaneID      string
	SessionName string
	AgentType   string
	State       fsm.State
	Summary     string
	StartedAt   time.Time
	LogPath     string
}

// Update is published to subscribers whenever state changes.
type Update struct {
	Type  UpdateType
	Pane  PaneStatus
	Spawn dispatch.SpawnResult
	Err   error
	At    time.Time
}

// Discovery provides pane lifecycle events.
type Discovery interface {
	Start(ctx stdctx.Context) (<-chan discovery.Event, <-chan error)
}

// LogpipeManager manages pipe-pane attachment and clean logs.
type LogpipeManager interface {
	Attach(ctx stdctx.Context, pane tmux.Pane) (logpipe.LogFiles, error)
	Detach(paneID string) error
}

// RegistryWriter persists pane status.
type RegistryWriter interface {
	UpsertPane(paneID string, pane registry.PaneRecord) error
	RemovePane(paneID string) error
}

// RequestWatcher forwards file-based spawn request outcomes.
type RequestWatcher interface {
	Start(ctx stdctx.Context) (<-chan dispatch.SpawnResult, <-chan error)
}

// Config wires orchestrator dependencies.
type Config struct {
	Discovery      Discovery
	Logpipe        LogpipeManager
	Registry       RegistryWriter
	RequestWatcher RequestWatcher

	MatcherFactory func(agentType string) fsm.Matcher
	PromptDebounce int
	TailPoll       time.Duration
	SummaryMaxLen  int
	Now            func() time.Time
}

type paneRuntime struct {
	pane      tmux.Pane
	agentType string
	machine   *fsm.Machine
	logFiles  logpipe.LogFiles
	startedAt time.Time
	state     fsm.State
	summary   string
	cancel    stdctx.CancelFunc
}

// Orchestrator is the central coordinator for pane lifecycle and state tracking.
type Orchestrator struct {
	discovery      Discovery
	logpipe        LogpipeManager
	registry       RegistryWriter
	requestWatcher RequestWatcher

	matcherFactory func(agentType string) fsm.Matcher
	promptDebounce int
	tailPoll       time.Duration
	summaryMaxLen  int
	now            func() time.Time

	mu          sync.RWMutex
	panes       map[string]*paneRuntime
	subscribers map[chan Update]struct{}
}

// New creates an orchestrator.
func New(cfg Config) (*Orchestrator, error) {
	if cfg.Discovery == nil {
		return nil, fmt.Errorf("orchestrator: discovery is nil")
	}
	if cfg.Logpipe == nil {
		return nil, fmt.Errorf("orchestrator: logpipe is nil")
	}
	if cfg.Registry == nil {
		return nil, fmt.Errorf("orchestrator: registry is nil")
	}

	matcherFactory := cfg.MatcherFactory
	if matcherFactory == nil {
		matcherFactory = func(agentType string) fsm.Matcher {
			return patterns.NewMatcher(agentType)
		}
	}
	promptDebounce := cfg.PromptDebounce
	if promptDebounce <= 0 {
		promptDebounce = fsm.DefaultPromptDebounce
	}
	tailPoll := cfg.TailPoll
	if tailPoll <= 0 {
		tailPoll = DefaultTailPoll
	}
	summaryMaxLen := cfg.SummaryMaxLen
	if summaryMaxLen <= 0 {
		summaryMaxLen = DefaultSummaryLen
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}

	return &Orchestrator{
		discovery:      cfg.Discovery,
		logpipe:        cfg.Logpipe,
		registry:       cfg.Registry,
		requestWatcher: cfg.RequestWatcher,
		matcherFactory: matcherFactory,
		promptDebounce: promptDebounce,
		tailPoll:       tailPoll,
		summaryMaxLen:  summaryMaxLen,
		now:            now,
		panes:          make(map[string]*paneRuntime),
		subscribers:    make(map[chan Update]struct{}),
	}, nil
}

// Subscribe registers a listener for orchestrator updates.
func (o *Orchestrator) Subscribe(buffer int) <-chan Update {
	if buffer <= 0 {
		buffer = 16
	}
	ch := make(chan Update, buffer)
	o.mu.Lock()
	o.subscribers[ch] = struct{}{}
	o.mu.Unlock()
	return ch
}

// Snapshot returns a point-in-time copy of tracked pane states.
func (o *Orchestrator) Snapshot() []PaneStatus {
	o.mu.RLock()
	out := make([]PaneStatus, 0, len(o.panes))
	for _, runtime := range o.panes {
		out = append(out, runtime.snapshot())
	}
	o.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		return out[i].PaneID < out[j].PaneID
	})
	return out
}

// PaneState returns current state for one pane.
func (o *Orchestrator) PaneState(paneID string) (fsm.State, bool) {
	o.mu.RLock()
	runtime, ok := o.panes[paneID]
	o.mu.RUnlock()
	if !ok {
		return fsm.StateUnknown, false
	}
	return runtime.state, true
}

// PaneLogPath returns clean log path for one pane.
func (o *Orchestrator) PaneLogPath(paneID string) (string, bool) {
	o.mu.RLock()
	runtime, ok := o.panes[paneID]
	o.mu.RUnlock()
	if !ok {
		return "", false
	}
	return runtime.logFiles.CleanPath, true
}

// Run starts the orchestrator event loop and blocks until context cancellation.
func (o *Orchestrator) Run(ctx stdctx.Context) error {
	if ctx == nil {
		ctx = stdctx.Background()
	}

	discoveryEvents, discoveryErrs := o.discovery.Start(ctx)
	var requestResults <-chan dispatch.SpawnResult
	var requestErrs <-chan error
	if o.requestWatcher != nil {
		requestResults, requestErrs = o.requestWatcher.Start(ctx)
	}

	defer o.shutdown()

	for {
		select {
		case <-ctx.Done():
			return nil
		case event, ok := <-discoveryEvents:
			if !ok {
				discoveryEvents = nil
				continue
			}
			o.handleDiscoveryEvent(ctx, event)
		case err, ok := <-discoveryErrs:
			if !ok {
				discoveryErrs = nil
				continue
			}
			o.publishError(fmt.Errorf("orchestrator discovery: %w", err))
		case result, ok := <-requestResults:
			if !ok {
				requestResults = nil
				continue
			}
			o.publish(Update{Type: UpdateSpawned, Spawn: result, At: o.now().UTC()})
		case err, ok := <-requestErrs:
			if !ok {
				requestErrs = nil
				continue
			}
			o.publishError(fmt.Errorf("orchestrator requests: %w", err))
		}
	}
}

func (o *Orchestrator) handleDiscoveryEvent(ctx stdctx.Context, event discovery.Event) {
	switch event.Type {
	case discovery.EventPaneAdded:
		o.handlePaneAdded(ctx, event)
	case discovery.EventPaneRemoved:
		o.handlePaneRemoved(event.Pane.ID)
	case discovery.EventAgentChanged:
		o.handlePaneRemoved(event.Pane.ID)
		o.handlePaneAdded(ctx, event)
	default:
		// Unknown events are ignored to keep loop resilient.
	}
}

func (o *Orchestrator) handlePaneAdded(ctx stdctx.Context, event discovery.Event) {
	pane := event.Pane
	paneID := strings.TrimSpace(pane.ID)
	if paneID == "" {
		return
	}

	agentType := strings.TrimSpace(string(event.Agent))
	if agentType == "" {
		agentType = string(discovery.DetectAgentType(pane.CurrentCommand))
	}

	o.mu.RLock()
	existing, ok := o.panes[paneID]
	o.mu.RUnlock()
	if ok && existing.agentType == agentType {
		return
	}
	if ok {
		o.handlePaneRemoved(paneID)
	}

	files, err := o.logpipe.Attach(ctx, pane)
	if err != nil {
		o.publishError(fmt.Errorf("orchestrator add %s: attach logs: %w", paneID, err))
		return
	}

	machine, err := fsm.New(paneID, o.matcherFactory(agentType), fsm.Config{
		PromptDebounce: o.promptDebounce,
		Now:            o.now,
		OnTransition:   o.handleTransition,
	})
	if err != nil {
		_ = o.logpipe.Detach(paneID)
		o.publishError(fmt.Errorf("orchestrator add %s: create fsm: %w", paneID, err))
		return
	}

	paneCtx, cancel := stdctx.WithCancel(ctx)
	startedAt := event.Time
	if startedAt.IsZero() {
		startedAt = o.now()
	}
	runtime := &paneRuntime{
		pane:      pane,
		agentType: agentType,
		machine:   machine,
		logFiles:  files,
		startedAt: startedAt.UTC(),
		state:     machine.State(),
		cancel:    cancel,
	}

	o.mu.Lock()
	o.panes[paneID] = runtime
	snapshot := runtime.snapshot()
	o.mu.Unlock()

	if err := o.persist(snapshot); err != nil {
		o.publishError(fmt.Errorf("orchestrator add %s: persist: %w", paneID, err))
	}
	o.publish(Update{Type: UpdatePaneAdded, Pane: snapshot, At: o.now().UTC()})

	go o.tailPane(paneCtx, paneID, files.CleanPath, machine)
}

func (o *Orchestrator) handlePaneRemoved(paneID string) {
	paneID = strings.TrimSpace(paneID)
	if paneID == "" {
		return
	}

	o.mu.Lock()
	runtime, ok := o.panes[paneID]
	if ok {
		delete(o.panes, paneID)
	}
	o.mu.Unlock()
	if !ok {
		return
	}

	runtime.cancel()
	if err := o.logpipe.Detach(paneID); err != nil {
		o.publishError(fmt.Errorf("orchestrator remove %s: detach logs: %w", paneID, err))
	}
	if err := o.registry.RemovePane(paneID); err != nil {
		o.publishError(fmt.Errorf("orchestrator remove %s: registry: %w", paneID, err))
	}
	o.publish(Update{Type: UpdatePaneRemoved, Pane: runtime.snapshot(), At: o.now().UTC()})
}

func (o *Orchestrator) tailPane(ctx stdctx.Context, paneID, cleanLogPath string, machine *fsm.Machine) {
	offset := int64(0)
	carry := ""
	ticker := time.NewTicker(o.tailPoll)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		chunk, nextOffset, err := readChunk(cleanLogPath, offset)
		if err != nil {
			o.publishError(fmt.Errorf("orchestrator tail %s: %w", paneID, err))
			continue
		}
		offset = nextOffset
		if len(chunk) == 0 {
			continue
		}

		text := carry + string(chunk)
		parts := strings.Split(text, "\n")
		if !strings.HasSuffix(text, "\n") {
			carry = parts[len(parts)-1]
			parts = parts[:len(parts)-1]
		} else {
			carry = ""
		}

		for _, line := range parts {
			line = strings.TrimRight(line, "\r")
			if strings.TrimSpace(line) == "" {
				continue
			}
			o.updateSummary(paneID, line)
			machine.Consume(line)
		}
	}
}

func readChunk(path string, offset int64) ([]byte, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, offset, nil
		}
		return nil, offset, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, offset, err
	}
	if info.Size() < offset {
		offset = 0
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, offset, err
	}
	chunk, err := io.ReadAll(f)
	if err != nil {
		return nil, offset, err
	}
	return chunk, offset + int64(len(chunk)), nil
}

func (o *Orchestrator) updateSummary(paneID, line string) {
	summary := truncateSummary(line, o.summaryMaxLen)
	if summary == "" {
		return
	}

	o.mu.Lock()
	runtime, ok := o.panes[paneID]
	if !ok {
		o.mu.Unlock()
		return
	}
	if runtime.summary == summary {
		o.mu.Unlock()
		return
	}
	runtime.summary = summary
	snapshot := runtime.snapshot()
	o.mu.Unlock()

	if err := o.persist(snapshot); err != nil {
		o.publishError(fmt.Errorf("orchestrator summary %s: %w", paneID, err))
	}
}

func (o *Orchestrator) handleTransition(event fsm.Transition) {
	o.mu.Lock()
	runtime, ok := o.panes[event.PaneID]
	if !ok {
		o.mu.Unlock()
		return
	}
	runtime.state = event.To
	snapshot := runtime.snapshot()
	o.mu.Unlock()

	if err := o.persist(snapshot); err != nil {
		o.publishError(fmt.Errorf("orchestrator transition %s: %w", event.PaneID, err))
	}
	o.publish(Update{Type: UpdatePaneStateChanged, Pane: snapshot, At: event.At.UTC()})
}

func (o *Orchestrator) persist(snapshot PaneStatus) error {
	return o.registry.UpsertPane(snapshot.PaneID, registry.PaneRecord{
		AgentType: snapshot.AgentType,
		State:     string(snapshot.State),
		Summary:   snapshot.Summary,
		StartedAt: snapshot.StartedAt,
		LogPath:   snapshot.LogPath,
	})
}

func truncateSummary(line string, maxLen int) string {
	line = strings.TrimSpace(line)
	if line == "" {
		return ""
	}
	if len(line) <= maxLen {
		return line
	}
	if maxLen <= 3 {
		return line[:maxLen]
	}
	return line[:maxLen-3] + "..."
}

func (runtime *paneRuntime) snapshot() PaneStatus {
	return PaneStatus{
		PaneID:      runtime.pane.ID,
		SessionName: runtime.pane.SessionName,
		AgentType:   runtime.agentType,
		State:       runtime.state,
		Summary:     runtime.summary,
		StartedAt:   runtime.startedAt,
		LogPath:     runtime.logFiles.CleanPath,
	}
}

func (o *Orchestrator) publishError(err error) {
	if err == nil {
		return
	}
	o.publish(Update{Type: UpdateError, Err: err, At: o.now().UTC()})
}

func (o *Orchestrator) publish(update Update) {
	o.mu.RLock()
	subs := make([]chan Update, 0, len(o.subscribers))
	for ch := range o.subscribers {
		subs = append(subs, ch)
	}
	o.mu.RUnlock()

	for _, ch := range subs {
		select {
		case ch <- update:
		default:
		}
	}
}

func (o *Orchestrator) shutdown() {
	o.mu.Lock()
	panes := make([]*paneRuntime, 0, len(o.panes))
	for _, runtime := range o.panes {
		panes = append(panes, runtime)
	}
	o.panes = make(map[string]*paneRuntime)
	subs := o.subscribers
	o.subscribers = make(map[chan Update]struct{})
	o.mu.Unlock()

	for _, runtime := range panes {
		runtime.cancel()
		if err := o.logpipe.Detach(runtime.pane.ID); err != nil {
			o.publishError(fmt.Errorf("orchestrator shutdown detach %s: %w", runtime.pane.ID, err))
		}
	}
	for ch := range subs {
		close(ch)
	}
}
