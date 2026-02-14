package patterns

import "testing"

func TestNewMatcher_CoversKnownAgentsAndFallback(t *testing.T) {
	cases := []struct {
		name      string
		agentType string
		line      string
		current   State
		want      State
	}{
		{
			name:      "codex prompt",
			agentType: "codex",
			line:      "Codex ready for your next instruction.",
			current:   StateWorking,
			want:      StateWaitingInput,
		},
		{
			name:      "codex chevron prompt",
			agentType: "codex",
			line:      "›",
			current:   StateWorking,
			want:      StateWaitingInput,
		},
		{
			name:      "codex send hint",
			agentType: "codex",
			line:      "Press Enter to send",
			current:   StateWorking,
			want:      StateWaitingInput,
		},
		{
			name:      "gemini working",
			agentType: "gemini",
			line:      "Gemini is thinking about the approach...",
			current:   StateWaitingInput,
			want:      StateWorking,
		},
		{
			name:      "claude error",
			agentType: "claude",
			line:      "Error: failed to apply patch",
			current:   StateWorking,
			want:      StateError,
		},
		{
			name:      "opencode done",
			agentType: "opencode",
			line:      "Task completed successfully.",
			current:   StateWorking,
			want:      StateDone,
		},
		{
			name:      "aider working",
			agentType: "aider",
			line:      "aider is analyzing repository structure",
			current:   StateWaitingInput,
			want:      StateWorking,
		},
		{
			name:      "fallback shell prompt",
			agentType: "unknown-agent",
			line:      "user@host:~/repo$",
			current:   StateWorking,
			want:      StateWaitingInput,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			m := NewMatcher(tc.agentType)
			if m == nil {
				t.Fatal("NewMatcher() returned nil matcher")
			}
			if got := m.Match(tc.line, tc.current); got != tc.want {
				t.Fatalf("Match(%q, %q) = %q, want %q", tc.line, tc.current, got, tc.want)
			}
		})
	}
}

func TestMatch_NoMatchReturnsEmptyState(t *testing.T) {
	m := NewGenericMatcher()
	if got := m.Match("informational output with no state marker", StateWorking); got != StateUnknown {
		t.Fatalf("Match() = %q, want empty state", got)
	}
}

func TestMatch_PrioritizesErrorOverDone(t *testing.T) {
	m := NewGenericMatcher()
	got := m.Match("done with warnings: error count=1", StateWorking)
	if got != StateError {
		t.Fatalf("Match() = %q, want %q", got, StateError)
	}
}

func TestNewMatcher_NormalizesAgentType(t *testing.T) {
	m := NewMatcher("  CLaUdE  ")
	got := m.Match("Claude is waiting for input", StateWorking)
	if got != StateWaitingInput {
		t.Fatalf("Match() = %q, want %q", got, StateWaitingInput)
	}
}

func TestIsLikelyPrompt(t *testing.T) {
	cases := []struct {
		name      string
		agentType string
		text      string
		want      bool
	}{
		{
			name:      "codex send hint",
			agentType: "codex",
			text:      "Press Enter to send",
			want:      true,
		},
		{
			name:      "gemini prompt",
			agentType: "gemini",
			text:      "gemini> ",
			want:      true,
		},
		{
			name:      "generic shell prompt",
			agentType: "unknown",
			text:      "user@host:~/repo$",
			want:      true,
		},
		{
			name:      "working line",
			agentType: "codex",
			text:      "Codex is thinking...",
			want:      false,
		},
		{
			name:      "codex ignores generic shell prompt",
			agentType: "codex",
			text:      "user@host:~/repo$",
			want:      false,
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			if got := IsLikelyPrompt(tc.agentType, tc.text); got != tc.want {
				t.Fatalf("IsLikelyPrompt(%q, %q) = %v, want %v", tc.agentType, tc.text, got, tc.want)
			}
		})
	}
}

func TestIsLikelyWorking(t *testing.T) {
	cases := []struct {
		name      string
		agentType string
		text      string
		want      bool
	}{
		{
			name:      "codex working",
			agentType: "codex",
			text:      "Codex is analyzing repository structure",
			want:      true,
		},
		{
			name:      "claude working",
			agentType: "claude",
			text:      "Claude is planning the patch",
			want:      true,
		},
		{
			name:      "prompt line",
			agentType: "codex",
			text:      "what's next",
			want:      false,
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			if got := IsLikelyWorking(tc.agentType, tc.text); got != tc.want {
				t.Fatalf("IsLikelyWorking(%q, %q) = %v, want %v", tc.agentType, tc.text, got, tc.want)
			}
		})
	}
}
