package tmux

import (
	"fmt"
	"strings"
	"testing"
)

// mockCommander records calls and returns preconfigured output.
type mockCommander struct {
	output []byte
	err    error
	calls  [][]string

	outputs [][]byte
	errs    []error
}

func (m *mockCommander) Run(args ...string) ([]byte, error) {
	callIdx := len(m.calls)
	m.calls = append(m.calls, args)
	out := m.output
	err := m.err
	if callIdx < len(m.outputs) {
		out = m.outputs[callIdx]
	}
	if callIdx < len(m.errs) {
		err = m.errs[callIdx]
	}
	return out, err
}

func (m *mockCommander) lastArgs() []string {
	if len(m.calls) == 0 {
		return nil
	}
	return m.calls[len(m.calls)-1]
}

// --- ListPanes ---

func TestListPanes_AllSessions(t *testing.T) {
	raw := strings.Join([]string{
		"%0\t$0\t1-main\t0\t0\tbash\t/home/user\t1234\t1",
		"%1\t$0\t1-main\t0\t1\tcodex\t/home/user/proj\t5678\t0",
	}, "\n")
	m := &mockCommander{output: []byte(raw)}
	c := NewClient(m)

	panes, err := c.ListPanes("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(panes) != 2 {
		t.Fatalf("expected 2 panes, got %d", len(panes))
	}

	// verify -a flag
	args := m.lastArgs()
	if !contains(args, "-a") {
		t.Errorf("expected -a flag, got %v", args)
	}

	p := panes[0]
	if p.ID != "%0" || p.SessionName != "1-main" || p.CurrentCommand != "bash" || !p.Active {
		t.Errorf("pane 0 mismatch: %+v", p)
	}
	p = panes[1]
	if p.ID != "%1" || p.CurrentCommand != "codex" || p.PID != 5678 || p.Active {
		t.Errorf("pane 1 mismatch: %+v", p)
	}
}

func TestListPanes_SpecificSession(t *testing.T) {
	m := &mockCommander{output: []byte("%0\t$0\tsess\t0\t0\tbash\t/tmp\t100\t1\n")}
	c := NewClient(m)

	_, err := c.ListPanes("sess")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	args := m.lastArgs()
	if contains(args, "-a") {
		t.Error("should not use -a when session is specified")
	}
	if !contains(args, "-t") || !contains(args, "sess") {
		t.Errorf("expected -t sess, got %v", args)
	}
}

func TestListPanes_EmptyOutput(t *testing.T) {
	m := &mockCommander{output: []byte("")}
	c := NewClient(m)

	panes, err := c.ListPanes("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(panes) != 0 {
		t.Errorf("expected 0 panes, got %d", len(panes))
	}
}

func TestListPanes_MalformedLineReturnsError(t *testing.T) {
	raw := "%0\t$0\t1-main\t0\t0\tbash\t/home\t1234\t1\ngarbage\n%1\t$0\t1-main\t0\t1\tcodex\t/proj\t5678\t0\n"
	m := &mockCommander{output: []byte(raw)}
	c := NewClient(m)

	panes, err := c.ListPanes("")
	if err == nil {
		t.Fatal("expected error for malformed pane line")
	}
	if !strings.Contains(err.Error(), "malformed pane line") {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(panes) != 2 {
		t.Errorf("expected 2 parsed panes, got %d", len(panes))
	}
}

func TestListPanes_Error(t *testing.T) {
	m := &mockCommander{output: []byte("server not found"), err: fmt.Errorf("exit 1")}
	c := NewClient(m)

	_, err := c.ListPanes("")
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "list-panes") {
		t.Errorf("error should mention list-panes: %v", err)
	}
}

// --- PipePane / UnpipePane ---

func TestPipePane(t *testing.T) {
	m := &mockCommander{}
	c := NewClient(m)

	if err := c.PipePane("%3", "/tmp/log.raw"); err != nil {
		t.Fatal(err)
	}
	args := m.lastArgs()
	if args[0] != "pipe-pane" || args[2] != "%3" {
		t.Errorf("unexpected args: %v", args)
	}
	if !strings.Contains(args[3], "/tmp/log.raw") {
		t.Errorf("log path not in args: %v", args)
	}
}

func TestPipePane_EscapesSingleQuoteInLogPath(t *testing.T) {
	m := &mockCommander{}
	c := NewClient(m)

	if err := c.PipePane("%3", "/tmp/a'b.log"); err != nil {
		t.Fatal(err)
	}
	args := m.lastArgs()
	if args[3] != "cat >> '/tmp/a'\"'\"'b.log'" {
		t.Errorf("unexpected pipe command: %q", args[3])
	}
}

func TestUnpipePane(t *testing.T) {
	m := &mockCommander{}
	c := NewClient(m)

	if err := c.UnpipePane("%3"); err != nil {
		t.Fatal(err)
	}
	args := m.lastArgs()
	if len(args) != 3 || args[0] != "pipe-pane" {
		t.Errorf("unexpected args: %v", args)
	}
}

func TestPipePane_Error(t *testing.T) {
	m := &mockCommander{err: fmt.Errorf("fail"), output: []byte("no pane")}
	c := NewClient(m)

	err := c.PipePane("%99", "/tmp/x")
	if err == nil || !strings.Contains(err.Error(), "%99") {
		t.Errorf("expected error mentioning pane ID: %v", err)
	}
}

// --- SendKeys ---

func TestSendKeys_Normal(t *testing.T) {
	m := &mockCommander{}
	c := NewClient(m)

	if err := c.SendKeys("%5", "ls\n", false); err != nil {
		t.Fatal(err)
	}
	args := m.lastArgs()
	if contains(args, "-l") {
		t.Error("should not have -l without literal")
	}
}

func TestSendKeys_Literal(t *testing.T) {
	m := &mockCommander{}
	c := NewClient(m)

	if err := c.SendKeys("%5", "long text with special chars", true); err != nil {
		t.Fatal(err)
	}
	args := m.lastArgs()
	if !contains(args, "-l") {
		t.Error("expected -l flag for literal mode")
	}
}

// --- SplitWindow ---

func TestSplitWindow(t *testing.T) {
	m := &mockCommander{output: []byte("%42\n")}
	c := NewClient(m)

	id, err := c.SplitWindow("1-main", "codex", "/home/user")
	if err != nil {
		t.Fatal(err)
	}
	if id != "%42" {
		t.Errorf("expected %%42, got %s", id)
	}
	args := m.lastArgs()
	if !contains(args, "-c") || !contains(args, "/home/user") {
		t.Errorf("expected -c /home/user: %v", args)
	}
}

func TestSplitWindow_NoCwd(t *testing.T) {
	m := &mockCommander{output: []byte("%10\n")}
	c := NewClient(m)

	_, err := c.SplitWindow("sess", "", "")
	if err != nil {
		t.Fatal(err)
	}
	args := m.lastArgs()
	if contains(args, "-c") {
		t.Error("should not have -c when cwd is empty")
	}
}

func TestSplitWindow_RetryWithResolvedSessionAlias(t *testing.T) {
	listPanesOut := strings.Join([]string{
		"%0\t$0\t2-ta\t0\t0\tzsh\t/home/user\t123\t1",
		"%1\t$1\twork\t0\t0\tzsh\t/home/user\t124\t1",
	}, "\n")
	m := &mockCommander{
		outputs: [][]byte{
			[]byte("can't find session: ta"),
			[]byte(listPanesOut),
			[]byte("%88\n"),
		},
		errs: []error{
			fmt.Errorf("exit 1"),
			nil,
			nil,
		},
	}
	c := NewClient(m)

	id, err := c.SplitWindow("ta:0.0", "", "")
	if err != nil {
		t.Fatalf("SplitWindow() error: %v", err)
	}
	if id != "%88" {
		t.Fatalf("paneID=%q, want %%88", id)
	}
	if len(m.calls) != 3 {
		t.Fatalf("command calls=%d, want 3", len(m.calls))
	}
	if !contains(m.calls[0], "ta:0.0") {
		t.Fatalf("first split target missing: %v", m.calls[0])
	}
	if !contains(m.calls[2], "2-ta:0.0") {
		t.Fatalf("retry split target missing: %v", m.calls[2])
	}
}

func TestSplitWindow_AmbiguousSessionAliasSkipsRetry(t *testing.T) {
	listPanesOut := strings.Join([]string{
		"%0\t$0\t1-ta\t0\t0\tzsh\t/home/user\t123\t1",
		"%1\t$1\t2-ta\t0\t0\tzsh\t/home/user\t124\t1",
	}, "\n")
	m := &mockCommander{
		outputs: [][]byte{
			[]byte("can't find session: ta"),
			[]byte(listPanesOut),
		},
		errs: []error{
			fmt.Errorf("exit 1"),
			nil,
		},
	}
	c := NewClient(m)

	_, err := c.SplitWindow("ta:0.0", "", "")
	if err == nil {
		t.Fatal("SplitWindow() expected error")
	}
	if len(m.calls) != 2 {
		t.Fatalf("command calls=%d, want 2", len(m.calls))
	}
	if !strings.Contains(err.Error(), "can't find session: ta") {
		t.Fatalf("error=%v, want original missing-session detail", err)
	}
}

func TestSplitWindow_MissingWindowRetriesWithSessionAnchorPane(t *testing.T) {
	sessionPanesOut := strings.Join([]string{
		"%7\t$0\t2-ta\t1\t0\tzsh\t/home/user\t123\t1",
		"%8\t$0\t2-ta\t2\t0\tzsh\t/home/user\t124\t0",
	}, "\n")
	m := &mockCommander{
		outputs: [][]byte{
			[]byte("can't find window: 0"),
			[]byte(sessionPanesOut),
			[]byte("%91\n"),
		},
		errs: []error{
			fmt.Errorf("exit 1"),
			nil,
			nil,
		},
	}
	c := NewClient(m)

	id, err := c.SplitWindow("2-ta:0.0", "", "")
	if err != nil {
		t.Fatalf("SplitWindow() error: %v", err)
	}
	if id != "%91" {
		t.Fatalf("paneID=%q, want %%91", id)
	}
	if len(m.calls) != 3 {
		t.Fatalf("command calls=%d, want 3", len(m.calls))
	}
	if !contains(m.calls[1], "list-panes") || !contains(m.calls[1], "-t") || !contains(m.calls[1], "2-ta") {
		t.Fatalf("session list-panes call mismatch: %v", m.calls[1])
	}
	if !contains(m.calls[2], "%7") {
		t.Fatalf("retry should target anchor pane %%7: %v", m.calls[2])
	}
}

func TestSplitWindow_RetryAliasThenFallbackMissingWindow(t *testing.T) {
	allPanesOut := strings.Join([]string{
		"%0\t$0\t2-ta\t1\t0\tzsh\t/home/user\t123\t1",
		"%1\t$1\twork\t0\t0\tzsh\t/home/user\t124\t1",
	}, "\n")
	sessionPanesOut := strings.Join([]string{
		"%9\t$0\t2-ta\t1\t0\tzsh\t/home/user\t123\t1",
	}, "\n")
	m := &mockCommander{
		outputs: [][]byte{
			[]byte("can't find session: ta"),
			[]byte(allPanesOut),
			[]byte("can't find window: 0"),
			[]byte(sessionPanesOut),
			[]byte("%92\n"),
		},
		errs: []error{
			fmt.Errorf("exit 1"),
			nil,
			fmt.Errorf("exit 1"),
			nil,
			nil,
		},
	}
	c := NewClient(m)

	id, err := c.SplitWindow("ta:0.0", "", "")
	if err != nil {
		t.Fatalf("SplitWindow() error: %v", err)
	}
	if id != "%92" {
		t.Fatalf("paneID=%q, want %%92", id)
	}
	if len(m.calls) != 5 {
		t.Fatalf("command calls=%d, want 5", len(m.calls))
	}
	if !contains(m.calls[2], "2-ta:0.0") {
		t.Fatalf("alias retry target missing: %v", m.calls[2])
	}
	if !contains(m.calls[4], "%9") {
		t.Fatalf("final retry should target anchor pane %%9: %v", m.calls[4])
	}
}

// --- CapturePane ---

func TestCapturePane(t *testing.T) {
	expected := "line1\nline2\nline3\n"
	m := &mockCommander{output: []byte(expected)}
	c := NewClient(m)

	out, err := c.CapturePane("%7", 50)
	if err != nil {
		t.Fatal(err)
	}
	if out != expected {
		t.Errorf("output mismatch: got %q", out)
	}
	args := m.lastArgs()
	if !contains(args, "-S") || !contains(args, "-50") {
		t.Errorf("expected -S -50: %v", args)
	}
}

func TestCapturePane_InvalidLines(t *testing.T) {
	for _, lines := range []int{0, -5} {
		m := &mockCommander{}
		c := NewClient(m)

		_, err := c.CapturePane("%7", lines)
		if err == nil {
			t.Fatalf("expected error for lines=%d", lines)
		}
		if !strings.Contains(err.Error(), "lines must be > 0") {
			t.Fatalf("unexpected error for lines=%d: %v", lines, err)
		}
		if len(m.calls) != 0 {
			t.Fatalf("expected no tmux call for lines=%d, got %d", lines, len(m.calls))
		}
	}
}

func TestSelectPane(t *testing.T) {
	m := &mockCommander{}
	c := NewClient(m)

	if err := c.SelectPane("%5"); err != nil {
		t.Fatal(err)
	}
	args := m.lastArgs()
	if len(args) != 3 || args[0] != "select-pane" || args[2] != "%5" {
		t.Fatalf("unexpected args: %v", args)
	}
}

func TestKillPane(t *testing.T) {
	m := &mockCommander{}
	c := NewClient(m)

	if err := c.KillPane("%8"); err != nil {
		t.Fatal(err)
	}
	args := m.lastArgs()
	if len(args) != 3 || args[0] != "kill-pane" || args[2] != "%8" {
		t.Fatalf("unexpected args: %v", args)
	}
}

// helper
func contains(ss []string, target string) bool {
	for _, s := range ss {
		if s == target {
			return true
		}
	}
	return false
}
