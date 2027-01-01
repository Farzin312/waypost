package decisions

import (
	"errors"
	"path"
	"regexp"
	"strings"
)

// Outcome summaries are prose. "Bearer tokens" and "Reset password: users ..."
// describe incidents, while assignments, quoted values and token-shaped strings
// can expose credentials. Reject the entry before any consumer can quote it.
var outcomeCredential = regexp.MustCompile(`(?i)-----BEGIN (?:[A-Z0-9]+ )?PRIVATE KEY-----|\b(?:` +
	`gh[pousr]_[a-z0-9]{16,}|github_pat_[a-z0-9_]{20,}|sk-[a-z0-9_-]{16,}|AKIA[0-9A-Z]{16}|` +
	`[a-z]+://[^/\s:@]+:[^/\s@]+@|authorization\s*:\s*(?:basic|bearer)\s+\S+|` +
	`^bearer\s+[a-z0-9._~+/-]+=*$|bearer\s+[a-z0-9_~+/]{16,}|` +
	`[a-z0-9_]*(?:token|secret|password|api[_-]key|private[_-]key)\b["']?\s*(?:=\s*\S|:\S|:\s+["']|:\s+[a-z0-9_~+/]{16,}))`)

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

// GuidanceOnly recognizes lists of skill and agent references. Callers with
// a repository can also identify bare definition IDs without reading their text.
func GuidanceOnly(ref string, defined func(string) bool) bool {
	for part := range strings.SplitSeq(ref, ",") {
		part = strings.TrimSpace(strings.Trim(strings.TrimSpace(part), "`"))
		if part == "" {
			continue
		}
		name := strings.ToLower(path.Clean(strings.ReplaceAll(part, "\\", "/")))
		if strings.HasPrefix(name, "skill:") || strings.HasPrefix(name, "agent:") ||
			strings.HasPrefix(name, ".agents/") || strings.HasPrefix(name, ".claude/") ||
			path.Base(name) == "agents.md" || path.Base(name) == "claude.md" ||
			defined != nil && defined(name) {
			continue
		}
		return false
	}
	return ref != ""
}
