package fsm

import (
	"testing"
	"time"
)

type fakeMatcher struct {
	fn func(line string, current State) State
}

func (m fakeMatcher) Match(line string, current State) State {
	if m.fn == nil {
		return StateUnknown
	}
	return m.fn(line, current)
}

func TestNew_DefaultsToIdle(t *testing.T) {
	machine, err := New("%3", fakeMatcher{})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	if got := machine.State(); got != StateIdle {
		t.Fatalf("State()=%q, want %q", got, StateIdle)
	}
}

func TestConsume_TransitionsToWorking(t *testing.T) {
	machine, err := New("%3", fakeMatcher{fn: func(line string, _ State) State {
		if line == "working" {
			return StateWorking
		}
		return StateUnknown
	}})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	changed := machine.Consume("working")
	if !changed {
		t.Fatal("Consume() expected state change")
	}
	if got := machine.State(); got != StateWorking {
		t.Fatalf("State()=%q, want %q", got, StateWorking)
	}
}

func TestConsume_PromptDebounceNeedsConsecutiveMatches(t *testing.T) {
	machine, err := New("%3", fakeMatcher{fn: func(line string, _ State) State {
		switch line {
		case "working":
			return StateWorking
		case "prompt":
			return StateWaitingInput
		default:
			return StateUnknown
		}
	}}, Config{PromptDebounce: 2})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	if !machine.Consume("working") {
		t.Fatal("expected transition to working")
	}
	if machine.Consume("prompt") {
		t.Fatal("first prompt match should be debounced")
	}
	if got := machine.State(); got != StateWorking {
		t.Fatalf("State() after first prompt=%q, want %q", got, StateWorking)
	}
	if !machine.Consume("prompt") {
		t.Fatal("second prompt match should pass debounce")
	}
	if got := machine.State(); got != StateWaitingInput {
		t.Fatalf("State()=%q, want %q", got, StateWaitingInput)
	}
}

func TestConsume_PromptDebounceResetsOnNonPromptLine(t *testing.T) {
	machine, err := New("%3", fakeMatcher{fn: func(line string, _ State) State {
		switch line {
		case "working":
			return StateWorking
		case "prompt":
			return StateWaitingInput
		default:
			return StateUnknown
		}
	}}, Config{PromptDebounce: 2})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	machine.Consume("working")
	machine.Consume("prompt")
	machine.Consume("noise")
	if machine.Consume("prompt") {
		t.Fatal("debounce should reset after non-prompt line")
	}
	if got := machine.State(); got != StateWorking {
		t.Fatalf("State()=%q, want %q", got, StateWorking)
	}
}

func TestConsume_EmitsTransitionEvent(t *testing.T) {
	var got Transition
	now := time.Date(2026, 2, 10, 12, 0, 0, 0, time.UTC)

	machine, err := New("%9", fakeMatcher{fn: func(line string, _ State) State {
		if line == "done" {
			return StateDone
		}
		return StateUnknown
	}}, Config{
		InitialState: StateWorking,
		Now:          func() time.Time { return now },
		OnTransition: func(event Transition) {
			got = event
		},
	})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	if !machine.Consume("done") {
		t.Fatal("Consume() expected transition")
	}
	if got.PaneID != "%9" || got.From != StateWorking || got.To != StateDone || got.Line != "done" {
		t.Fatalf("unexpected transition: %+v", got)
	}
	if !got.At.Equal(now) {
		t.Fatalf("Transition.At=%s, want %s", got.At, now)
	}
}

func TestMarkExited_TransitionsToIdle(t *testing.T) {
	machine, err := New("%5", fakeMatcher{fn: func(line string, _ State) State {
		if line == "error" {
			return StateError
		}
		return StateUnknown
	}})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	machine.Consume("error")

	if !machine.MarkExited() {
		t.Fatal("MarkExited() expected transition")
	}
	if got := machine.State(); got != StateIdle {
		t.Fatalf("State()=%q, want %q", got, StateIdle)
	}
}
