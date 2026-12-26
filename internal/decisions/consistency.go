package decisions

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/repoview"
)

// Finding is advice about how decision records refer to each other.
type Finding struct {
	Code    string
	Path    string
	Subject string // the record that needs an edit
	Message string
}

// Index resolves references between records.
type Index struct {
	records []Record
	view    *repoview.View
	number  map[string][]int // records by ID number, then by file name number
	named   map[string]bool  // numbers of every decision file, readable or not
}

func NewIndex(view *repoview.View, records []Record) *Index {
	x := &Index{records: records, view: view, number: make(map[string][]int), named: make(map[string]bool)}
	for i, r := range records {
		n := idNumber(r.ID)
		if n == "" && r.ID == "" && r.Path != SharedFile {
			n = fileNumber(r.Path)
		}
		if n != "" {
			x.number[n] = append(x.number[n], i)
		}
	}
	// A file name can keep the number when the ID does not.
	for i, r := range records {
		if n := fileNumber(r.Path); n != "" && r.Path != SharedFile && len(x.number[n]) == 0 {
			x.number[n] = append(x.number[n], i)
		}
	}
	for rel := range view.Files {
		if n := fileNumber(rel); n != "" && isDecisionFile(rel) {
			x.named[n] = true
		}
	}
	return x
}

var (
	numberedID   = regexp.MustCompile(`(?i)^(?:ADRs?)?[-_ #]*(\d{1,6})$`)
	numberedFile = regexp.MustCompile(`(?i)^(?:ADR[-_]?)?(\d{1,6})(?:[-_.]|$)`)
	namedID      = regexp.MustCompile(`(?i)^[a-z][a-z0-9]*(?:[-_.][a-z0-9]+)*[-_.]\d+$`) // D-12
	recordPath   = regexp.MustCompile(`^[^\s,;:]+\.md(?:#\S*)?$`)
	recordLink   = regexp.MustCompile(`^\[[^\]]*\]\(\s*<?([^)>\s]+)>?\s*\)$`)
)

func idNumber(id string) string {
	if m := numberedID.FindStringSubmatch(strings.TrimSpace(id)); m != nil {
		return trimNumber(m[1])
	}
	return ""
}

func fileNumber(rel string) string {
	if m := numberedFile.FindStringSubmatch(path.Base(rel)); m != nil {
		return trimNumber(m[1])
	}
	return ""
}

func trimNumber(digits string) string {
	if digits = strings.TrimLeft(digits, "0"); digits == "" {
		return "0"
	}
	return digits
}

// Number returns the number a record is cited by, or "".
func (r Record) Number() string {
	if n := idNumber(r.ID); n != "" || r.ID != "" || r.Path == SharedFile {
		return n
	}
	return fileNumber(r.Path)
}

// Name is how people refer to the record.
func (r Record) Name() string {
	if r.ID != "" {
		return r.ID
	}
	return r.Path
}

// Resolve finds the records that a bare reference names. A reference is an ID,
// a number such as ADR-0004, a path or a Markdown link to one. Known is true
// for a reference to a decision file that could not be read as a record. Whole
// is false for prose, which may describe only part of a decision.
func (x *Index) Resolve(ref, dir string) (found []Record, known, whole bool) {
	// A full stop can end the note. A leading one is part of a path.
	ref = strings.TrimRight(strings.TrimSpace(unquote(ref)), " .")
	relative := strings.HasPrefix(ref, "./") || strings.HasPrefix(ref, "../")
	if m := recordLink.FindStringSubmatch(ref); m != nil {
		ref, relative = m[1], true
	}
	if ref == "" {
		return nil, false, false
	}
	for _, r := range x.records {
		if r.ID != "" && strings.EqualFold(r.ID, ref) {
			found = append(found, r)
		}
	}
	if len(found) > 0 {
		return found, true, true
	}
	if n := idNumber(ref); n != "" {
		for _, i := range x.number[n] {
			found = append(found, x.records[i])
		}
		return found, len(found) > 0 || x.named[n], true
	}
	if !recordPath.MatchString(ref) {
		return nil, false, namedID.MatchString(ref)
	}
	rel, _, _ := strings.Cut(ref, "#")
	candidates := []string{path.Clean(rel), path.Join(dir, rel)}
	if relative {
		slices.Reverse(candidates)
	}
	for _, candidate := range candidates {
		if _, ok := x.view.Files[candidate]; !ok {
			continue
		}
		for _, r := range x.records {
			if r.Path == candidate {
				found = append(found, r)
			}
		}
		return found, true, true
	}
	return nil, false, true
}

// references splits items at commas only where every part is a bare reference,
// so "0004, but only the layout" stays one note about part of a decision.
func (x *Index) references(items []string, dir string) []string {
	var out []string
	for _, item := range items {
		parts := strings.Split(item, ",")
		if slices.ContainsFunc(parts, func(part string) bool {
			_, _, whole := x.Resolve(part, dir)
			return !whole && strings.TrimSpace(part) != ""
		}) {
			continue
		}
		for _, part := range parts {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}

// Successors lists the records that replace r, from either side of the link.
func (x *Index) Successors(r Record) []Record {
	var out []Record
	add := func(next Record) {
		if !next.same(r) && !slices.ContainsFunc(out, next.same) {
			out = append(out, next)
		}
	}
	for _, next := range x.records {
		for _, ref := range next.replaces {
			// A note such as "0004: the layout" still names a successor.
			head, _, _ := strings.Cut(ref, ":")
			for _, part := range append(strings.Split(ref, ","), head) {
				for _, old := range x.lookup(part, path.Dir(next.Path)) {
					if old.same(r) {
						add(next)
					}
				}
			}
		}
	}
	for _, item := range r.replacedBy {
		for part := range strings.SplitSeq(item, ",") {
			for _, next := range x.lookup(part, path.Dir(r.Path)) {
				add(next)
			}
		}
	}
	return out
}

// wholeStatus accepts only the replacements and a date after "superseded".
var wholeStatus = regexp.MustCompile(`(?i)^superseded(?:[ ,]+by:?[ ]+(.+?))?(?:[ ,]+(?:on[ ]+)?\(?\d{4}-\d{2}-\d{2}\)?)?[ .]*$`)

// Ended reports whether the decision that ref names was in force in x and is
// fully superseded in next, by a record in force there.
func (x *Index) Ended(ref string, next *Index) bool {
	before, after := x.lookup(ref, "."), next.lookup(ref, ".")
	return len(before) > 0 && len(after) > 0 &&
		!slices.ContainsFunc(before, func(r Record) bool { return !r.inForce() }) &&
		!slices.ContainsFunc(after, func(r Record) bool { return !next.succeeded(r) })
}

// succeeded reports a record that a record in force replaces as a whole. Words
// that name no record may limit what was superseded, so they do not count.
func (x *Index) succeeded(r Record) bool {
	status := wholeStatus.FindStringSubmatch(strings.TrimSpace(r.Status))
	if status == nil {
		return false
	}
	claims := slices.Clone(r.replacedBy)
	if status[1] != "" {
		claims = append(claims, status[1])
	}
	var next []Record
	for _, claim := range claims {
		refs := x.references([]string{claim}, path.Dir(r.Path))
		if len(refs) == 0 {
			return false
		}
		for _, ref := range refs {
			next = append(next, x.lookup(ref, path.Dir(r.Path))...)
		}
	}
	for _, other := range x.records {
		for _, ref := range x.references(other.replaces, path.Dir(other.Path)) {
			if slices.ContainsFunc(x.lookup(ref, path.Dir(other.Path)), r.same) {
				next = append(next, other)
			}
		}
	}
	return slices.ContainsFunc(next, func(other Record) bool { return other.inForce() && !other.same(r) })
}

func (r Record) same(other Record) bool {
	return r.Path == other.Path && r.ID == other.ID && r.Title == other.Title
}

func (x *Index) lookup(ref, dir string) []Record {
	found, _, _ := x.Resolve(ref, dir)
	return found
}

// Consistency compares each record with the ones it says it supersedes. It
// reads that direction only: projects record superseded_by without the matching
// field, and that is not a conflict.
func (x *Index) Consistency() []Finding {
	var out []Finding
	edges := make([][]int, len(x.records))
	for i, r := range x.records {
		for _, ref := range x.references(r.replaces, path.Dir(r.Path)) {
			found, known, _ := x.Resolve(ref, path.Dir(r.Path))
			if !known && !r.Superseded() {
				out = append(out, Finding{Code: "decision_supersedes_missing", Path: r.Path, Subject: r.Name(),
					Message: fmt.Sprintf("supersedes %s, which is not a decision record here; correct the reference", ref)})
			}
			targets := x.positions(found)
			if len(targets) > 1 {
				targets = slices.DeleteFunc(targets, func(n int) bool { return n == i })
			}
			// Two records with one number leave it unclear which is meant.
			if len(targets) == 1 && !slices.Contains(edges[i], targets[0]) {
				edges[i] = append(edges[i], targets[0])
			}
		}
	}
	for _, r := range x.records {
		for _, ref := range x.amended(r) {
			if _, known, _ := x.Resolve(ref, path.Dir(r.Path)); !known && !r.Superseded() {
				out = append(out, Finding{Code: "decision_amends_missing", Path: r.Path, Subject: r.Name(),
					Message: fmt.Sprintf("amends %s, which is not a decision record here; correct the reference", ref)})
			}
		}
	}
	group := cycles(edges)
	for i, r := range x.records {
		for _, n := range edges[i] {
			if old := x.records[n]; r.inForce() && old.inForce() && (group[i] < 0 || group[i] != group[n]) {
				out = append(out, Finding{Code: "decision_supersession_conflict", Path: old.Path, Subject: old.Name(),
					Message: fmt.Sprintf("is still %q, but %s supersedes it; set its status to superseded, or amended if part of it stands", old.Status, r.Name())})
			}
		}
	}
	members := make(map[int][]string)
	first := make(map[int]Record)
	var order []int
	for i, g := range group {
		if g < 0 {
			continue
		}
		if len(members[g]) == 0 {
			order, first[g] = append(order, g), x.records[i]
		}
		members[g] = append(members[g], x.records[i].Name())
	}
	for _, g := range order {
		out = append(out, Finding{Code: "decision_supersession_cycle", Path: first[g].Path, Subject: first[g].Name(),
			Message: "supersedes itself through " + strings.Join(members[g], ", ") + "; keep the newest link only"})
	}
	return out
}

func (x *Index) positions(found []Record) []int {
	var out []int
	for _, want := range found {
		for i, r := range x.records {
			if r.same(want) && !slices.Contains(out, i) {
				out = append(out, i)
			}
		}
	}
	return out
}

// cycles gives nodes on a shared cycle the same number and all others -1.
func cycles(edges [][]int) []int {
	reach := make([][]bool, len(edges))
	for i := range edges {
		if len(edges[i]) == 0 {
			continue
		}
		reach[i] = make([]bool, len(edges))
		for stack := slices.Clone(edges[i]); len(stack) > 0; {
			n := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if !reach[i][n] {
				reach[i][n] = true
				stack = append(stack, edges[n]...)
			}
		}
	}
	group := slices.Repeat([]int{-1}, len(edges))
	for i := range edges {
		if reach[i] == nil || !reach[i][i] || group[i] >= 0 {
			continue
		}
		for n := range edges {
			if reach[i][n] && reach[n] != nil && reach[n][i] {
				group[n] = i
			}
		}
	}
	return group
}
