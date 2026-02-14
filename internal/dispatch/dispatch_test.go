package dispatch

import (
	"context"
	"errors"
	"fmt"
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

	splitID   string
	splitErr  error
	sendErr   error
	sendErrAt map[int]error

	splitCalls []splitCall
	sendCalls  []sendCall
	captureOut []string
	captureErr map[int]error
	captureReq []int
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
	call := len(f.sendCalls)
	if f.sendErrAt != nil {
		if err, ok := f.sendErrAt[call]; ok {
			return err
		}
	}
	return f.sendErr
}

func (f *fakeTmuxClient) CapturePane(_ string, lines int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.captureReq = append(f.captureReq, lines)
	call := len(f.captureReq)
	if f.captureErr != nil {
		if err, ok := f.captureErr[call]; ok {
			return "", err
		}
	}
	if len(f.captureOut) == 0 {
		return "", nil
	}
	idx := call - 1
	if idx >= len(f.captureOut) {
		idx = len(f.captureOut) - 1
	}
	return f.captureOut[idx], nil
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

func TestSpawn_ReadyWaitFailureFallsBackToBestEffortPromptInjection(t *testing.T) {
	tmuxClient := &fakeTmuxClient{splitID: "%3"}
	waiter := &fakeReadyWaiter{err: errors.New("not ready")}
	d, err := New(tmuxClient, Config{StartupDelay: 0, ReadyWaiter: waiter})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	res, err := d.Spawn(context.Background(), SpawnRequest{AgentType: "gemini", Prompt: "hello"})
	if err != nil {
		t.Fatalf("Spawn() error: %v", err)
	}
	if !res.PromptInjected {
		t.Fatal("Spawn() PromptInjected=false, want true")
	}
	if !strings.Contains(res.PromptWarning, "wait ready") {
		t.Fatalf("PromptWarning=%q, want wait ready detail", res.PromptWarning)
	}

	if len(tmuxClient.sendCalls) != 4 {
		t.Fatalf("SendKeys calls=%d, want 4", len(tmuxClient.sendCalls))
	}
}

func TestSpawn_PromptInjectionFailureReturnsWarning(t *testing.T) {
	tmuxClient := &fakeTmuxClient{
		splitID:   "%4",
		sendErrAt: map[int]error{3: errors.New("cannot send")},
	}
	waiter := &fakeReadyWaiter{}
	d, err := New(tmuxClient, Config{StartupDelay: 0, ReadyWaiter: waiter})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	res, err := d.Spawn(context.Background(), SpawnRequest{AgentType: "codex", Prompt: "hello"})
	if err != nil {
		t.Fatalf("Spawn() error: %v", err)
	}
	if res.PromptInjected {
		t.Fatal("Spawn() PromptInjected=true, want false")
	}
	if !strings.Contains(res.PromptWarning, "send prompt") {
		t.Fatalf("PromptWarning=%q, want send prompt detail", res.PromptWarning)
	}
	if len(tmuxClient.sendCalls) != 3 {
		t.Fatalf("SendKeys calls=%d, want 3", len(tmuxClient.sendCalls))
	}
}

func TestSpawn_CodexPromptStillDraftResubmitsEnter(t *testing.T) {
	tmuxClient := &fakeTmuxClient{
		splitID: "%5",
		captureOut: []string{
			"› hello from spawn",
		},
	}
	waiter := &fakeReadyWaiter{}
	d, err := New(tmuxClient, Config{StartupDelay: 0, ReadyWaiter: waiter})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	res, err := d.Spawn(context.Background(), SpawnRequest{
		AgentType: "codex",
		Prompt:    "hello from spawn",
	})
	if err != nil {
		t.Fatalf("Spawn() error: %v", err)
	}
	if !res.PromptInjected {
		t.Fatal("Spawn() PromptInjected=false, want true")
	}

	wantSends := []sendCall{
		{paneID: "%5", text: "codex", literal: true},
		{paneID: "%5", text: "Enter", literal: false},
		{paneID: "%5", text: "hello from spawn", literal: true},
		{paneID: "%5", text: "Enter", literal: false},
		{paneID: "%5", text: "Enter", literal: false},
	}
	if len(tmuxClient.sendCalls) != len(wantSends) {
		t.Fatalf("SendKeys calls=%d, want %d", len(tmuxClient.sendCalls), len(wantSends))
	}
	for i := range wantSends {
		if tmuxClient.sendCalls[i] != wantSends[i] {
			t.Fatalf("send call[%d]=%+v, want %+v", i, tmuxClient.sendCalls[i], wantSends[i])
		}
	}
}

func TestSpawn_CodexPromptDraftAppearsAfterStartupResubmitsEnter(t *testing.T) {
	tmuxClient := &fakeTmuxClient{
		splitID: "%14",
		captureOut: []string{
			"loading model...",
			"› delayed prompt",
		},
	}
	waiter := &fakeReadyWaiter{}
	d, err := New(tmuxClient, Config{StartupDelay: 0, ReadyWaiter: waiter})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	_, err = d.Spawn(context.Background(), SpawnRequest{
		AgentType: "codex",
		Prompt:    "delayed prompt",
	})
	if err != nil {
		t.Fatalf("Spawn() error: %v", err)
	}
	if len(tmuxClient.sendCalls) != 5 {
		t.Fatalf("SendKeys calls=%d, want 5", len(tmuxClient.sendCalls))
	}
	if tmuxClient.sendCalls[4] != (sendCall{paneID: "%14", text: "Enter", literal: false}) {
		t.Fatalf("last send call=%+v, want fallback Enter", tmuxClient.sendCalls[4])
	}
}

func TestSpawn_CodexPromptAlreadySubmittedSkipsResubmit(t *testing.T) {
	tmuxClient := &fakeTmuxClient{
		splitID: "%6",
		captureOut: []string{
			"↳ hello",
		},
	}
	waiter := &fakeReadyWaiter{}
	d, err := New(tmuxClient, Config{StartupDelay: 0, ReadyWaiter: waiter})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	_, err = d.Spawn(context.Background(), SpawnRequest{
		AgentType: "codex",
		Prompt:    "hello",
	})
	if err != nil {
		t.Fatalf("Spawn() error: %v", err)
	}
	if len(tmuxClient.sendCalls) != 4 {
		t.Fatalf("SendKeys calls=%d, want 4", len(tmuxClient.sendCalls))
	}
}

func TestSpawn_NonCodexPromptSkipsResubmit(t *testing.T) {
	tmuxClient := &fakeTmuxClient{
		splitID: "%7",
		captureOut: []string{
			"› hello",
		},
	}
	waiter := &fakeReadyWaiter{}
	d, err := New(tmuxClient, Config{
		StartupDelay: 0,
		ReadyWaiter:  waiter,
		AgentCommands: map[string]string{
			"gemini": "gemini",
		},
	})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	_, err = d.Spawn(context.Background(), SpawnRequest{
		AgentType: "gemini",
		Prompt:    "hello",
	})
	if err != nil {
		t.Fatalf("Spawn() error: %v", err)
	}
	if len(tmuxClient.sendCalls) != 4 {
		t.Fatalf("SendKeys calls=%d, want 4", len(tmuxClient.sendCalls))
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

func TestCodexPromptDraftVisible(t *testing.T) {
	if !codexPromptDraftVisible("› hello", "hello") {
		t.Fatal("codexPromptDraftVisible() should match prompt draft")
	}
	if codexPromptDraftVisible("↳ hello", "hello") {
		t.Fatal("codexPromptDraftVisible() should ignore submitted prompt")
	}
	if !codexPromptSubmittedVisible("↳ hello", "hello") {
		t.Fatal("codexPromptSubmittedVisible() should match submitted prompt")
	}
}

func TestOutputLooksReady_CodexSupportsSendHint(t *testing.T) {
	if got := outputLooksReady("codex", "Press Enter to send"); !got {
		t.Fatal("outputLooksReady() should accept codex send hint")
	}
}

func TestOutputLooksReady_CodexIgnoresGenericShellPrompt(t *testing.T) {
	text := strings.Join([]string{
		"user@host:~/repo$",
		"Loading MCP servers...",
	}, "\n")
	if got := outputLooksReady("codex", text); got {
		t.Fatal("outputLooksReady() should ignore generic shell prompt for codex")
	}
}

func TestOutputLooksReady_CodexPromptSurvivesLongStartupNoise(t *testing.T) {
	var b strings.Builder
	b.WriteString("Codex ready for your next instruction.\n")
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&b, "noise line %d\n", i)
	}
	if got := outputLooksReady("codex", b.String()); !got {
		t.Fatal("outputLooksReady() should keep prompt in extended tail window")
	}
}

func TestCaptureReadyWaiter_StableIdleFallback(t *testing.T) {
	tmuxClient := &fakeTmuxClient{
		captureOut: []string{
			"boot banner\nmcp warning",
			"boot banner\nmcp warning",
			"boot banner\nmcp warning",
		},
	}
	waiter := &captureReadyWaiter{
		tmux:         tmuxClient,
		timeout:      3 * time.Second,
		pollInterval: 300 * time.Millisecond,
		captureLines: 120,
	}

	err := waiter.Wait(context.Background(), "%2", "codex")
	if err != nil {
		t.Fatalf("Wait() error: %v", err)
	}
	if len(tmuxClient.captureReq) < 3 {
		t.Fatalf("CapturePane calls=%d, want >=3 for stable fallback", len(tmuxClient.captureReq))
	}
}

func TestCaptureReadyWaiter_StableIdleFallbackRequiresTimeoutBuffer(t *testing.T) {
	tmuxClient := &fakeTmuxClient{
		captureOut: []string{
			"idle banner",
			"idle banner",
			"idle banner",
			"idle banner",
		},
	}
	waiter := &captureReadyWaiter{
		tmux:         tmuxClient,
		timeout:      1500 * time.Millisecond,
		pollInterval: 300 * time.Millisecond,
		captureLines: 120,
	}

	err := waiter.Wait(context.Background(), "%2", "codex")
	if err == nil {
		t.Fatal("Wait() expected timeout error")
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("Wait() error=%v, want timeout", err)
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
