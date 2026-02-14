package cmd

import (
	"strings"
	"testing"

	"github.com/user/t-agent/internal/dispatch"
)

func TestFormatSpawnOKMessage_NoPrompt(t *testing.T) {
	msg := formatSpawnOKMessage(dispatch.SpawnResult{
		PaneID:    "%9",
		AgentType: "codex",
	}, false)
	if !strings.Contains(msg, "spawn ok") {
		t.Fatalf("message=%q, want spawn ok", msg)
	}
	if strings.Contains(msg, "prompt") {
		t.Fatalf("message=%q, should not mention prompt", msg)
	}
}

func TestFormatSpawnOKMessage_PromptInjected(t *testing.T) {
	msg := formatSpawnOKMessage(dispatch.SpawnResult{
		PaneID:         "%9",
		AgentType:      "codex",
		PromptInjected: true,
	}, true)
	if !strings.Contains(msg, "prompt injected") {
		t.Fatalf("message=%q, want prompt injected", msg)
	}
}

func TestFormatSpawnOKMessage_PromptBestEffortWarning(t *testing.T) {
	msg := formatSpawnOKMessage(dispatch.SpawnResult{
		PaneID:        "%9",
		AgentType:     "codex",
		PromptWarning: "timed out waiting for prompt",
	}, true)
	if !strings.Contains(msg, "prompt best-effort") {
		t.Fatalf("message=%q, want prompt best-effort", msg)
	}
	if !strings.Contains(msg, "warning: timed out waiting for prompt") {
		t.Fatalf("message=%q, want warning details", msg)
	}
}
