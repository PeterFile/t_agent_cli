package patterns

var codexPromptPatterns = []string{
	`(?i)\bcodex\b.*\b(ready|waiting|input|instruction)\b`,
	`(?i)\b(press (?:enter|return)(?: to)? (?:send|continue)|enter to send|type your (?:message|prompt)|what(?:'s| is)? next|how can i help)\b`,
	`^\s*(?:codex>\s*|[>❯›])\s*$`,
}

var codexWorkingPatterns = []string{
	`(?i)\bcodex\b.*\b(thinking|analyzing|planning|processing|running|executing|applying)\b`,
}

// NewCodexMatcher returns a best-effort matcher for Codex CLI output.
func NewCodexMatcher() Matcher {
	// TODO: Calibrate regexes against recorded Codex CLI transcripts.
	return newRegexMatcher(regexConfig{
		errors:  mergePatterns(commonErrorPatterns),
		done:    mergePatterns(commonDonePatterns),
		prompt:  mergePatterns(codexPromptPatterns, commonPromptPatterns),
		working: mergePatterns(codexWorkingPatterns, commonWorkingPatterns),
	})
}
