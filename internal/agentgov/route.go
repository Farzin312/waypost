package agentgov

import (
	"fmt"
	"slices"
	"strings"
)

// maxContextEntryBytes bounds the automatic entries that a context carries.
const maxContextEntryBytes = 1600

// candidate is a definition or a registration that routing can consider.
type candidate struct {
	Entry
	managed, defined bool
}

// Rejection says why routing left a definition out.
type Rejection struct {
	ID       string `json:"id"`
	Category string `json:"category"`
	Reason   string `json:"reason"`
	Detail   string `json:"detail"`
}

// Route is the outcome of routing one set of paths.
type Route struct {
	Selected []Entry     `json:"selected"`
	Rejected []Rejection `json:"rejected"`
}

func (i *Inventory) candidates(registered map[string]metadata) []candidate {
	names := make(map[string]bool)
	for name := range i.definitions {
		names[name] = true
	}
	for name := range registered {
		names[name] = true
	}
	out := make([]candidate, 0, len(names))
	for _, name := range sortedKeys(names) {
		d, defined := i.definitions[name]
		m, managed := registered[name]
		category, id, _ := strings.Cut(name, ":")
		c := candidate{Entry: Entry{ID: id, Category: category, Path: d.Path, Trigger: m.trigger, Paths: m.paths, Components: m.components}, managed: managed, defined: defined}
		if c.Trigger == "" {
			c.Trigger = "on-demand"
		}
		out = append(out, c)
	}
	return out
}

// Defined reports whether a skill or agent of that name exists. The name can
// carry its category, as in skill:release.
func (r Report) Defined(name string) bool {
	return slices.ContainsFunc(r.considered, func(c candidate) bool { return c.defined && Names(c.Category, c.ID, name) })
}

// Names reports whether name means this definition.
func Names(category, id, name string) bool { return name == id || name == key(category, id) }

// Route answers which automatic definitions a change to these paths loads. The
// selection is Eligible itself, so it cannot drift from what context lists. The
// reasons are worked out afterwards and never influence it.
func (r Report) Route(paths, components []string, limit int) Route {
	out := Route{Selected: append([]Entry{}, r.Eligible(paths, components, limit)...), Rejected: []Rejection{}}
	for _, c := range r.considered {
		if slices.ContainsFunc(out.Selected, func(e Entry) bool { return e.Category == c.Category && e.ID == c.ID }) {
			continue
		}
		reason, detail := r.rejection(c, paths, components, len(out.Selected) >= limit)
		out.Rejected = append(out.Rejected, Rejection{ID: c.ID, Category: c.Category, Reason: reason, Detail: detail})
	}
	return out
}

func (r Report) rejection(c candidate, paths, components []string, full bool) (reason, detail string) {
	name := key(c.Category, c.ID)
	var blocking []string
	advisory := make(map[string]bool)
	for _, f := range r.Findings {
		if f.Subject != name && f.Subject != c.Path {
			continue
		}
		if f.Advisory {
			advisory[f.Code] = true
		} else if !slices.Contains(blocking, f.Code) {
			blocking = append(blocking, f.Code)
		}
	}
	slices.Sort(blocking)
	switch {
	case c.Trigger == "auto" && r.policyDisabled:
		return "policy_disabled", "agents_policy is not enabled, so context lists no automatic entries"
	case !c.managed:
		return "unregistered", "it has no entry in .waypost.yaml, so nothing says when it applies"
	case !c.defined:
		return "missing_definition", "it is registered, but its file does not exist"
	case c.Trigger != "auto":
		return "on-demand", "an agent opens it when its description fits the request"
	case r.Incomplete:
		return "scan_incomplete", "the skills and agents were not read completely, so none is automatic"
	case slices.Contains(blocking, "trigger_collision"):
		return "trigger_collision", "another automatic definition answers the same request; run waypost skills"
	case len(blocking) > 0:
		return "blocking_finding", strings.Join(blocking, ", ") + "; run waypost skills"
	case len(c.Paths)+len(c.Components) == 0:
		return "no_scope", "an automatic definition needs paths or components"
	case advisory["empty_scope"]:
		return "empty_scope", "its scope matches no file in this repository"
	case !r.inScope(c, paths, components):
		return "scope_miss", "its paths and components match none of these files"
	case full:
		return "budget_omitted", "the limit of automatic entries was reached first (agents_policy.max_auto_entries)"
	}
	return "budget_omitted", fmt.Sprintf("the automatic entries before it left too little of the %d bytes for its description", maxContextEntryBytes)
}

// inScope looks at the entry that Eligible looked at, whose globs are valid.
func (r Report) inScope(c candidate, paths, components []string) bool {
	return slices.ContainsFunc(r.entries, func(e Entry) bool {
		return e.Category == c.Category && e.ID == c.ID && e.applies(paths, components)
	})
}
