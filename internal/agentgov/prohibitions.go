package agentgov

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/config"
)

const (
	adviseProhibitions = 8
	prohibitionCode    = "ungrounded_prohibition_cluster"
)

var (
	// "avoid" is an order only where a sentence or an item starts.
	prohibition = regexp.MustCompile(`(?i)\b(?:never|do not|don't|don’t|must not|mustn't)\b|(?:^|[.!?:;]\s+|\n)\s*(?:(?:[-+*]|[0-9]+[.)])\s+)?\**avoid\b`)
	// What makes a prohibition checkable: a test, a check command such as
	// `tool check`, a decision record or a dated crutch.
	grounding = regexp.MustCompile(`(?i)\bADRs?\b|(?-i:` + "`" + `[\w./-]+ (?:check|lint|test|verify|validate)\b)|\bdecisions/|waypost:crutch|` +
		`\bwaypost (?:verify|doctor|sync|graph|skills|video|retirements)\b|\b(?:npm|pnpm|yarn|bun) (?:run|test|exec)\b|\bnpx \S|\bgo (?:test|vet)\b|\bcargo (?:test|clippy)\b|\bpytest\b|\bvitest\b|` +
		`\btests?/|[\w-]*[._-](?:tests?|spec|check)\.\w+\b|\b(?:test|check)[\w-]*\.(?:sh|py|mjs|js|ts)\b`)
)

// prohibitions counts the orders not to do something in the prose of a page.
// Code and comments are examples.
func prohibitions(text string) int {
	n, comment := 0, false
	for _, block := range markdownBlocks(text) {
		if block.code {
			continue
		}
		var prose string
		prose, comment = maskExamples(block.text, comment)
		if mayProhibit(prose) {
			n += len(prohibition.FindAllStringIndex(prose, -1))
		}
	}
	return n
}

// mayProhibit skips the expression, which is slow, on text without its words.
func mayProhibit(prose string) bool {
	prose = strings.ToLower(prose)
	return slices.ContainsFunc([]string{"never", "not", "n't", "n’t", "avoid"}, func(word string) bool { return strings.Contains(prose, word) })
}

// grounded reports a page that names something able to prove it right or wrong.
func (r *Report) grounded(text string) bool {
	return grounding.MatchString(text) || slices.ContainsFunc(r.proofs, func(id string) bool { return strings.Contains(text, "`"+id+"`") })
}

func (r *Report) addProhibitions(subject, rel string, n int) {
	r.add(prohibitionCode, subject, rel, fmt.Sprintf("%s says never or do not %d times and names no check, test, decision or dated crutch; say what to do instead, or let a check own the rule", rel, n), n, true)
}

func proofNames(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	var out []string
	for _, c := range cfg.Checks {
		out = append(out, c.ID)
	}
	for _, rule := range cfg.Rules {
		if rule.VerifiedBy != nil {
			out = append(out, rule.ID)
		}
	}
	return out
}
