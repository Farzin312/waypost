package decisions

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/compmap"
)

// amendmentNote starts the explanation after a reference, as in "0008 (adds one
// exception)" or "0008: the layout". The parenthesis of a link has no space.
var amendmentNote = regexp.MustCompile(`\s\(|:\s|\s[-–—]\s`)

// amended lists the references in r.changes. An amendment covers part of a
// decision by nature, so a note after the reference is expected.
func (x *Index) amended(r Record) []string {
	var out []string
	for _, item := range r.changes {
		if at := amendmentNote.FindStringIndex(item); at != nil {
			item = item[:at[0]]
		}
		out = append(out, x.references([]string{strings.ReplaceAll(item, " and ", ", ")}, path.Dir(r.Path))...)
	}
	return out
}

// linkAmendments records on each decision the ones in force that amend it.
func (x *Index) linkAmendments() {
	for _, r := range x.records {
		if !r.holds() {
			continue
		}
		for _, ref := range x.amended(r) {
			targets := x.positions(x.lookup(ref, path.Dir(r.Path)))
			// Two records with one number leave it unclear which is meant.
			if len(targets) != 1 || x.records[targets[0]].same(r) {
				continue
			}
			if old := &x.records[targets[0]]; !slices.Contains(old.AmendedBy, r.Name()) {
				old.AmendedBy = append(old.AmendedBy, r.Name())
			}
		}
	}
}

// Amended reports a record in force that a newer one changed in part.
func (r Record) Amended() bool { return r.holds() && len(r.AmendedBy) > 0 }

// Amenders lists the records behind AmendedBy.
func (x *Index) Amenders(r Record) []Record {
	var out []Record
	for _, other := range x.records {
		if slices.Contains(r.AmendedBy, other.Name()) && !other.same(r) {
			out = append(out, other)
		}
	}
	return out
}

var guardName = regexp.MustCompile(`^[A-Za-z0-9_][^\s,;()]*$`)

// MissingGuards lists the guards that name nothing in this repository. known
// recognizes the IDs of checks and rules. A guard written as a sentence is a
// note, so it is not looked up.
func (x *Index) MissingGuards(known func(id string) bool) []Finding {
	var out []Finding
	for _, r := range x.records {
		if r.Superseded() {
			continue
		}
		for _, name := range r.Guard {
			ref := unquote(name)
			if m := recordLink.FindStringSubmatch(ref); m != nil {
				ref = m[1]
			}
			if !guardName.MatchString(strings.TrimPrefix(strings.TrimPrefix(ref, "./"), ".")) || known(ref) || x.exists(ref, path.Dir(r.Path)) {
				continue
			}
			out = append(out, Finding{Code: "decision_guard_missing", Path: r.Path, Subject: r.Name(),
				Message: fmt.Sprintf("is guarded by %q, which is not a check, rule or file here; correct it, or say that nothing guards the decision now", ref)})
		}
	}
	return out
}

// exists accepts a file, a directory or a glob, with an optional test name after
// "#" or "::".
func (x *Index) exists(ref, dir string) bool {
	ref, _, _ = strings.Cut(ref, "#")
	ref, _, _ = strings.Cut(ref, "::")
	ref = strings.TrimSuffix(ref, "/")
	if ref == "" {
		return false
	}
	candidates := []string{path.Clean(ref), path.Join(dir, ref)}
	for _, rel := range candidates {
		if _, ok := x.view.Files[rel]; ok {
			return true
		}
	}
	globs := compmap.CompileGlobs([]string{candidates[0], candidates[0] + "/**"})
	for rel := range x.view.Files {
		if strings.HasPrefix(rel, candidates[0]+"/") || strings.HasPrefix(rel, candidates[1]+"/") || compmap.MatchCompiled(globs, rel) {
			return true
		}
	}
	return false
}
