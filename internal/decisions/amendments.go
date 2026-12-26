package decisions

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/repoview"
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

const (
	maxGuards     = 32  // per record
	maxGuardGlobs = 256 // different patterns, each compared with every file
)

var guardName = regexp.MustCompile(`^[A-Za-z0-9_][^\s,;()]*$`)

// MissingGuards lists the guards that name nothing in this repository. known
// recognizes the IDs of checks and rules. A guard written as a sentence is a
// note and a web address is somewhere else, so neither is looked up.
func (x *Index) MissingGuards(known func(id string) bool) []Finding {
	var out []Finding
	files := newGuardFiles(x.view)
	for _, r := range x.records {
		if r.Superseded() {
			continue
		}
		add := func(format string, args ...any) {
			out = append(out, Finding{Code: "decision_guard_missing", Path: r.Path, Subject: r.Name(), Message: fmt.Sprintf(format, args...)})
		}
		for _, name := range r.Guard {
			ref := unquote(name)
			if m := recordLink.FindStringSubmatch(ref); m != nil {
				ref = m[1]
			}
			if strings.Contains(ref, "://") || !guardName.MatchString(strings.TrimLeft(ref, "./")) || known(ref) || files.exist(ref, path.Dir(r.Path)) {
				continue
			}
			add("is guarded by %q, which is not a check, rule or file here; correct it, or say that nothing guards the decision now", ref)
		}
		if r.extraGuards > 0 {
			add("names %d more guards than the %d that are looked up; keep those that would fail if the decision were broken", r.extraGuards, maxGuards)
		}
	}
	if n := len(files.globs); n > maxGuardGlobs {
		out = append(out, Finding{Code: "decision_guard_missing", Path: x.records[0].Path, Subject: "guards",
			Message: fmt.Sprintf("the decisions name more than %d different patterns as guards, and the rest were not looked up; name files instead", maxGuardGlobs)})
	}
	return out
}

// guardFiles answers what exists in the tree. Folders are listed once, and each
// pattern is compared with the files once.
type guardFiles struct {
	view  *repoview.View
	dirs  map[string]bool
	globs map[string]bool
}

func newGuardFiles(view *repoview.View) *guardFiles {
	return &guardFiles{view: view, globs: make(map[string]bool)}
}

// LookupFiles returns the lookup that guards use, for other references to files:
// a file, a folder or a glob, from the root or from dir. Past its limit of
// different globs it finds everything, so it never invents a missing file.
func LookupFiles(view *repoview.View) func(ref, dir string) bool { return newGuardFiles(view).exist }

// exist accepts a file, a folder or a glob, from the root or from the folder of
// the record, with an optional test name after "#" or "::".
func (g *guardFiles) exist(ref, dir string) bool {
	ref, _, _ = strings.Cut(ref, "#")
	ref, _, _ = strings.Cut(ref, "::")
	if ref = strings.TrimSuffix(ref, "/"); ref == "" {
		return false
	}
	if g.dirs == nil {
		g.dirs = make(map[string]bool)
		for rel := range g.view.Files {
			for parent := path.Dir(rel); parent != "." && !g.dirs[parent]; parent = path.Dir(parent) {
				g.dirs[parent] = true
			}
		}
	}
	candidates := []string{path.Clean(ref), path.Join(dir, ref)}
	for _, rel := range candidates {
		if _, ok := g.view.Files[rel]; ok || g.dirs[rel] {
			return true
		}
	}
	return strings.ContainsAny(ref, "*?[") && slices.ContainsFunc(candidates, g.matches)
}

func (g *guardFiles) matches(pattern string) bool {
	found, done := g.globs[pattern]
	if done {
		return found
	}
	if len(g.globs) >= maxGuardGlobs {
		g.globs["\x00"] = true // over the limit, which one finding reports
		return true
	}
	globs := compmap.CompileGlobs([]string{pattern, pattern + "/**"})
	for rel := range g.view.Files {
		if found = compmap.MatchCompiled(globs, rel); found {
			break
		}
	}
	g.globs[pattern] = found
	return found
}
