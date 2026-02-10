package discovery

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/user/t-agent/internal/tmux"
)

type fakePaneLister struct {
	sequences [][]tmux.Pane
	errAt     map[int]error
	call      int
}

func (f *fakePaneLister) ListPanes(_ string) ([]tmux.Pane, error) {
	idx := f.call
	f.call++
	if err, ok := f.errAt[idx]; ok {
		return nil, err
	}
	if len(f.sequences) == 0 {
		return nil, nil
	}
	if idx >= len(f.sequences) {
		idx = len(f.sequences) - 1
	}
	src := f.sequences[idx]
	out := make([]tmux.Pane, len(src))
	copy(out, src)
	return out, nil
}

func TestDetectAgentType(t *testing.T) {
	cases := map[string]AgentType{
		"codex":                AgentCodex,
		"/usr/local/bin/codex": AgentCodex,
		"gemini":               AgentGemini,
		"GEMINI":               AgentGemini,
		"cc":                   AgentClaude,
		"claude":               AgentClaude,
		"opencode":             AgentOpenCode,
		"aider --yes":          AgentAider,
		"bash":                 AgentGeneric,
		"":                     AgentGeneric,
	}

	for cmd, want := range cases {
		cmd := cmd
		want := want
		t.Run(cmd, func(t *testing.T) {
			if got := DetectAgentType(cmd); got != want {
				t.Fatalf("DetectAgentType(%q)=%q, want %q", cmd, got, want)
			}
		})
	}
}

func TestPollOnceDetectsAddedRemovedAndChanged(t *testing.T) {
	lister := &fakePaneLister{
		sequences: [][]tmux.Pane{
			{
				testPane("%1", "1-main", "bash"),
				testPane("%2", "1-main", "codex"),
			},
			{
				testPane("%1", "1-main", "codex"),
				testPane("%3", "1-main", "gemini"),
			},
		},
	}

	d, err := New(lister, Config{PollInterval: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	ev0, err := d.PollOnce(context.Background())
	if err != nil {
		t.Fatalf("poll 0 error: %v", err)
	}
	if len(ev0) != 2 {
		t.Fatalf("poll 0 events=%d, want 2", len(ev0))
	}
	assertEvent(t, ev0, EventPaneAdded, "%1", AgentGeneric)
	assertEvent(t, ev0, EventPaneAdded, "%2", AgentCodex)

	ev1, err := d.PollOnce(context.Background())
	if err != nil {
		t.Fatalf("poll 1 error: %v", err)
	}
	if len(ev1) != 3 {
		t.Fatalf("poll 1 events=%d, want 3", len(ev1))
	}
	assertEvent(t, ev1, EventPaneRemoved, "%2", AgentCodex)
	assertEvent(t, ev1, EventPaneAdded, "%3", AgentGemini)

	changed, ok := findEvent(ev1, EventAgentChanged, "%1")
	if !ok {
		t.Fatalf("missing %s event for %s", EventAgentChanged, "%1")
	}
	if changed.PreviousCommand != "bash" {
		t.Fatalf("changed.PreviousCommand=%q, want %q", changed.PreviousCommand, "bash")
	}
	if changed.PreviousAgent != AgentGeneric {
		t.Fatalf("changed.PreviousAgent=%q, want %q", changed.PreviousAgent, AgentGeneric)
	}
	if changed.Agent != AgentCodex {
		t.Fatalf("changed.Agent=%q, want %q", changed.Agent, AgentCodex)
	}
}

func TestPollOnceErrorDoesNotResetKnownSet(t *testing.T) {
	lister := &fakePaneLister{
		sequences: [][]tmux.Pane{
			{testPane("%9", "1-main", "codex")},
			{testPane("%9", "1-main", "codex")},
			{testPane("%9", "1-main", "codex")},
		},
		errAt: map[int]error{
			1: errors.New("tmux temporary failure"),
		},
	}
	d, err := New(lister, Config{})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	ev0, err := d.PollOnce(context.Background())
	if err != nil {
		t.Fatalf("poll 0 error: %v", err)
	}
	if len(ev0) != 1 || ev0[0].Type != EventPaneAdded {
		t.Fatalf("poll 0 unexpected events: %#v", ev0)
	}

	if _, err := d.PollOnce(context.Background()); err == nil {
		t.Fatal("poll 1 expected error")
	}

	ev2, err := d.PollOnce(context.Background())
	if err != nil {
		t.Fatalf("poll 2 error: %v", err)
	}
	if len(ev2) != 0 {
		t.Fatalf("poll 2 should have no events after transient error, got %#v", ev2)
	}
}

func TestNewUsesDefaultPollInterval(t *testing.T) {
	d, err := New(&fakePaneLister{}, Config{})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	if d.pollInterval != DefaultPollInterval {
		t.Fatalf("pollInterval=%s, want %s", d.pollInterval, DefaultPollInterval)
	}
}

func TestNewRejectsNilPaneLister(t *testing.T) {
	if _, err := New(nil, Config{}); err == nil {
		t.Fatal("expected error for nil pane lister")
	}
}

func testPane(id, session, cmd string) tmux.Pane {
	return tmux.Pane{
		ID:             id,
		SessionName:    session,
		CurrentCommand: cmd,
	}
}

func assertEvent(t *testing.T, events []Event, typ EventType, paneID string, agent AgentType) {
	t.Helper()
	ev, ok := findEvent(events, typ, paneID)
	if !ok {
		t.Fatalf("missing %s event for %s", typ, paneID)
	}
	if ev.Agent != agent {
		t.Fatalf("event(%s,%s).Agent=%q, want %q", typ, paneID, ev.Agent, agent)
	}
}

func findEvent(events []Event, typ EventType, paneID string) (Event, bool) {
	for _, ev := range events {
		if ev.Type == typ && ev.Pane.ID == paneID {
			return ev, true
		}
	}
	return Event{}, false
}
