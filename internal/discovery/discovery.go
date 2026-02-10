// Package discovery polls tmux to detect new/removed panes and identify agent types.
package discovery

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/user/t-agent/internal/tmux"
)

const (
	// DefaultPollInterval is the default pane discovery polling period.
	DefaultPollInterval = 2 * time.Second
)

// EventType represents the kind of discovery event.
type EventType string

const (
	EventPaneAdded    EventType = "PaneAdded"
	EventPaneRemoved  EventType = "PaneRemoved"
	EventAgentChanged EventType = "AgentChanged"
)

// AgentType is the normalized type inferred from pane_current_command.
type AgentType string

const (
	AgentCodex    AgentType = "codex"
	AgentGemini   AgentType = "gemini"
	AgentClaude   AgentType = "claude"
	AgentOpenCode AgentType = "opencode"
	AgentAider    AgentType = "aider"
	AgentGeneric  AgentType = "generic"
)

// Event describes a pane lifecycle or agent command change event.
type Event struct {
	Type            EventType
	Pane            tmux.Pane
	Agent           AgentType
	PreviousAgent   AgentType
	PreviousCommand string
	Time            time.Time
}

// Config configures discovery behavior.
type Config struct {
	PollInterval time.Duration
	Session      string
}

// PaneLister abstracts tmux pane listing for testability.
type PaneLister interface {
	ListPanes(session string) ([]tmux.Pane, error)
}

type knownPane struct {
	pane  tmux.Pane
	agent AgentType
}

// Discovery continuously polls tmux and emits pane change events.
type Discovery struct {
	lister       PaneLister
	session      string
	pollInterval time.Duration

	mu    sync.Mutex
	known map[string]knownPane

	now func() time.Time
}

// New creates a Discovery instance.
func New(lister PaneLister, cfg Config) (*Discovery, error) {
	if lister == nil {
		return nil, fmt.Errorf("discovery: pane lister is nil")
	}
	interval := cfg.PollInterval
	if interval <= 0 {
		interval = DefaultPollInterval
	}
	return &Discovery{
		lister:       lister,
		session:      cfg.Session,
		pollInterval: interval,
		known:        make(map[string]knownPane),
		now:          time.Now,
	}, nil
}

// Start begins the polling loop and returns event and error streams.
func (d *Discovery) Start(ctx context.Context) (<-chan Event, <-chan error) {
	if ctx == nil {
		ctx = context.Background()
	}
	events := make(chan Event, 64)
	errs := make(chan error, 1)

	go d.loop(ctx, events, errs)
	return events, errs
}

func (d *Discovery) loop(ctx context.Context, events chan<- Event, errs chan<- error) {
	defer close(events)
	defer close(errs)

	ticker := time.NewTicker(d.pollInterval)
	defer ticker.Stop()

	pollAndEmit := func() bool {
		evs, err := d.PollOnce(ctx)
		if err != nil {
			select {
			case errs <- err:
			default:
			}
			return true
		}
		for _, ev := range evs {
			select {
			case <-ctx.Done():
				return false
			case events <- ev:
			}
		}
		return true
	}

	if !pollAndEmit() {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !pollAndEmit() {
				return
			}
		}
	}
}

// PollOnce polls tmux once and returns diff events against previous state.
func (d *Discovery) PollOnce(ctx context.Context) ([]Event, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	panes, err := d.lister.ListPanes(d.session)
	if err != nil {
		return nil, fmt.Errorf("discovery poll: %w", err)
	}

	current := make(map[string]knownPane, len(panes))
	for _, pane := range panes {
		current[pane.ID] = knownPane{
			pane:  pane,
			agent: DetectAgentType(pane.CurrentCommand),
		}
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	events := d.diffLocked(current)
	d.known = current
	return events, nil
}

func (d *Discovery) diffLocked(current map[string]knownPane) []Event {
	now := d.now()
	events := make([]Event, 0)

	for _, id := range sortedOnlyIn(d.known, current) {
		prev := d.known[id]
		events = append(events, Event{
			Type:  EventPaneRemoved,
			Pane:  prev.pane,
			Agent: prev.agent,
			Time:  now,
		})
	}

	for _, id := range sortedOnlyIn(current, d.known) {
		cur := current[id]
		events = append(events, Event{
			Type:  EventPaneAdded,
			Pane:  cur.pane,
			Agent: cur.agent,
			Time:  now,
		})
	}

	for _, id := range sortedInBoth(d.known, current) {
		prev := d.known[id]
		cur := current[id]
		if prev.pane.CurrentCommand == cur.pane.CurrentCommand {
			continue
		}
		events = append(events, Event{
			Type:            EventAgentChanged,
			Pane:            cur.pane,
			Agent:           cur.agent,
			PreviousAgent:   prev.agent,
			PreviousCommand: prev.pane.CurrentCommand,
			Time:            now,
		})
	}

	return events
}

// DetectAgentType maps pane_current_command to a normalized agent type.
func DetectAgentType(command string) AgentType {
	name := normalizeProcessName(command)
	switch {
	case name == "codex" || strings.HasPrefix(name, "codex-"):
		return AgentCodex
	case name == "gemini" || strings.HasPrefix(name, "gemini-"):
		return AgentGemini
	case name == "cc" || name == "claude" || strings.HasPrefix(name, "claude-"):
		return AgentClaude
	case name == "opencode" || strings.HasPrefix(name, "opencode-"):
		return AgentOpenCode
	case name == "aider" || strings.HasPrefix(name, "aider-"):
		return AgentAider
	default:
		return AgentGeneric
	}
}

func normalizeProcessName(command string) string {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		return ""
	}
	parts := strings.Fields(cmd)
	if len(parts) > 0 {
		cmd = parts[0]
	}
	cmd = filepath.Base(cmd)
	cmd = strings.ToLower(cmd)
	cmd = strings.TrimSuffix(cmd, ".exe")
	return cmd
}

func sortedOnlyIn(a, b map[string]knownPane) []string {
	out := make([]string, 0)
	for id := range a {
		if _, ok := b[id]; !ok {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func sortedInBoth(a, b map[string]knownPane) []string {
	out := make([]string, 0)
	for id := range a {
		if _, ok := b[id]; ok {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}
