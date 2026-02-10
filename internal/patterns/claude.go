package patterns

var claudePromptPatterns = []string{
	`(?i)\bclaude\b.*\b(waiting|ready)\b`,
	`(?i)\b(waiting for input|ready for input)\b`,
}

var claudeWorkingPatterns = []string{
	`(?i)\b(?:claude|cc)\b.*\b(thinking|analyzing|planning|processing|working)\b`,
}

// NewClaudeMatcher returns a best-effort matcher for Claude Code output.
func NewClaudeMatcher() Matcher {
	// TODO: Calibrate regexes against recorded Claude Code transcripts.
	return newRegexMatcher(regexConfig{
		errors:  mergePatterns(commonErrorPatterns),
		done:    mergePatterns(commonDonePatterns),
		prompt:  mergePatterns(claudePromptPatterns, commonPromptPatterns),
		working: mergePatterns(claudeWorkingPatterns, commonWorkingPatterns),
	})
}
