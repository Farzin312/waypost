package agentgov

import (
	"encoding/json"
	"path"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/repoview"
)

const maxPackageBytes = 512 << 10

type Package struct {
	Dir     string
	Scripts map[string]string
}

func UIPackages(view *repoview.View) []Package {
	packages, _, _ := scanStack(view, view.Paths(), maxInventoryBytes)
	return packages
}

func scanStack(view *repoview.View, paths []string, remaining int) (ui []Package, supabase bool, complete bool) {
	complete = true
	for _, rel := range paths {
		if rel == "supabase/config.toml" || strings.HasSuffix(rel, "/supabase/config.toml") {
			supabase = true
		}
		if path.Base(rel) != "package.json" || !compmap.StaticComponentInput(rel) || !view.Files[rel].Regular() {
			continue
		}
		size := view.Files[rel].Size
		if size > int64(min(remaining, maxPackageBytes)) || remaining <= 0 {
			complete = false
			continue
		}
		raw, err := view.Read(rel, min(remaining, maxPackageBytes))
		if err != nil {
			complete = false
			continue
		}
		remaining -= len(raw)
		var p struct {
			Dependencies         map[string]json.RawMessage
			DevDependencies      map[string]json.RawMessage
			PeerDependencies     map[string]json.RawMessage
			OptionalDependencies map[string]json.RawMessage
			Scripts              map[string]string
		}
		if json.Unmarshal(raw, &p) != nil {
			complete = false
			continue
		}
		has := func(dep string) bool {
			return p.Dependencies[dep] != nil || p.DevDependencies[dep] != nil ||
				p.PeerDependencies[dep] != nil || p.OptionalDependencies[dep] != nil
		}
		if has("@supabase/supabase-js") || has("supabase") {
			supabase = true
		}
		if has("next") || has("expo") || has("react") && has("react-dom") ||
			has("vite") && slices.ContainsFunc([]string{"react", "svelte", "vue", "solid-js"}, has) {
			ui = append(ui, Package{Dir: path.Dir(rel), Scripts: p.Scripts})
		}
	}
	return ui, supabase, complete
}

func (i *Inventory) stackFindings(r *Report, cfg *config.Config, registered map[string]metadata) {
	stackCandidates := []string{"frontend-ui", "impeccable", "frontend-design", "supabase-linter"}
	if slices.ContainsFunc(stackCandidates, func(id string) bool { return i.hasSkill(id, cfg, registered) }) {
		if !i.stackScanned {
			i.ui, i.supabase, i.stackComplete = scanStack(i.view, i.paths, i.remaining)
			i.stackScanned = true
		}
		if i.stackComplete {
			for _, id := range stackCandidates {
				if i.hasSkill(id, cfg, registered) && (id == "supabase-linter" && !i.supabase || id != "supabase-linter" && len(i.ui) == 0) {
					r.add("possible_stack_mismatch", key("skill", id), "", "review this skill against the detected repository stack", 1, true)
				}
			}
		} else {
			r.incomplete("package.json")
		}
	}
	if cfg != nil && cfg.Boundaries.IsEnabled() && i.hasSkill("bounds", cfg, registered) {
		r.add("possible_stack_mismatch", "skill:bounds", "", "review overlap with Waypost's enabled boundary rules", 1, true)
	}
}

func (i *Inventory) hasSkill(id string, cfg *config.Config, registered map[string]metadata) bool {
	_, defined := i.definitions[key("skill", id)]
	_, managed := registered[key("skill", id)]
	return defined || managed || cfg != nil && slices.ContainsFunc(cfg.Skills, func(s config.SkillRef) bool { return s.ID == id })
}
