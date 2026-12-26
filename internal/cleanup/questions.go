package cleanup

import (
	"cmp"
	"slices"
	"strings"
)

// Question groups the candidates that one answer settles.
type Question struct {
	Scope        []string `json:"scope"`
	Question     string   `json:"question"`
	Files        int      `json:"files"`
	Bytes        int64    `json:"bytes"`
	Active       int      `json:"active_consumers"`
	TestOnly     int      `json:"test_only_consumers"`
	Recovery     string   `json:"recovery"`
	CoverageGaps []string `json:"coverage_gaps,omitempty"`
	Recommended  string   `json:"recommended"`
}

// asks says what the owner knows and the repository does not, most telling first.
var asks = []struct{ code, question string }{
	{"tracked_files", "The folder holds files that Git tracks. Is it a cache at all?"},
	{"nested_repository", "The folder holds another Git repository. Does its history exist anywhere else?"},
	{"not_ignored", "Is anything in this folder work that was never committed?"},
	{"walk_incomplete", "What is in the part of this folder that could not be read?"},
	{"local_cache", "Can this folder be rebuilt, and is nobody using it now?"},
	{"uncommitted", "Should the uncommitted work in it be committed or dropped?"},
	{"no_git", "Is there a copy of this anywhere else?"},
	{"last_proof", "Which of these keeps the test that a rule relies on?"},
	{"delete_when", "Has the condition in delete_when been met?"},
	{"still_active", "Is this finished? If so, give it a lifecycle stage and a review date."},
	{"migration_over", "Is the migration that this documents over?"},
	{"no_files", "Can the empty component leave the policy?"},
	{"test_consumers", "Do its remaining tests protect anything that still ships?"},
	{"legacy_consumers", "Can it go together with the old components that use it?"},
	{"declared_dependents", "Do the components that declare it still need it?"},
	{"policy_binding", "Should the policy entries that name it go too, or cover something else?"},
	{"decision_stands", "Is the decision behind this block over? If so, supersede it in the change that removes the block."},
	{"shared_files", "Which component should own the shared files?"},
	{"named_by", "Do the files that name it still run?"},
	{"graph_blind", "Does anything outside the import graph still load it?"},
	{"scan_errors", "Does a file that could not be scanned use it?"},
	{"tag_moved", "The tag on the remote is another commit. Which one is right?"},
	{"keep_reason", "Does the written reason to keep it still hold?"},
	{"no_review_date", "When should it be looked at again?"},
	{"not_searched", "Do the files that could not be searched still use the old name?"},
}

// questions groups the open candidates by what they need to know, the largest
// first, because an owner answers five questions and skims fifty.
func questions(candidates []Candidate) ([]Question, int) {
	groups := make(map[string]*Question)
	var order []string
	for _, c := range candidates {
		if c.Disposition != AskOwner {
			continue
		}
		text := "Can this go?"
		for _, ask := range asks {
			if c.has(ask.code) {
				text = ask.question
				break
			}
		}
		recovery := "no archive tag"
		switch {
		case c.Recovery != nil:
			recovery = c.Recovery.String()
		case c.Kind == "local_dir":
			recovery = "not in Git, so deleting it is final"
		case c.Kind != "component" && c.Kind != "path":
			recovery = "in Git history"
		}
		key := strings.Join([]string{text, c.recommended, recovery}, "\x00")
		q := groups[key]
		if q == nil {
			q = &Question{Question: text, Recommended: c.recommended, Recovery: recovery}
			groups[key], order = q, append(order, key)
		}
		q.Scope = append(q.Scope, c.ID)
		q.Files += c.Files
		q.Bytes += c.Bytes
		if c.Consumers != nil {
			q.Active += c.Consumers.Active
			q.TestOnly += c.Consumers.TestOnly
		}
		for _, gap := range c.CoverageGaps {
			if len(q.CoverageGaps) < maxListed && !slices.Contains(q.CoverageGaps, gap) {
				q.CoverageGaps = append(q.CoverageGaps, gap)
			}
		}
	}
	out := make([]Question, 0, len(order))
	for _, key := range order {
		out = append(out, *groups[key])
	}
	slices.SortStableFunc(out, func(a, b Question) int { return cmp.Compare(b.Bytes, a.Bytes) })
	keep := min(len(out), MaxQuestions)
	return out[:keep], len(out) - keep
}
