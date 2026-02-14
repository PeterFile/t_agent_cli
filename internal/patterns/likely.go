package patterns

import (
	"regexp"
	"strings"
	"sync"
)

type likelyRegexes struct {
	prompt  map[string][]*regexp.Regexp
	working map[string][]*regexp.Regexp
}

var (
	likelyOnce sync.Once
	likely     likelyRegexes
)

// IsLikelyPrompt reports whether text likely contains an input prompt for the agent.
func IsLikelyPrompt(agentType string, text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	return matchesAny(getLikelyPromptPatterns(agentType), trimmed)
}

// IsLikelyWorking reports whether text likely indicates the agent is still working.
func IsLikelyWorking(agentType string, text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	return matchesAny(getLikelyWorkingPatterns(agentType), trimmed)
}

func initLikelyRegexes() {
	claudePrompt := mergePatterns(claudePromptPatterns, commonPromptTextPatterns)
	claudeWorking := mergePatterns(claudeWorkingPatterns, commonWorkingPatterns)
	openCodePrompt := mergePatterns(openCodePromptPatterns, commonPromptTextPatterns)
	openCodeWorking := mergePatterns(openCodeWorkingPatterns, commonWorkingPatterns)

	likely.prompt = map[string][]*regexp.Regexp{
		"codex":     compilePatterns(mergePatterns(codexPromptPatterns, commonPromptTextPatterns)),
		"gemini":    compilePatterns(mergePatterns(geminiPromptPatterns, commonPromptTextPatterns)),
		"claude":    compilePatterns(claudePrompt),
		"cc":        compilePatterns(claudePrompt),
		"opencode":  compilePatterns(openCodePrompt),
		"open-code": compilePatterns(openCodePrompt),
		"open_code": compilePatterns(openCodePrompt),
		"aider":     compilePatterns(mergePatterns(aiderPromptPatterns, commonPromptTextPatterns)),
		"__generic": compilePatterns(mergePatterns(commonPromptPatterns)),
	}

	likely.working = map[string][]*regexp.Regexp{
		"codex":     compilePatterns(mergePatterns(codexWorkingPatterns, commonWorkingPatterns)),
		"gemini":    compilePatterns(mergePatterns(geminiWorkingPatterns, commonWorkingPatterns)),
		"claude":    compilePatterns(claudeWorking),
		"cc":        compilePatterns(claudeWorking),
		"opencode":  compilePatterns(openCodeWorking),
		"open-code": compilePatterns(openCodeWorking),
		"open_code": compilePatterns(openCodeWorking),
		"aider":     compilePatterns(mergePatterns(aiderWorkingPatterns, commonWorkingPatterns)),
		"__generic": compilePatterns(mergePatterns(commonWorkingPatterns)),
	}
}

func getLikelyPromptPatterns(agentType string) []*regexp.Regexp {
	likelyOnce.Do(initLikelyRegexes)
	norm := normalizeAgentType(agentType)
	if patterns, ok := likely.prompt[norm]; ok {
		return patterns
	}
	return likely.prompt["__generic"]
}

func getLikelyWorkingPatterns(agentType string) []*regexp.Regexp {
	likelyOnce.Do(initLikelyRegexes)
	norm := normalizeAgentType(agentType)
	if patterns, ok := likely.working[norm]; ok {
		return patterns
	}
	return likely.working["__generic"]
}
