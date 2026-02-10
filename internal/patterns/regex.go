package patterns

import (
	"regexp"
	"strings"
)

type regexMatcher struct {
	errorPatterns   []*regexp.Regexp
	donePatterns    []*regexp.Regexp
	promptPatterns  []*regexp.Regexp
	workingPatterns []*regexp.Regexp
}

type regexConfig struct {
	errors  []string
	done    []string
	prompt  []string
	working []string
}

func newRegexMatcher(cfg regexConfig) *regexMatcher {
	return &regexMatcher{
		errorPatterns:   compilePatterns(cfg.errors),
		donePatterns:    compilePatterns(cfg.done),
		promptPatterns:  compilePatterns(cfg.prompt),
		workingPatterns: compilePatterns(cfg.working),
	}
}

func (m *regexMatcher) Match(line string, _ State) State {
	text := strings.TrimSpace(line)
	if text == "" {
		return StateUnknown
	}

	if matchesAny(m.errorPatterns, text) {
		return StateError
	}
	if matchesAny(m.donePatterns, text) {
		return StateDone
	}
	if matchesAny(m.promptPatterns, text) {
		return StateWaitingInput
	}
	if matchesAny(m.workingPatterns, text) {
		return StateWorking
	}
	return StateUnknown
}

func compilePatterns(patterns []string) []*regexp.Regexp {
	if len(patterns) == 0 {
		return nil
	}
	out := make([]*regexp.Regexp, 0, len(patterns))
	for _, pattern := range patterns {
		out = append(out, regexp.MustCompile(pattern))
	}
	return out
}

func matchesAny(patterns []*regexp.Regexp, text string) bool {
	for _, pattern := range patterns {
		if pattern.MatchString(text) {
			return true
		}
	}
	return false
}
