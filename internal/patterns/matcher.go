// Package patterns defines agent output pattern matchers for state inference.
package patterns

import "strings"

// State represents FSM states inferred from log lines.
type State string

const (
	// StateUnknown means no transition is suggested by matcher.
	StateUnknown State = ""
	StateIdle    State = "IDLE"
	StateWorking State = "WORKING"
	// StateWaitingInput means the agent is ready for a new prompt/input.
	StateWaitingInput State = "WAITING_INPUT"
	StateDone         State = "DONE"
	StateError        State = "ERROR"
)

// Matcher infers a target state from one output line and the current state.
type Matcher interface {
	Match(line string, currentState State) State
}

// NewMatcher returns a matcher for a given agent type string.
func NewMatcher(agentType string) Matcher {
	switch normalizeAgentType(agentType) {
	case "codex":
		return NewCodexMatcher()
	case "gemini":
		return NewGeminiMatcher()
	case "claude", "cc":
		return NewClaudeMatcher()
	case "opencode", "open-code", "open_code":
		return NewOpenCodeMatcher()
	case "aider":
		return NewAiderMatcher()
	default:
		return NewGenericMatcher()
	}
}

func normalizeAgentType(agentType string) string {
	return strings.ToLower(strings.TrimSpace(agentType))
}
