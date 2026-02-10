// Package fsm implements a per-pane finite state machine for agent status tracking.
package fsm

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/user/t-agent/internal/patterns"
)

const (
	// DefaultPromptDebounce requires N consecutive prompt matches before WAITING_INPUT.
	DefaultPromptDebounce = 2
)

// State mirrors pattern matcher states.
type State = patterns.State

const (
	StateUnknown      = patterns.StateUnknown
	StateIdle         = patterns.StateIdle
	StateWorking      = patterns.StateWorking
	StateWaitingInput = patterns.StateWaitingInput
	StateDone         = patterns.StateDone
	StateError        = patterns.StateError
)

// Matcher infers target state from one line.
type Matcher interface {
	Match(line string, currentState State) State
}

// Transition is emitted when machine state changes.
type Transition struct {
	PaneID string
	From   State
	To     State
	Line   string
	At     time.Time
}

// Config customizes machine behavior.
type Config struct {
	InitialState   State
	PromptDebounce int
	Now            func() time.Time
	OnTransition   func(Transition)
}

// Machine tracks one pane's lifecycle state.
type Machine struct {
	paneID         string
	matcher        Matcher
	promptDebounce int
	now            func() time.Time
	onTransition   func(Transition)

	mu         sync.Mutex
	state      State
	promptHits int
}

// New creates a machine for one pane.
func New(paneID string, matcher Matcher, cfgs ...Config) (*Machine, error) {
	if strings.TrimSpace(paneID) == "" {
		return nil, fmt.Errorf("fsm: pane ID is empty")
	}
	if matcher == nil {
		return nil, fmt.Errorf("fsm %s: matcher is nil", paneID)
	}
	if len(cfgs) > 1 {
		return nil, fmt.Errorf("fsm %s: expected at most one config, got %d", paneID, len(cfgs))
	}

	cfg := Config{}
	if len(cfgs) == 1 {
		cfg = cfgs[0]
	}

	state := cfg.InitialState
	if state == StateUnknown {
		state = StateIdle
	}
	promptDebounce := cfg.PromptDebounce
	if promptDebounce <= 0 {
		promptDebounce = DefaultPromptDebounce
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}

	return &Machine{
		paneID:         paneID,
		matcher:        matcher,
		promptDebounce: promptDebounce,
		now:            now,
		onTransition:   cfg.OnTransition,
		state:          state,
	}, nil
}

// PaneID returns the pane this machine belongs to.
func (m *Machine) PaneID() string {
	return m.paneID
}

// State returns the current state.
func (m *Machine) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

// Consume ingests one cleaned output line and applies matcher-driven transitions.
// Returns true only when state changed.
func (m *Machine) Consume(line string) bool {
	m.mu.Lock()
	target := m.matcher.Match(line, m.state)
	if target == StateUnknown {
		m.promptHits = 0
		m.mu.Unlock()
		return false
	}

	if target == StateWaitingInput {
		m.promptHits++
		if m.promptHits < m.promptDebounce {
			m.mu.Unlock()
			return false
		}
	} else {
		m.promptHits = 0
	}

	if target == m.state {
		m.mu.Unlock()
		return false
	}

	prev := m.state
	m.state = target
	event := Transition{
		PaneID: m.paneID,
		From:   prev,
		To:     target,
		Line:   line,
		At:     m.now().UTC(),
	}
	onTransition := m.onTransition
	m.mu.Unlock()

	if onTransition != nil {
		onTransition(event)
	}
	return true
}

// MarkExited forces state back to IDLE when pane process exits.
func (m *Machine) MarkExited() bool {
	m.mu.Lock()
	if m.state == StateIdle {
		m.promptHits = 0
		m.mu.Unlock()
		return false
	}
	prev := m.state
	m.state = StateIdle
	m.promptHits = 0
	event := Transition{
		PaneID: m.paneID,
		From:   prev,
		To:     StateIdle,
		At:     m.now().UTC(),
	}
	onTransition := m.onTransition
	m.mu.Unlock()

	if onTransition != nil {
		onTransition(event)
	}
	return true
}
