package staleness

import (
	"cmp"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
)

// rule is a retirement with its patterns prepared.
type rule struct {
	config.Retirement
	scopes, allow, paths []compmap.Glob
	literals             []string
	replacement          string
}

func compile(r config.Retirement) rule {
	out := rule{Retirement: r, scopes: compmap.CompileGlobs(r.Scopes), allow: compmap.CompileGlobs(r.Allow),
		paths: compmap.CompileGlobs(r.Match.Paths), replacement: r.Match.Normal(r.ReplacedBy)}
	for _, literal := range r.Match.Literals {
		out.literals = append(out.literals, r.Match.Normal(literal))
	}
	return out
}

func (r rule) searches(rel string) bool {
	inScope := compmap.MatchCompiled(r.scopes, rel)
	if len(r.Scopes) == 0 {
		inScope = config.IsGuidance(rel)
	}
	return len(r.literals) > 0 && inScope && !historical(rel) && !noise(rel) && !compmap.MatchCompiled(r.allow, rel)
}

// forbids matches a path that should be gone. Scopes limit the text search only.
func (r rule) forbids(rel string) bool {
	return compmap.MatchCompiled(r.paths, rel) && !historical(rel) && !compmap.MatchCompiled(r.allow, rel)
}

// hits returns the line of each live mention.
func (r rule) hits(rel string, f *file) []int {
	whole := f.folded
	if r.Match.CaseSensitive {
		whole = f.text
	}
	// Most files hold none of the words, so rule them out before splitting.
	if !slices.ContainsFunc(r.literals, func(literal string) bool {
		return !slices.ContainsFunc(strings.Fields(literal), func(word string) bool { return !strings.Contains(whole, word) })
	}) {
		return nil
	}
	var out []int
	for _, p := range f.paragraphs(rel) {
		in := p.folded
		if r.Match.CaseSensitive {
			in = p.source
		}
		var spans [][2]int
		for _, literal := range r.literals {
			for _, at := range config.FindWords(in.text, literal) {
				spans = append(spans, [2]int{at, at + len(literal)})
			}
		}
		slices.SortFunc(spans, func(a, b [2]int) int { return cmp.Or(cmp.Compare(a[0], b[0]), cmp.Compare(b[1], a[1])) })
		if len(spans) == 0 || r.named(in.text, spans) || p.marked(r.ID) {
			continue
		}
		// Two literals can overlap in one mention.
		end := 0
		for _, span := range spans {
			if span[0] >= end {
				out = append(out, p.line(in, span[0]))
				end = span[1]
			}
		}
	}
	return out
}

// named reports a mention of the replacement outside the retired names, given in
// order. The old name can hold the new one, as "Old Kit" holds "Kit". Both lists
// are walked once, because a paragraph can be a whole file.
func (r rule) named(text string, spans [][2]int) bool {
	var merged [][2]int
	for _, span := range spans {
		if n := len(merged) - 1; n >= 0 && span[0] < merged[n][1] {
			merged[n][1] = max(merged[n][1], span[1])
		} else {
			merged = append(merged, span)
		}
	}
	n := 0
	for _, at := range config.FindWords(text, r.replacement) {
		end := at + len(r.replacement)
		for n < len(merged) && merged[n][1] < end {
			n++
		}
		if n == len(merged) || at < merged[n][0] {
			return true
		}
	}
	return false
}
