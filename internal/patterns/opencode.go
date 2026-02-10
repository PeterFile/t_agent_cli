package patterns

var openCodePromptPatterns = []string{
	`(?i)\bopencode\b.*\b(waiting|ready)\b`,
}

var openCodeWorkingPatterns = []string{
	`(?i)\bopencode\b.*\b(thinking|analyzing|planning|processing|working)\b`,
}

// NewOpenCodeMatcher returns a best-effort matcher for OpenCode output.
func NewOpenCodeMatcher() Matcher {
	// TODO: Calibrate regexes against recorded OpenCode transcripts.
	return newRegexMatcher(regexConfig{
		errors:  mergePatterns(commonErrorPatterns),
		done:    mergePatterns(commonDonePatterns),
		prompt:  mergePatterns(openCodePromptPatterns, commonPromptPatterns),
		working: mergePatterns(openCodeWorkingPatterns, commonWorkingPatterns),
	})
}
