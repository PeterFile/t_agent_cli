package patterns

var aiderPromptPatterns = []string{
	`(?i)^\s*aider[>#]\s*$`,
	`(?i)\baider\b.*\b(waiting|ready)\b`,
}

var aiderWorkingPatterns = []string{
	`(?i)\baider\b.*\b(thinking|analyzing|planning|processing|working)\b`,
}

// NewAiderMatcher returns a best-effort matcher for Aider output.
func NewAiderMatcher() Matcher {
	// TODO: Calibrate regexes against recorded Aider transcripts.
	return newRegexMatcher(regexConfig{
		errors:  mergePatterns(commonErrorPatterns),
		done:    mergePatterns(commonDonePatterns),
		prompt:  mergePatterns(aiderPromptPatterns, commonPromptPatterns),
		working: mergePatterns(aiderWorkingPatterns, commonWorkingPatterns),
	})
}
