package patterns

// NewGenericMatcher returns a fallback matcher for unknown agents.
func NewGenericMatcher() Matcher {
	// TODO: Tune fallback patterns with real-world recordings and false-positive stats.
	return newRegexMatcher(regexConfig{
		errors:  mergePatterns(commonErrorPatterns),
		done:    mergePatterns(commonDonePatterns),
		prompt:  mergePatterns(commonPromptPatterns),
		working: mergePatterns(commonWorkingPatterns),
	})
}
