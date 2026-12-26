// Package decisions reads project decision records without executing code.
//
// Records are optional. A repository without any behaves as if this package
// did not exist, and a file without metadata is reported as a pointer whose
// status stays unknown.
package decisions

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/repoview"
)

const (
	// MaxFileBytes bounds each decision file.
	MaxFileBytes = 64 << 10
	// SharedFile may hold one record in frontmatter or one per section.
	SharedFile = "design/decisions.md"
)

// Record is one project decision. An empty Status means none was recorded.
type Record struct {
	ID         string   `json:"id,omitempty"`
	Title      string   `json:"title,omitempty"`
	Status     string   `json:"status,omitempty"`
	Date       string   `json:"date,omitempty"`
	Lens       string   `json:"lens,omitempty"`
	Scope      []string `json:"scope,omitempty"`
	ReopenWhen string   `json:"reopen_when,omitempty"`
	Learned    string   `json:"learned,omitempty"`
	Supersedes string   `json:"supersedes,omitempty"`
	Path       string   `json:"path,omitempty"`
	// Amends changes part of an older decision, which stays in force.
	Amends string `json:"amends,omitempty"`
	// Guard names the checks, rules or tests that hold the decision in place.
	Guard []string `json:"guard,omitempty"`
	// AmendedBy names the accepted decisions that amend this one.
	AmendedBy []string `json:"amended_by,omitempty"`

	// The links as written, one per list item, so that a comma inside an item
	// is not mistaken for a separator.
	replaces, replacedBy, changes []string
	extraGuards                   int // named beyond maxGuards
}

// Superseded also recognizes the common "superseded by ADR-0002" form.
func (r Record) Superseded() bool {
	words := statusWords(r.Status)
	return len(words) > 0 && words[0] == "superseded"
}

// Replaced reports a record that no longer holds at all. "Superseded in part"
// or "for layout only" leaves the rest of the decision in force.
func (r Record) Replaced() bool {
	return r.Superseded() && !slices.ContainsFunc(statusWords(r.Status), func(word string) bool {
		return slices.Contains([]string{"part", "partly", "partial", "partially", "only", "except", "unless", "for"}, word)
	})
}

// inForce reports an accepted record without any note that it changed since.
func (r Record) inForce() bool {
	words := statusWords(r.Status)
	return len(words) > 0 && (words[0] == "accepted" || words[0] == "active") && !slices.ContainsFunc(words, func(word string) bool {
		return slices.Contains([]string{"superseded", "amended", "deprecated", "retired", "replaced"}, word)
	})
}

// holds reports an accepted record that is still in force, amended or not.
func (r Record) holds() bool {
	words := statusWords(r.Status)
	return len(words) > 0 && (words[0] == "accepted" || words[0] == "active" || words[0] == "amended") && !slices.ContainsFunc(words, func(word string) bool {
		return slices.Contains([]string{"superseded", "deprecated", "retired", "replaced"}, word)
	})
}

// Label is the ID followed by what amends it, such as "0001 (amended by 0023)".
func (r Record) Label() string {
	if len(r.AmendedBy) == 0 {
		return r.ID
	}
	return strings.TrimSpace(r.ID + " (amended by " + strings.Join(r.AmendedBy, ", ") + ")")
}

func statusWords(status string) []string {
	return strings.FieldsFunc(strings.ToLower(status), func(c rune) bool { return !unicode.IsLetter(c) })
}

// Result holds the sorted records and one concise diagnostic per unreadable
// file or section.
type Result struct {
	Records     []Record
	Diagnostics []string
}

// Discover reads regular Markdown files in docs/decisions and adr, plus
// design/decisions.md. Malformed input becomes a diagnostic, never an error.
func Discover(view *repoview.View) Result {
	var out Result
	for _, rel := range view.Paths() {
		if !isDecisionFile(rel) || !view.Files[rel].Regular() {
			continue
		}
		raw, err := view.Read(rel, MaxFileBytes)
		if err != nil {
			out.Diagnostics = append(out.Diagnostics, "decision record "+brief(err.Error()))
			continue
		}
		records, problems := parse(rel, raw)
		out.Records = append(out.Records, records...)
		for _, problem := range problems {
			out.Diagnostics = append(out.Diagnostics, fmt.Sprintf("decision record %q: %s", rel, brief(problem.Error())))
		}
	}
	slices.SortStableFunc(out.Records, func(a, b Record) int {
		if (a.ID == "") != (b.ID == "") {
			if a.ID == "" {
				return 1
			}
			return -1
		}
		return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.Path, b.Path), cmp.Compare(a.Title, b.Title))
	})
	NewIndex(view, out.Records).linkAmendments()
	return out
}

func isDecisionFile(rel string) bool {
	if rel == SharedFile {
		return true
	}
	dir, name := path.Split(rel)
	if (dir != "docs/decisions/" && dir != "adr/") || path.Ext(name) != ".md" {
		return false
	}
	return !strings.EqualFold(name, "README.md") && !strings.EqualFold(name, "template.md") && !strings.EqualFold(name, "_template.md")
}

// Active drops superseded records. Records with an unknown status remain.
func Active(records []Record) []Record {
	var out []Record
	for _, r := range records {
		if !r.Superseded() {
			out = append(out, r)
		}
	}
	return out
}

// SelectForChanges returns active records scoped to the changed paths or
// components, then active records without a scope. The count covers relevant
// records beyond limit. Records scoped elsewhere are not counted.
func SelectForChanges(records []Record, affectedPaths, components []string, limit int) ([]Record, int) {
	var scoped, global []Record
	for _, r := range Active(records) {
		switch {
		case len(r.Scope) == 0:
			global = append(global, r)
		case slices.ContainsFunc(r.Scope, func(scope string) bool { return matches(scope, affectedPaths, components) }):
			scoped = append(scoped, r)
		}
	}
	selected := append(scoped, global...)
	keep := min(len(selected), max(0, limit))
	return selected[:keep], len(selected) - keep
}

func matches(scope string, paths, components []string) bool {
	scope = strings.TrimSpace(scope)
	if scope == "" {
		return false
	}
	if slices.Contains(components, scope) {
		return true
	}
	prefix := path.Clean(strings.ReplaceAll(scope, "\\", "/"))
	if prefix == "." {
		return len(paths) > 0
	}
	globs := compmap.CompileGlobs([]string{prefix, prefix + "/**"})
	return slices.ContainsFunc(paths, func(rel string) bool {
		// The literal comparison covers names such as app/[id].
		return rel == prefix || strings.HasPrefix(rel, prefix+"/") || compmap.MatchCompiled(globs, rel)
	})
}

func brief(message string) string {
	message = strings.Join(strings.Fields(message), " ")
	if runes := []rune(message); len(runes) > 160 {
		return string(runes[:157]) + "..."
	}
	return message
}
