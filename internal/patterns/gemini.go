package patterns

var geminiPromptPatterns = []string{
	`(?i)\bgemini\b.*\b(ready|waiting)\b`,
	`(?i)\bask gemini\b`,
	`(?i)^\s*gemini>\s*$`,
}

var geminiWorkingPatterns = []string{
	`(?i)\bgemini\b.*\b(thinking|analyzing|planning|processing|working)\b`,
}

// NewGeminiMatcher returns a best-effort matcher for Gemini CLI output.
func NewGeminiMatcher() Matcher {
	// TODO: Calibrate regexes against recorded Gemini CLI transcripts.
	return newRegexMatcher(regexConfig{
		errors:  mergePatterns(commonErrorPatterns),
		done:    mergePatterns(commonDonePatterns),
		prompt:  mergePatterns(geminiPromptPatterns, commonPromptPatterns),
		working: mergePatterns(geminiWorkingPatterns, commonWorkingPatterns),
	})
}
