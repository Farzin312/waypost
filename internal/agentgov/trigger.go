package agentgov

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/repopath"
)

type triggerEntry struct {
	Entry
	tokens map[string]bool
	use    map[string]bool // what it is for, comparable across triggers
	files  []int
}

var clauses = regexp.MustCompile(`(?i)\b(use[ \t]+when|skip[ \t]+when)\b[ \t:—-]*`)
var stop = strings.Fields("a an and any are as at be by can do for from has have if in into is it of on or that the their then there these they this those to use using was were when which will with without you your skip only about also relevant need needs task tasks work working help")

func tokens(text string) map[string]bool {
	out := make(map[string]bool)
	for _, word := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if !slices.Contains(stop, word) {
			out[word] = true
		}
	}
	return out
}

func positiveClause(text string) (map[string]bool, bool) {
	hits := clauses.FindAllStringSubmatchIndex(text, 3)
	if len(hits) != 2 || !strings.HasPrefix(strings.ToLower(text[hits[0][2]:hits[0][3]]), "use") ||
		!strings.HasPrefix(strings.ToLower(text[hits[1][2]:hits[1][3]]), "skip") {
		return nil, false
	}
	positive := tokens(text[hits[0][1]:hits[1][0]])
	negative := tokens(text[hits[1][1]:])
	return positive, len(positive) >= 2 && len(negative) >= 2
}

func (r *Report) analyzeTrigger(e Entry, paths []string, cm *compmap.Map, work *int) (triggerEntry, bool) {
	tr := triggerEntry{Entry: e, use: descriptionTokens(e.Description)}
	name := key(e.Category, e.ID)
	if e.Trigger == "auto" {
		var bounded bool
		tr.tokens, bounded = positiveClause(e.Description)
		if !bounded {
			r.add("trigger_bounds", name, "", "auto descriptions require Use when and Skip when, each with at least two distinct significant tokens", 1, false)
			tr.tokens = nil
		}
	} else {
		tr.tokens = tokens(e.Description)
	}

	scoped := len(e.Paths)+len(e.Components) > 0
	if scoped {
		var valid []string
		for _, p := range e.Paths {
			if repopath.ValidateGlob(p) == nil {
				valid = append(valid, p)
			}
		}
		tr.Paths = valid
		globs := compmap.CompileGlobs(valid)
		for n, p := range paths {
			*work -= max(1, len(globs)+len(e.Components))
			if *work < 0 {
				r.incomplete(name)
				return tr, false
			}
			if compmap.MatchCompiled(globs, p) || cm != nil && len(e.Components) != 0 &&
				slices.ContainsFunc(cm.OwnersOf(p), func(owner string) bool { return slices.Contains(e.Components, owner) }) {
				tr.files = append(tr.files, n)
			}
		}
		if len(tr.files) == 0 {
			r.add("empty_scope", name, "", "scope currently matches zero repository files", 1, true)
		}
	}
	return tr, e.Trigger == "auto" && scoped && len(tr.files) != 0 && tr.tokens != nil
}

func (r *Report) compareTriggers(entries []triggerEntry, work *int) {
	for j, a := range entries {
		for _, b := range entries[j+1:] {
			*work -= 1 + min(len(a.tokens), len(b.tokens))
			if *work < 0 {
				r.incomplete("triggers")
				return
			}
			auto := a.Trigger == "auto" && b.Trigger == "auto"
			mixed := !auto && (a.Trigger == "auto" || b.Trigger == "auto")
			common := 0
			if mixed {
				common = triggerOverlap(a.use, b.use, false)
			} else {
				common = triggerOverlap(a.tokens, b.tokens, auto)
			}
			if common == 0 {
				continue
			}
			first, second := key(a.Category, a.ID), key(b.Category, b.ID)
			if auto || mixed {
				if !overlapping(a, b, work) {
					if *work < 0 {
						r.incomplete("triggers")
						return
					}
					continue
				}
			}
			switch {
			case mixed:
				r.add("trigger_collision", first, second, fmt.Sprintf("answers the same request as %s, but only one of them is automatic; merge them, or give each its own Use when and Skip when", second), common, true)
			case auto:
				r.add("trigger_collision", first, second, fmt.Sprintf("auto trigger overlaps %s; narrow the scope or rewrite Use when", second), common, false)
				r.add("trigger_collision", second, first, fmt.Sprintf("auto trigger overlaps %s; narrow the scope or rewrite Use when", first), common, false)
			default:
				r.add("trigger_collision", first, second, "consider consolidating the similar description in "+second, common, true)
			}
		}
	}
}

func triggerOverlap(a, b map[string]bool, matchExact bool) int {
	common := intersection(a, b)
	union := len(a) + len(b) - common
	if matchExact && common == union || common >= 4 && common*4 >= union*3 {
		return common
	}
	return 0
}

func intersection(a, b map[string]bool) int {
	if len(a) > len(b) {
		a, b = b, a
	}
	count := 0
	for token := range maps.Keys(a) {
		if b[token] {
			count++
		}
	}
	return count
}

func overlapping(a, b triggerEntry, work *int) bool {
	if len(a.Paths)+len(a.Components) == 0 || len(b.Paths)+len(b.Components) == 0 {
		return true
	}
	if slices.ContainsFunc(a.Components, func(c string) bool { return slices.Contains(b.Components, c) }) {
		return true
	}
	x, y := a.files, b.files
	for len(x) > 0 && len(y) > 0 {
		*work--
		if *work < 0 {
			return false
		}
		switch {
		case x[0] < y[0]:
			x = x[1:]
		case y[0] < x[0]:
			y = y[1:]
		default:
			return true
		}
	}
	for _, x := range a.Paths {
		for _, y := range b.Paths {
			*work--
			if *work < 0 {
				return false
			}
			if globOverlap(x, y, work) {
				return true
			}
		}
	}
	return false
}
