package dispatch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type splitCall struct {
	target string
	cmd    string
	cwd    string
}

type sendCall struct {
	paneID  string
	text    string
	literal bool
}

type fakeTmuxClient struct {
	mu sync.Mutex

	splitID  string
	splitErr error
	sendErr  error

	splitCalls []splitCall
	sendCalls  []sendCall
}

func (f *fakeTmuxClient) SplitWindow(target, cmd, cwd string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.splitCalls = append(f.splitCalls, splitCall{target: target, cmd: cmd, cwd: cwd})
	if f.splitErr != nil {
		return "", f.splitErr
	}
	if f.splitID == "" {
		return "%1", nil
	}
	return f.splitID, nil
}

func (f *fakeTmuxClient) SendKeys(paneID, text string, literal bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sendCalls = append(f.sendCalls, sendCall{paneID: paneID, text: text, literal: literal})
	return f.sendErr
}

func (f *fakeTmuxClient) CapturePane(_ string, _ int) (string, error) {
	return "", nil
}

type fakeReadyWaiter struct {
	mu sync.Mutex

	err   error
	calls []readyWaitCall
}

type readyWaitCall struct {
	paneID    string
	agentType string
}

func (f *fakeReadyWaiter) Wait(_ context.Context, paneID, agentType string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, readyWaitCall{paneID: paneID, agentType: agentType})
	return f.err
}

type fakeSpawner struct {
	mu sync.Mutex

	result SpawnResult
	err    error
	calls  []SpawnRequest
}

func (f *fakeSpawner) Spawn(_ context.Context, req SpawnRequest) (SpawnResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, req)
	if f.err != nil {
		return SpawnResult{}, f.err
	}
	if f.result.PaneID == "" {
		return SpawnResult{PaneID: "%77", AgentType: req.AgentType}, nil
	}
	return f.result, nil
}

func (f *fakeSpawner) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func TestSpawn_SendsAgentCommandAndPrompt(t *testing.T) {
	tmuxClient := &fakeTmuxClient{splitID: "%9"}
	waiter := &fakeReadyWaiter{}
	d, err := New(tmuxClient, Config{
		Target:       "1-main",
		CWD:          "/repo",
		StartupDelay: 0,
		ReadyWaiter:  waiter,
	})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	res, err := d.Spawn(context.Background(), SpawnRequest{
		AgentType: "codex",
		Prompt:    "Fix lint",
	})
	if err != nil {
		t.Fatalf("Spawn() error: %v", err)
	}
	if res.PaneID != "%9" {
		t.Fatalf("Spawn() paneID=%q, want %%9", res.PaneID)
	}

	if len(tmuxClient.splitCalls) != 1 {
		t.Fatalf("SplitWindow calls=%d, want 1", len(tmuxClient.splitCalls))
	}
	sc := tmuxClient.splitCalls[0]
	if sc.target != "1-main" || sc.cwd != "/repo" {
		t.Fatalf("unexpected split call: %+v", sc)
	}

	wantSends := []sendCall{
		{paneID: "%9", text: "codex", literal: true},
		{paneID: "%9", text: "Enter", literal: false},
		{paneID: "%9", text: "Fix lint", literal: true},
		{paneID: "%9", text: "Enter", literal: false},
	}
	if len(tmuxClient.sendCalls) != len(wantSends) {
		t.Fatalf("SendKeys calls=%d, want %d", len(tmuxClient.sendCalls), len(wantSends))
	}
	for i := range wantSends {
		if tmuxClient.sendCalls[i] != wantSends[i] {
			t.Fatalf("send call[%d]=%+v, want %+v", i, tmuxClient.sendCalls[i], wantSends[i])
		}
	}

	if len(waiter.calls) != 1 {
		t.Fatalf("ready waiter calls=%d, want 1", len(waiter.calls))
	}
	if waiter.calls[0].paneID != "%9" || waiter.calls[0].agentType != "codex" {
		t.Fatalf("unexpected waiter call: %+v", waiter.calls[0])
	}
}

func TestSpawn_UnknownAgentTypeFails(t *testing.T) {
	d, err := New(&fakeTmuxClient{}, Config{StartupDelay: 0})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	_, err = d.Spawn(context.Background(), SpawnRequest{AgentType: "does-not-exist"})
	if err == nil {
		t.Fatal("Spawn() expected error")
	}
	if !strings.Contains(err.Error(), "unknown agent type") {
		t.Fatalf("Spawn() error=%v", err)
	}
}

func TestSpawn_ReadyWaitFailureStopsPromptInjection(t *testing.T) {
	tmuxClient := &fakeTmuxClient{splitID: "%3"}
	waiter := &fakeReadyWaiter{err: errors.New("not ready")}
	d, err := New(tmuxClient, Config{StartupDelay: 0, ReadyWaiter: waiter})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	_, err = d.Spawn(context.Background(), SpawnRequest{AgentType: "gemini", Prompt: "hello"})
	if err == nil {
		t.Fatal("Spawn() expected error")
	}
	if !strings.Contains(err.Error(), "wait ready") {
		t.Fatalf("Spawn() error=%v", err)
	}

	if len(tmuxClient.sendCalls) != 2 {
		t.Fatalf("SendKeys calls=%d, want 2", len(tmuxClient.sendCalls))
	}
}

func TestSpawn_CustomCommandOverridesDefault(t *testing.T) {
	tmuxClient := &fakeTmuxClient{splitID: "%8"}
	d, err := New(tmuxClient, Config{
		StartupDelay: 0,
		AgentCommands: map[string]string{
			"codex": "codex --profile fast",
		},
	})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	_, err = d.Spawn(context.Background(), SpawnRequest{AgentType: "codex"})
	if err != nil {
		t.Fatalf("Spawn() error: %v", err)
	}
	if len(tmuxClient.sendCalls) < 1 {
		t.Fatalf("SendKeys calls=%d", len(tmuxClient.sendCalls))
	}
	if tmuxClient.sendCalls[0].text != "codex --profile fast" {
		t.Fatalf("command=%q, want custom override", tmuxClient.sendCalls[0].text)
	}
}

func TestRequestWatcher_ProcessesExistingFileAndDeletesIt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "req-existing.json")
	if err := os.WriteFile(path, []byte(`{"agent_type":"gemini","prompt":"Review auth"}`), 0o644); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	spawner := &fakeSpawner{result: SpawnResult{PaneID: "%11", AgentType: "gemini"}}
	w, err := NewRequestWatcher(spawner, RequestWatcherConfig{RequestDir: dir})
	if err != nil {
		t.Fatalf("NewRequestWatcher() error: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	results, errs := w.Start(ctx)

	select {
	case res := <-results:
		if res.PaneID != "%11" {
			t.Fatalf("result pane=%q, want %%11", res.PaneID)
		}
	case err := <-errs:
		t.Fatalf("watcher error: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for watcher result")
	}

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("request file should be deleted, stat err=%v", err)
	}
	if spawner.callCount() != 1 {
		t.Fatalf("Spawn calls=%d, want 1", spawner.callCount())
	}
}

func TestRequestWatcher_ProcessesCreatedFile(t *testing.T) {
	dir := t.TempDir()
	spawner := &fakeSpawner{result: SpawnResult{PaneID: "%12", AgentType: "codex"}}
	w, err := NewRequestWatcher(spawner, RequestWatcherConfig{RequestDir: dir})
	if err != nil {
		t.Fatalf("NewRequestWatcher() error: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	results, errs := w.Start(ctx)

	path := filepath.Join(dir, "req-new.json")
	if err := os.WriteFile(path, []byte(`{"agent_type":"codex","prompt":"Add tests"}`), 0o644); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	select {
	case res := <-results:
		if res.PaneID != "%12" {
			t.Fatalf("result pane=%q, want %%12", res.PaneID)
		}
	case err := <-errs:
		t.Fatalf("watcher error: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for watcher result")
	}

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("request file should be deleted, stat err=%v", err)
	}
}

func TestRequestWatcher_InvalidJSONReportsErrorAndDeletesFile(t *testing.T) {
	dir := t.TempDir()
	spawner := &fakeSpawner{}
	w, err := NewRequestWatcher(spawner, RequestWatcherConfig{RequestDir: dir})
	if err != nil {
		t.Fatalf("NewRequestWatcher() error: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, errs := w.Start(ctx)

	path := filepath.Join(dir, "req-invalid.json")
	if err := os.WriteFile(path, []byte(`{"agent_type":`), 0o644); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	select {
	case err := <-errs:
		if !strings.Contains(err.Error(), "parse request") {
			t.Fatalf("unexpected watcher error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for watcher error")
	}

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("invalid request file should be deleted, stat err=%v", err)
	}
	if spawner.callCount() != 0 {
		t.Fatalf("Spawn calls=%d, want 0", spawner.callCount())
	}
}

func TestOutputLooksReady_CodexSupportsChevronPrompt(t *testing.T) {
	if got := outputLooksReady("codex", "  › "); !got {
		t.Fatal("outputLooksReady() should accept codex chevron prompt")
	}
}

func TestOutputLooksReady_CodexSupportsSendHint(t *testing.T) {
	if got := outputLooksReady("codex", "Press Enter to send"); !got {
		t.Fatal("outputLooksReady() should accept codex send hint")
	}
}

func TestRequestWatcher_CreatesRequestDirWithPrivatePerm(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "requests")
	spawner := &fakeSpawner{}
	w, err := NewRequestWatcher(spawner, RequestWatcherConfig{RequestDir: dir})
	if err != nil {
		t.Fatalf("NewRequestWatcher() error: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	results, errs := w.Start(ctx)
	defer cancel()

	select {
	case <-results:
		t.Fatal("unexpected spawn result")
	case <-errs:
		t.Fatal("unexpected watcher error")
	case <-time.After(120 * time.Millisecond):
	}

	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("Stat() error: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		t.Fatalf("request dir perm=%#o, want %#o", got, 0o700)
	}
}
