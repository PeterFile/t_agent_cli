package patterns

var commonErrorPatterns = []string{
	`(?i)\b(error|fatal|exception|traceback|panic|failed|failure)\b`,
}

var commonDonePatterns = []string{
	`(?i)\b(done|completed|finished|all set|resolved|successfully)\b`,
}

var commonPromptPatterns = []string{
	`(?i)\b(waiting for (?:your )?(?:input|instruction)s?|ready for (?:your )?(?:next )?(?:input|instruction)s?)\b`,
	`(?i)\b(what(?:'s| is)? next|how can i help)\b`,
	`^\s*(?:[\w.-]+@[\w.-]+:)?[~\w./:-]*\s*(?:\$|>|❯)\s*$`,
}

var commonPromptTextPatterns = []string{
	`(?i)\b(waiting for (?:your )?(?:input|instruction)s?|ready for (?:your )?(?:next )?(?:input|instruction)s?)\b`,
	`(?i)\b(what(?:'s| is)? next|how can i help)\b`,
}

var commonShellPromptPatterns = []string{
	`^\s*(?:[\w.-]+@[\w.-]+:)?[~\w./:-]*\s*(?:\$|>|❯)\s*$`,
}

var commonWorkingPatterns = []string{
	`(?i)\b(thinking|analyzing|planning|processing|running|executing|working|generating|searching|applying)\b`,
}

func mergePatterns(groups ...[]string) []string {
	size := 0
	for _, group := range groups {
		size += len(group)
	}
	out := make([]string, 0, size)
	for _, group := range groups {
		out = append(out, group...)
	}
	return out
}
