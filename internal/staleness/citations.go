package staleness

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/decisions"
	"github.com/Farzin312/waypost/internal/repoview"
)

var (
	citedNumber = regexp.MustCompile(`(?i)\b(?:ADRs?[-_ #]*(\d{1,6})|decisions?[ #]+(\d{3,6}))\b`)
	// openStatus is wording that tells the reader the decision no longer holds.
	openStatus = regexp.MustCompile(`(?i)\b(?:supersed\w*|amended|archived)\b`)
)

// cited is a decision together with the ways a page can name it.
type cited struct {
	record decisions.Record
	number string // empty when another record shares it
	names  []string
}

func citable(r decisions.Record, shared bool) cited {
	c := cited{record: r}
	if n := r.Number(); !shared {
		c.number = n
	}
	// An ID such as D-12 is distinctive. A bare number or word is not.
	if strings.ContainsFunc(r.ID, unicode.IsLetter) && strings.ContainsFunc(r.ID, unicode.IsDigit) && len(r.ID) > 2 {
		c.names = append(c.names, r.ID)
	}
	if r.Path != decisions.SharedFile {
		c.names = append(c.names, path.Base(r.Path))
	}
	return c
}

func (c cited) at(p paragraph) int {
	for _, name := range c.names {
		if found := find(p.text, name); len(found) > 0 {
			return found[0]
		}
	}
	if c.number != "" {
		for _, m := range citedNumber.FindAllStringSubmatchIndex(p.text, -1) {
			from := 2
			if m[from] < 0 {
				from = 4
			}
			if digits := strings.TrimLeft(p.text[m[from]:m[from+1]], "0"); digits == c.number || digits == "" && c.number == "0" {
				return m[0]
			}
		}
	}
	return -1
}

// DecisionReplaced reports whether the decision that ref names no longer holds.
// It is false when ref is empty, unknown or names a record that still does.
func DecisionReplaced(view *repoview.View, ref string) bool {
	if ref == "" {
		return false
	}
	found, _, _ := decisions.NewIndex(view, decisions.Discover(view).Records).Resolve(ref, ".")
	return len(found) > 0 && !slices.ContainsFunc(found, func(r decisions.Record) bool { return !r.Replaced() })
}

// citations reports guidance that rests on a decision which no longer holds and
// does not say so.
func (s *scan) citations(index *decisions.Index, records []decisions.Record) {
	numbers := make(map[string]int)
	for _, r := range records {
		numbers[r.Number()]++
	}
	type old struct {
		cited
		next []cited
	}
	var gone []old
	for _, r := range records {
		if !r.Replaced() {
			continue
		}
		entry := old{cited: citable(r, numbers[r.Number()] > 1)}
		for _, next := range index.Successors(r) {
			entry.next = append(entry.next, citable(next, false))
		}
		gone = append(gone, entry)
	}
	if len(gone) == 0 {
		return
	}
	guidance := compmap.CompileGlobs(config.GuidanceGlobs())
	for _, rel := range s.View.Paths() {
		if !compmap.MatchCompiled(guidance, rel) || historical(rel) {
			continue
		}
		f := s.read(rel)
		if f == nil {
			continue
		}
		reported := make(map[int]bool)
		for _, p := range f.paragraphs(rel) {
			for n, o := range gone {
				at := o.at(p)
				if at < 0 || reported[n] || openStatus.MatchString(p.text) || openStatus.MatchString(p.section) {
					continue
				}
				names, current := make([]string, 0, len(o.next)), false
				for _, next := range o.next {
					names = append(names, next.record.Name())
					current = current || next.at(p) >= 0
				}
				if current {
					continue
				}
				reported[n] = true
				fix := "; cite the decision that replaced it, or say that it is superseded"
				if len(names) > 0 {
					fix = " by " + strings.Join(names, ", ") + "; cite that instead, or say that it is superseded"
				}
				s.add(Finding{Code: "superseded_decision_cited", Subject: o.record.Name(), Path: rel, Line: p.line(at),
					Message: fmt.Sprintf("relies on decision %s, which is superseded%s", o.record.Name(), fix)})
			}
		}
	}
}
