package archgraph

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/Farzin312/waypost/internal/compmap"
)

// Advisory is a note about the graph. It never affects boundaries.
type Advisory struct {
	Code    string `json:"code"`
	From    string `json:"from"`
	To      string `json:"to"`
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

// legacyInbound lists the active components that still build on an archived or
// deprecated one, by import or by declaration.
func (r *Report) legacyInbound(cm *compmap.Map) {
	byID := make(map[string]compmap.Component)
	legacy := false
	for _, c := range cm.Components {
		byID[c.ID] = c
		legacy = legacy || c.Lifecycle.Disposable()
	}
	if !legacy {
		return
	}
	seen := make(map[CycleEdge]bool)
	for _, e := range r.Edges {
		to := byID[e.To]
		if byID[e.From].Lifecycle.Legacy() || !to.Lifecycle.Disposable() {
			continue
		}
		seen[CycleEdge{e.From, e.To}] = true
		a := Advisory{Code: "legacy_inbound_creep", From: e.From, To: e.To}
		where := ""
		if len(e.SampleSites) > 0 {
			a.File, a.Line = e.SampleSites[0].File, e.SampleSites[0].Line
			where = fmt.Sprintf(" at %s:%d", a.File, a.Line)
		}
		a.Message = fmt.Sprintf("active component %s imports %s (%s) %d time(s)%s; move the use to its replacement", e.From, e.To, to.Lifecycle.EffectiveStage(), e.ImportCount, where)
		r.Advisories = append(r.Advisories, a)
	}
	for _, c := range cm.Components {
		if c.Lifecycle.Legacy() {
			continue
		}
		for _, dep := range c.DependsOn {
			if to := byID[dep]; to.Lifecycle.Disposable() && !seen[CycleEdge{c.ID, dep}] {
				step := "remove it"
				if !r.readsAllOf(c.ID) {
					step = "verify it by hand, because Waypost cannot parse every language in " + c.ID
				}
				r.Advisories = append(r.Advisories, Advisory{Code: "legacy_inbound_creep", From: c.ID, To: dep,
					Message: fmt.Sprintf("active component %s declares a dependency on %s (%s) that no import shows; %s", c.ID, dep, to.Lifecycle.EffectiveStage(), step)})
			}
		}
	}
	slices.SortFunc(r.Advisories, func(a, b Advisory) int { return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To)) })
}

// Importer is one file that imports something from a set of files.
type Importer struct {
	File      string `json:"file"`
	Line      int    `json:"line"`
	Target    string `json:"target"`
	Component string `json:"component,omitempty"` // empty when nothing owns the file
}

// ImportersOf lists the files outside a set that import one inside it, each file
// once. Files that no component owns count too: they still break.
func (r *Report) ImportersOf(inside func(rel string) bool) []Importer {
	found := make(map[string]Importer)
	for _, imp := range r.rawImports {
		if _, ok := found[imp.File]; ok || inside(imp.File) {
			continue
		}
		target := imp.TargetFile
		if imp.TargetPackageDir != "" {
			n := slices.IndexFunc(r.packages[imp.TargetPackageDir], inside)
			if n < 0 {
				continue
			}
			target = r.packages[imp.TargetPackageDir][n]
		} else if !inside(target) {
			continue
		}
		found[imp.File] = Importer{File: imp.File, Line: imp.Line, Target: target, Component: r.fileOwner[imp.File]}
	}
	out := make([]Importer, 0, len(found))
	for _, i := range found {
		out = append(out, i)
	}
	slices.SortFunc(out, func(a, b Importer) int { return cmp.Compare(a.File, b.File) })
	return out
}

// Scanned reports whether the graph read this file, so that silence about its
// imports means something.
func (r *Report) Scanned(rel string) bool { _, ok := r.fileOwner[rel]; return ok }
