package orchestrator

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/user/t-agent/internal/discovery"
	"github.com/user/t-agent/internal/dispatch"
	"github.com/user/t-agent/internal/fsm"
	"github.com/user/t-agent/internal/logpipe"
	"github.com/user/t-agent/internal/registry"
	"github.com/user/t-agent/internal/tmux"
)

type fakeDiscovery struct {
	events chan discovery.Event
	errs   chan error
}

func (f *fakeDiscovery) Start(_ context.Context) (<-chan discovery.Event, <-chan error) {
	return f.events, f.errs
}

type fakeLogpipe struct {
	mu sync.Mutex

	filesByPane map[string]logpipe.LogFiles
	attachCalls []tmux.Pane
	detachCalls []string
}

func (f *fakeLogpipe) Attach(_ context.Context, pane tmux.Pane) (logpipe.LogFiles, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attachCalls = append(f.attachCalls, pane)
	if files, ok := f.filesByPane[pane.ID]; ok {
		return files, nil
	}
	return logpipe.LogFiles{}, nil
}

func (f *fakeLogpipe) Detach(paneID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.detachCalls = append(f.detachCalls, paneID)
	return nil
}

type upsertEntry struct {
	paneID string
	record registry.PaneRecord
}

type fakeRegistry struct {
	mu sync.Mutex

	upserts []upsertEntry
	removes []string
}

func (f *fakeRegistry) UpsertPane(paneID string, record registry.PaneRecord) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.upserts = append(f.upserts, upsertEntry{paneID: paneID, record: record})
	return nil
}

func (f *fakeRegistry) RemovePane(paneID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removes = append(f.removes, paneID)
	return nil
}

func (f *fakeRegistry) hasState(paneID string, state fsm.State) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, up := range f.upserts {
		if up.paneID == paneID && up.record.State == string(state) {
			return true
		}
	}
	return false
}

func (f *fakeRegistry) removed(paneID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, id := range f.removes {
		if id == paneID {
			return true
		}
	}
	return false
}

type fakeRequestWatcher struct {
	results chan dispatch.SpawnResult
	errs    chan error
}

func (f *fakeRequestWatcher) Start(_ context.Context) (<-chan dispatch.SpawnResult, <-chan error) {
	return f.results, f.errs
}

type scriptedMatcher struct{}

func (scriptedMatcher) Match(line string, _ fsm.State) fsm.State {
	switch strings.TrimSpace(line) {
	case "working":
		return fsm.StateWorking
	case "ready":
		return fsm.StateWaitingInput
	default:
		return fsm.StateUnknown
	}
}

func TestRun_TracksPaneLifecycleAndState(t *testing.T) {
	cleanPath := filepath.Join(t.TempDir(), "pane.log")
	if err := os.WriteFile(cleanPath, nil, 0o644); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	disc := &fakeDiscovery{events: make(chan discovery.Event, 8), errs: make(chan error, 1)}
	logs := &fakeLogpipe{filesByPane: map[string]logpipe.LogFiles{"%3": {CleanPath: cleanPath}}}
	reg := &fakeRegistry{}
	watcher := &fakeRequestWatcher{results: make(chan dispatch.SpawnResult, 1), errs: make(chan error, 1)}

	orch, err := New(Config{
		Discovery:      disc,
		Logpipe:        logs,
		Registry:       reg,
		RequestWatcher: watcher,
		MatcherFactory: func(_ string) fsm.Matcher { return scriptedMatcher{} },
		PromptDebounce: 2,
		TailPoll:       5 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	updates := orch.Subscribe(32)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- orch.Run(ctx)
	}()

	pane := tmux.Pane{ID: "%3", SessionName: "1-main", CurrentCommand: "codex"}
	disc.events <- discovery.Event{Type: discovery.EventPaneAdded, Pane: pane, Agent: discovery.AgentCodex, Time: time.Now()}

	waitFor(t, func() bool { return reg.hasState("%3", fsm.StateIdle) }, "initial registry upsert")
	if err := appendText(cleanPath, "working\nready\nready\n"); err != nil {
		t.Fatalf("appendText() error: %v", err)
	}
	waitFor(t, func() bool { return reg.hasState("%3", fsm.StateWaitingInput) }, "waiting_input upsert")

	disc.events <- discovery.Event{Type: discovery.EventPaneRemoved, Pane: pane, Agent: discovery.AgentCodex, Time: time.Now()}
	waitFor(t, func() bool { return reg.removed("%3") }, "registry remove")

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run() error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for orchestrator shutdown")
	}

	if len(logs.attachCalls) != 1 {
		t.Fatalf("Attach calls=%d, want 1", len(logs.attachCalls))
	}
	if len(logs.detachCalls) == 0 || logs.detachCalls[0] != "%3" {
		t.Fatalf("Detach calls=%v", logs.detachCalls)
	}
	if !sawUpdateType(updates, UpdatePaneAdded) {
		t.Fatalf("expected %q update", UpdatePaneAdded)
	}
	if !sawUpdateType(updates, UpdatePaneStateChanged) {
		t.Fatalf("expected %q update", UpdatePaneStateChanged)
	}
	if !sawUpdateType(updates, UpdatePaneRemoved) {
		t.Fatalf("expected %q update", UpdatePaneRemoved)
	}
}

func TestRun_ForwardsRequestWatcherResult(t *testing.T) {
	disc := &fakeDiscovery{events: make(chan discovery.Event), errs: make(chan error)}
	logs := &fakeLogpipe{filesByPane: map[string]logpipe.LogFiles{}}
	reg := &fakeRegistry{}
	watcher := &fakeRequestWatcher{results: make(chan dispatch.SpawnResult, 1), errs: make(chan error, 1)}

	orch, err := New(Config{
		Discovery:      disc,
		Logpipe:        logs,
		Registry:       reg,
		RequestWatcher: watcher,
		MatcherFactory: func(_ string) fsm.Matcher { return scriptedMatcher{} },
	})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	updates := orch.Subscribe(8)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- orch.Run(ctx) }()

	watcher.results <- dispatch.SpawnResult{PaneID: "%9", AgentType: "codex"}
	waitFor(t, func() bool { return sawUpdateType(updates, UpdateSpawned) }, "spawned update")

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run() error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for orchestrator shutdown")
	}
}

func appendText(path, text string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(text)
	return err
}

func waitFor(t *testing.T, cond func() bool, label string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", label)
}

func sawUpdateType(ch <-chan Update, typ UpdateType) bool {
	for {
		select {
		case up := <-ch:
			if up.Type == typ {
				return true
			}
		default:
			return false
		}
	}
}

func TestPublishAndShutdown_Concurrent(t *testing.T) {
	disc := &fakeDiscovery{events: make(chan discovery.Event), errs: make(chan error)}
	logs := &fakeLogpipe{filesByPane: map[string]logpipe.LogFiles{}}
	reg := &fakeRegistry{}

	orch, err := New(Config{
		Discovery:      disc,
		Logpipe:        logs,
		Registry:       reg,
		MatcherFactory: func(_ string) fsm.Matcher { return scriptedMatcher{} },
	})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	for i := 0; i < 32; i++ {
		ch := orch.Subscribe(8)
		go drainUpdates(ch)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 4000; i++ {
			orch.publish(Update{Type: UpdatePaneStateChanged})
		}
	}()

	time.Sleep(10 * time.Millisecond)
	orch.shutdown()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for publish goroutine")
	}
}

func drainUpdates(ch <-chan Update) {
	for range ch {
	}
}
