package decisions

import (
	"errors"
	"regexp"
	"strings"
)

// Outcome summaries are prose. "Bearer tokens" and "Reset password: users ..."
// describe incidents, while assignments, quoted values and token-shaped strings
// can expose credentials. Reject the entry before any consumer can quote it.
var outcomeCredential = regexp.MustCompile(`(?i)\b(?:` +
	`gh[pousr]_[a-z0-9]{16,}|github_pat_[a-z0-9_]{20,}|sk-[a-z0-9_-]{16,}|AKIA[0-9A-Z]{16}|` +
	`bearer\s+(?:[a-z0-9._~+/-]{16,}|[a-z0-9]+[._~+/-][a-z0-9._~+/-]+)|` +
	`[a-z0-9_]*(?:token|secret|password|api_key|private_key)\b["']?\s*(?:=\s*\S|:\S|:\s+["']|:\s+[a-z0-9._~+/-]{16,}))`)

func (o Outcome) checkText() error {
	for _, v := range []struct{ name, text string }{
		{"id", o.ID}, {"pattern", o.Pattern}, {"summary", o.Summary}, {"cost", o.Cost}, {"remedy_ref", o.RemedyRef}, {"scope", strings.Join(o.Scope, "\n")},
	} {
		if outcomeCredential.MatchString(v.text) {
			return errors.New("remove possible credentials from " + v.name)
		}
	}
	return nil
}

func outcomeNote(s string) string {
	if outcomeCredential.MatchString(s) {
		return "[possible credential omitted]"
	}
	return brief(s)
}

func guidanceRef(ref string) bool {
	ref = strings.Trim(strings.TrimSpace(ref), "`")
	return strings.HasPrefix(ref, "skill:") || strings.HasPrefix(ref, "agent:") || strings.HasPrefix(ref, ".agents/") || strings.HasPrefix(ref, ".claude/")
}
