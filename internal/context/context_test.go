package context

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/user/t-agent/internal/fsm"
)

type fakeTmux struct {
	mu    sync.Mutex
	sends []sendCall
}

type sendCall struct {
	paneID  string
	text    string
	literal bool
}

func (f *fakeTmux) SendKeys(paneID, text string, literal bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sends = append(f.sends, sendCall{paneID: paneID, text: text, literal: literal})
	return nil
}

type fakeStates struct {
	mu       sync.Mutex
	series   []fsm.State
	fallback fsm.State
	calls    int
}

func (f *fakeStates) PaneState(_ string) (fsm.State, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	idx := f.calls
	f.calls++
	if idx < len(f.series) {
		return f.series[idx], true
	}
	if f.fallback != "" {
		return f.fallback, true
	}
	return fsm.StateUnknown, false
}

func TestExtractRecentLines_SkipsNoiseAndKeepsTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pane.log")
	content := strings.Join([]string{
		"",
		"   ",
		"⠋",
		"⠋",
		"first useful",
		"|",
		"second useful",
		"third useful",
		"",
	}, "\n")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	got, err := ExtractRecentLines(path, 2)
	if err != nil {
		t.Fatalf("ExtractRecentLines() error: %v", err)
	}
	if got != "second useful\nthird useful" {
		t.Fatalf("ExtractRecentLines()=%q", got)
	}
}

func TestSend_WaitsUntilTargetReadyThenInjects(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "from.log")
	if err := os.WriteFile(logPath, []byte("line1\nline2\n"), 0o644); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	tmuxClient := &fakeTmux{}
	states := &fakeStates{series: []fsm.State{fsm.StateWorking, fsm.StateWorking, fsm.StateWaitingInput}}
	sender, err := NewSender(tmuxClient, states, Config{
		PollInterval: 5 * time.Millisecond,
		WaitTimeout:  200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewSender() error: %v", err)
	}

	payload, err := sender.Send(context.Background(), SendRequest{
		FromPaneID:  "%3",
		FromLogPath: logPath,
		ToPaneID:    "%5",
		Lines:       10,
	})
	if err != nil {
		t.Fatalf("Send() error: %v", err)
	}
	if !strings.Contains(payload, "line1") || !strings.Contains(payload, "line2") {
		t.Fatalf("payload should include extracted lines, got %q", payload)
	}
	if len(tmuxClient.sends) != 2 {
		t.Fatalf("SendKeys calls=%d, want 2", len(tmuxClient.sends))
	}
	if tmuxClient.sends[0].paneID != "%5" || !tmuxClient.sends[0].literal {
		t.Fatalf("unexpected first send call: %+v", tmuxClient.sends[0])
	}
	if tmuxClient.sends[1].text != "Enter" || tmuxClient.sends[1].literal {
		t.Fatalf("unexpected enter send call: %+v", tmuxClient.sends[1])
	}
}

func TestSend_TimesOutWhenTargetNotReady(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "from.log")
	if err := os.WriteFile(logPath, []byte("line\n"), 0o644); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	tmuxClient := &fakeTmux{}
	states := &fakeStates{fallback: fsm.StateWorking}
	sender, err := NewSender(tmuxClient, states, Config{
		PollInterval: 5 * time.Millisecond,
		WaitTimeout:  30 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewSender() error: %v", err)
	}

	_, err = sender.Send(context.Background(), SendRequest{
		FromPaneID:  "%3",
		FromLogPath: logPath,
		ToPaneID:    "%5",
	})
	if err == nil {
		t.Fatal("Send() expected timeout error")
	}
	if !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(tmuxClient.sends) != 0 {
		t.Fatalf("SendKeys should not run on timeout, got %d calls", len(tmuxClient.sends))
	}
}
