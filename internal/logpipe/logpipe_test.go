package logpipe

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/user/t-agent/internal/tmux"
)

type fakePipeClient struct {
	pipeCalls   []pipeCall
	unpipeCalls []string
	pipeErr     error
	unpipeErr   error
}

type pipeCall struct {
	paneID  string
	logPath string
}

func (f *fakePipeClient) PipePane(paneID, logPath string) error {
	f.pipeCalls = append(f.pipeCalls, pipeCall{paneID: paneID, logPath: logPath})
	return f.pipeErr
}

func (f *fakePipeClient) UnpipePane(paneID string) error {
	f.unpipeCalls = append(f.unpipeCalls, paneID)
	return f.unpipeErr
}

func TestCleanerStripsANSIAndOSC(t *testing.T) {
	c := NewCleaner()
	var got []byte
	got = append(got, c.Process([]byte("hello \x1b[31mred\x1b[0m\n"))...)
	got = append(got, c.Process([]byte("\x1b]0;title\x07prompt\n"))...)
	got = append(got, c.Flush()...)

	want := "hello red\nprompt\n"
	if string(got) != want {
		t.Fatalf("cleaned output mismatch:\n got: %q\nwant: %q", string(got), want)
	}
}

func TestCleanerHandlesCarriageReturnAndBackspace(t *testing.T) {
	c := NewCleaner()
	var got []byte
	got = append(got, c.Process([]byte("foo\rbar\nabc\b\bde\n"))...)
	got = append(got, c.Flush()...)

	want := "bar\nade\n"
	if string(got) != want {
		t.Fatalf("cleaned output mismatch:\n got: %q\nwant: %q", string(got), want)
	}
}

func TestCleanerHandlesChunkBoundaries(t *testing.T) {
	c := NewCleaner()
	var got []byte
	got = append(got, c.Process([]byte("x\n\x1b[3"))...)
	got = append(got, c.Process([]byte("1mred\x1b[0"))...)
	got = append(got, c.Process([]byte("m\rok\n"))...)
	got = append(got, c.Flush()...)

	want := "x\nok\n"
	if string(got) != want {
		t.Fatalf("cleaned output mismatch:\n got: %q\nwant: %q", string(got), want)
	}
}

func TestAttachStreamsRawToCleanLog(t *testing.T) {
	tmp := t.TempDir()
	fake := &fakePipeClient{}
	m, err := NewManager(fake, Config{
		LogDir:           tmp,
		TailPollInterval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewManager() error: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pane := tmux.Pane{ID: "%3", SessionName: "1-main"}
	files, err := m.Attach(ctx, pane)
	if err != nil {
		t.Fatalf("Attach() error: %v", err)
	}

	if len(fake.pipeCalls) != 1 {
		t.Fatalf("PipePane calls=%d, want 1", len(fake.pipeCalls))
	}
	if fake.pipeCalls[0].paneID != pane.ID {
		t.Fatalf("PipePane paneID=%q, want %q", fake.pipeCalls[0].paneID, pane.ID)
	}
	if fake.pipeCalls[0].logPath != files.RawPath {
		t.Fatalf("PipePane logPath=%q, want %q", fake.pipeCalls[0].logPath, files.RawPath)
	}
	if filepath.Base(files.RawPath) != "1-main_%3.raw.log" {
		t.Fatalf("raw log filename=%q", filepath.Base(files.RawPath))
	}
	if filepath.Base(files.CleanPath) != "1-main_%3.log" {
		t.Fatalf("clean log filename=%q", filepath.Base(files.CleanPath))
	}

	if err := appendRaw(files.RawPath, "foo\rbar\n\x1b[31mred\x1b[0m\n"); err != nil {
		t.Fatalf("appendRaw() error: %v", err)
	}

	waitForFileContent(t, files.CleanPath, "bar\nred\n")

	if err := m.Detach(pane.ID); err != nil {
		t.Fatalf("Detach() error: %v", err)
	}
	if len(fake.unpipeCalls) != 1 || fake.unpipeCalls[0] != pane.ID {
		t.Fatalf("unexpected UnpipePane calls: %#v", fake.unpipeCalls)
	}
}

func TestAttachIdempotentForSamePane(t *testing.T) {
	tmp := t.TempDir()
	fake := &fakePipeClient{}
	m, err := NewManager(fake, Config{LogDir: tmp, TailPollInterval: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewManager() error: %v", err)
	}
	ctx := context.Background()
	pane := tmux.Pane{ID: "%7", SessionName: "sess"}

	first, err := m.Attach(ctx, pane)
	if err != nil {
		t.Fatalf("first Attach() error: %v", err)
	}
	second, err := m.Attach(ctx, pane)
	if err != nil {
		t.Fatalf("second Attach() error: %v", err)
	}
	if first != second {
		t.Fatalf("Attach should return same paths for existing pane, got %+v vs %+v", first, second)
	}
	if len(fake.pipeCalls) != 1 {
		t.Fatalf("PipePane calls=%d, want 1", len(fake.pipeCalls))
	}
}

func TestAttachPipePaneFailureCleansUpTask(t *testing.T) {
	tmp := t.TempDir()
	fake := &fakePipeClient{pipeErr: errors.New("pipe-pane failed")}
	m, err := NewManager(fake, Config{LogDir: tmp, TailPollInterval: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewManager() error: %v", err)
	}

	_, err = m.Attach(context.Background(), tmux.Pane{ID: "%9", SessionName: "sess"})
	if err == nil {
		t.Fatal("Attach() expected error")
	}
	if !strings.Contains(err.Error(), "pipe-pane") {
		t.Fatalf("Attach() error=%v, expected pipe-pane context", err)
	}
	if got := len(m.tasks); got != 0 {
		t.Fatalf("tasks should be cleaned up, got %d", got)
	}
}

func appendRaw(path, s string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(s)
	return err
}

func waitForFileContent(t *testing.T, path, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		b, err := os.ReadFile(path)
		if err == nil && string(b) == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read clean log failed: %v", err)
	}
	t.Fatalf("clean log content mismatch:\n got: %q\nwant: %q", string(b), want)
}
