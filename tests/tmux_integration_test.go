//go:build integration
// +build integration

package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/user/t-agent/internal/discovery"
	"github.com/user/t-agent/internal/dispatch"
	"github.com/user/t-agent/internal/logpipe"
	"github.com/user/t-agent/internal/orchestrator"
	"github.com/user/t-agent/internal/registry"
	"github.com/user/t-agent/internal/tmux"
)

func TestIntegration_OrchestratorDiscoveryAndLogpipe(t *testing.T) {
	requireTmux(t)

	sessionName := uniqueSessionName("t_agent_it_orch")
	sessionID := runTmux(t, "new-session", "-d", "-P", "-F", "#{session_id}", "-s", sessionName)
	t.Cleanup(func() { runTmuxIgnoreErr("kill-session", "-t", sessionID) })

	client := tmux.New()

	root := t.TempDir()
	logDir := filepath.Join(root, "logs")
	registryPath := filepath.Join(root, "registry", "registry.json")

	disc, err := discovery.New(client, discovery.Config{
		Session:      sessionID,
		PollInterval: 40 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("discovery.New() error: %v", err)
	}
	logMgr, err := logpipe.NewManager(client, logpipe.Config{
		LogDir:           logDir,
		TailPollInterval: 20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("logpipe.NewManager() error: %v", err)
	}
	reg, err := registry.New(registry.Config{
		Path:    registryPath,
		Session: sessionName,
	})
	if err != nil {
		t.Fatalf("registry.New() error: %v", err)
	}

	orch, err := orchestrator.New(orchestrator.Config{
		Discovery: disc,
		Logpipe:   logMgr,
		Registry:  reg,
		TailPoll:  20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("orchestrator.New() error: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- orch.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	waitFor(t, 5*time.Second, "orchestrator initial discovery", func() bool {
		return len(orch.Snapshot()) > 0
	})

	paneID := runTmux(
		t,
		"split-window",
		"-h",
		"-P",
		"-F",
		"#{pane_id}",
		"-t",
		sessionID,
		`sh -lc 'i=0; while [ "$i" -lt 30 ]; do printf "it-marker-orchestrator\n"; i=$((i+1)); sleep 0.2; done; sleep 2'`,
	)

	var logPath string
	waitFor(t, 5*time.Second, "new pane tracked by orchestrator", func() bool {
		snapshot := orch.Snapshot()
		for _, pane := range snapshot {
			if pane.PaneID == paneID && strings.TrimSpace(pane.LogPath) != "" {
				logPath = pane.LogPath
				return true
			}
		}
		return false
	})

	deadline := time.Now().Add(5 * time.Second)
	matched := false
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(logPath)
		if err == nil && strings.Contains(string(raw), "it-marker-orchestrator") {
			matched = true
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !matched {
		clean, _ := os.ReadFile(logPath)
		rawPath := strings.TrimSuffix(logPath, ".log") + ".raw.log"
		raw, _ := os.ReadFile(rawPath)
		panePipe := runTmux(t, "display-message", "-p", "-t", paneID, "#{pane_pipe}")
		t.Fatalf("timeout waiting clean marker in %s; clean=%q raw=%q pipe=%q", logPath, string(clean), string(raw), panePipe)
	}

	if strings.TrimSpace(logPath) == "" {
		t.Fatal("expected non-empty clean log path")
	}
	doc := readRegistryDoc(t, registryPath)
	if len(doc.Panes) == 0 {
		t.Fatal("registry should contain at least one pane")
	}
}

func TestIntegration_DispatchSpawnPromptInjection(t *testing.T) {
	requireTmux(t)

	sessionName := uniqueSessionName("t_agent_it_dispatch")
	sessionID := runTmux(t, "new-session", "-d", "-P", "-F", "#{session_id}", "-s", sessionName)
	t.Cleanup(func() { runTmuxIgnoreErr("kill-session", "-t", sessionID) })

	client := tmux.New()
	panes, err := client.ListPanes(sessionID)
	if err != nil {
		t.Fatalf("ListPanes() error: %v", err)
	}
	if len(panes) == 0 {
		t.Fatal("expected at least one pane in test session")
	}
	targetPane := panes[0].ID

	dispatcher, err := dispatch.New(client, dispatch.Config{
		Target:            targetPane,
		StartupDelay:      50 * time.Millisecond,
		ReadyTimeout:      8 * time.Second,
		ReadyPollInterval: 100 * time.Millisecond,
		CaptureLines:      120,
		AgentCommands: map[string]string{
			"codex": `sh -lc 'printf "Press Enter to send\n› "; IFS= read -r line; printf "RECV:%s\n" "$line"; sleep 1'`,
		},
	})
	if err != nil {
		t.Fatalf("dispatch.New() error: %v", err)
	}

	res, err := dispatcher.Spawn(context.Background(), dispatch.SpawnRequest{
		AgentType: "codex",
		Prompt:    "integration prompt",
	})
	if err != nil {
		t.Fatalf("Spawn() error: %v", err)
	}
	if strings.TrimSpace(res.PaneID) == "" {
		t.Fatal("Spawn() returned empty pane ID")
	}

	waitFor(t, 8*time.Second, "prompt injected into spawned pane", func() bool {
		out, err := client.CapturePane(res.PaneID, 120)
		if err != nil {
			return false
		}
		return strings.Contains(out, "RECV:integration prompt")
	})
}

func requireTmux(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not found")
	}
}

func runTmux(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("tmux", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("tmux %s failed: %v (%s)", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out))
}

func runTmuxIgnoreErr(args ...string) {
	cmd := exec.Command("tmux", args...)
	_, _ = cmd.CombinedOutput()
}

func waitFor(t *testing.T, timeout time.Duration, label string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", label)
}

func uniqueSessionName(prefix string) string {
	return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
}

func readRegistryDoc(t *testing.T, path string) registry.Document {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s) error: %v", path, err)
	}
	var doc registry.Document
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("Unmarshal registry doc error: %v", err)
	}
	return doc
}
