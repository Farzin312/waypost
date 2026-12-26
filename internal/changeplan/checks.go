package changeplan

import (
	"path"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
)

type Check struct {
	Check        config.Check `json:"check"`
	Selected     bool         `json:"selected"`
	Reason       string       `json:"reason"`
	Source       string       `json:"definition_source"`
	BaseRequired bool         `json:"base_required,omitempty"`
}

func selectChecks(side Side, impact compmap.Impact, paths []string, full bool, source string) []Check {
	if side.Config == nil {
		return nil
	}
	impacted := unique(impact.DirectComponents, impact.TransitiveDependents)
	componentChecks := make(map[string]bool)
	if side.Map != nil {
		for _, c := range side.Map.Components {
			if slices.Contains(impacted, c.ID) {
				for _, id := range c.Checks {
					componentChecks[id] = true
				}
			}
		}
	}
	pinChecks := make(map[string]bool)
	for _, p := range side.Config.Pins {
		if slices.Contains(impact.TriggeredPins, p.ID) {
			pinChecks[p.CompatibilityCheck] = true
		}
	}
	var out []Check
	for _, c := range side.Config.Checks {
		item := Check{Check: c, Source: source, Selected: true}
		switch {
		case full:
			item.Reason = "full repository verification"
		case pinChecks[c.ID]:
			item.Reason = "cross-repository compatibility"
		case componentChecks[c.ID] || slices.ContainsFunc(c.Components, func(id string) bool { return slices.Contains(impacted, id) }):
			item.Reason = "impacted component"
		case len(c.Paths) == 0 && len(paths) > 0:
			item.Reason = "global repository check"
		default:
			globs := compmap.CompileGlobs(c.Paths)
			item.Selected = slices.ContainsFunc(paths, func(path string) bool { return compmap.MatchCompiled(globs, path) })
			item.Reason = "changed path matched check scope"
			if !item.Selected {
				item.Reason = "no changed paths or impacted components matched"
			}
		}
		out = append(out, item)
	}
	return out
}

// wrapperInput recognizes package-runner definitions and in-repo executable paths.
func wrapperInput(check config.Check, changed string) bool {
	command := check.Command + " " + check.LocalCommand
	tokens := strings.FieldsFunc(command, func(r rune) bool {
		return strings.ContainsRune(" \n\t\r'\";|&()=<>", r)
	})
	npmLike := slices.ContainsFunc(tokens, func(token string) bool {
		switch path.Base(token) {
		case "npm", "npx", "yarn", "pnpm", "bun":
			return true
		}
		return false
	})
	if npmLike && (path.Base(changed) == "package.json" || strings.HasPrefix(changed, "scripts/") || strings.Contains(changed, "/scripts/")) {
		return true
	}
	for _, token := range tokens {
		if token == changed || path.Join(check.Workdir, token) == changed {
			return true
		}
	}
	return false
}

func unionChecks(head, base []Check, paths []string) []Check {
	var result []Check
	handled := make(map[string]bool)
	byID := make(map[string]Check)
	for _, c := range base {
		byID[c.Check.ID] = c
	}
	for _, h := range head {
		b, ok := byID[h.Check.ID]
		if ok {
			handled[h.Check.ID] = true
			if sameExecution(b.Check, h.Check) {
				h.Source = "both"
				if h.Check.IsRequired() && slices.ContainsFunc(paths, func(rel string) bool { return wrapperInput(h.Check, rel) }) {
					h.Source = "head"
					h.BaseRequired = b.Selected && b.Check.IsRequired()
					h.Reason += " (executable inputs changed in candidate)"
				}
				if b.Selected && !h.Selected {
					h.Selected, h.Reason = true, b.Reason
				}
				if b.Check.IsRequired() {
					h.Check.Required = config.BoolPtr(true)
				}
				if config.BoolVal(b.Check.Serial, true) {
					h.Check.Serial = config.BoolPtr(true)
				}
			} else if b.Selected {
				result = append(result, b)
			}
		}
		result = append(result, h)
	}
	for _, b := range base {
		if !handled[b.Check.ID] {
			result = append(result, b)
		}
	}
	return result
}

func sameExecution(a, b config.Check) bool {
	return a.Command == b.Command && a.Workdir == b.Workdir && a.RequiresBin == b.RequiresBin &&
		a.TimeoutSeconds == b.TimeoutSeconds && a.Report == b.Report
}

// Untested identifies affected production owners without a touched test.
func Untested(changes []Ownership, production, test func(string) bool) []string {
	prod, tests := make(map[string]bool), make(map[string]bool)
	mark := func(path string, owners []string) {
		if path == "" {
			return
		}
		var set map[string]bool
		switch {
		case test(path):
			set = tests
		case production(path):
			set = prod
		default:
			return
		}
		for _, owner := range owners {
			set[owner] = true
		}
	}
	for _, ch := range changes {
		old := ch.Path
		if ch.OldPath != "" {
			old = ch.OldPath
		}
		if !test(old) {
			mark(old, ch.OldOwners)
		}
		mark(ch.Path, ch.NewOwners)
	}
	var out []string
	for id := range prod {
		if !tests[id] && strings.TrimSpace(id) != "" {
			out = append(out, id)
		}
	}
	return unique(out)
}

// ComponentChecks projects check scope for inventory owned by one component.
func ComponentChecks(side Side, id string, changes []gitdiff.Change) []Check {
	paths := make([]string, 0, len(changes))
	for _, ch := range changes {
		paths = append(paths, ch.Path)
	}
	return selectChecks(side, compmap.Impact{DirectComponents: []string{id}}, paths, false, "head")
}
