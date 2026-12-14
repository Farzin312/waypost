package agentgov

import (
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/repoview"
)

const maxPackageBytes = 512 << 10

// Find Remotion in command position after removing quoted text and comments.
// Scripts are evidence only and are never run. Unknown wrappers don't count.
var (
	scriptText     = regexp.MustCompile(`"[^"]*"|'[^']*'|\B#[^\n]*`)
	remotionScript = regexp.MustCompile(`(?:^|[;&|\n])\s*(?:(?:\w+=\S*|npx|bunx|pnpx|cross-env|npm exec|bun x|(?:pnpm|yarn)(?: exec| dlx| run)?|-\S*)\s+)*` +
		`(?:\S*/\.bin/)?remotion\s+(?:render|still|studio|bundle)(?:[\s;&|]|$)`)
)

// A page, player or app shell needs UI checks even when it also renders video.
var appDependencies = []string{
	"next", "expo", "vite", "react-native", "react-scripts", "astro", "gatsby", "react-router", "react-router-dom",
	"@remix-run/react", "electron", "parcel", "webpack-dev-server", "@remotion/player",
}

type Package struct {
	Game    bool
	Dir     string
	Scripts map[string]string
}

type stack struct {
	ui           []Package
	compositions map[string]bool // package directories that only supply video
	found        map[string]bool
	complete     bool
}

func UIPackages(view *repoview.View) []Package {
	return UIPackagesIn(view, view.Paths())
}

// UIPackagesIn limits discovery to the given sorted paths. Files beside a
// manifest still help to classify it.
func UIPackagesIn(view *repoview.View, paths []string) []Package {
	return scanStack(view, paths, maxInventoryBytes).ui
}

// PreparationStack reuses bounded, static manifest discovery for the agent's
// plan. A renderer producing frames can use React without shipping an app.
func PreparationStack(view *repoview.View) ([]Package, map[string]bool) {
	s := scanStack(view, view.Paths(), maxInventoryBytes)
	return s.ui, s.found
}

// CompositionScope reports whether the package nearest to a path only supplies
// video. A nearer manifest that is unreadable or out of bounds exempts nothing.
// The view is scanned once, on first use.
func CompositionScope(view *repoview.View) func(rel string) bool {
	var s *stack
	return func(rel string) bool {
		if s == nil {
			s = scanStack(view, view.Paths(), maxInventoryBytes)
		}
		// Without a renderer, a composition library may be embedded in an app.
		if !s.found["Remotion"] {
			return false
		}
		for dir := path.Dir(rel); ; dir = path.Dir(dir) {
			if _, ok := view.Files[path.Join(dir, "package.json")]; ok {
				return s.compositions[dir]
			}
			if dir == "." || dir == "/" {
				return false
			}
		}
	}
}

func scanStack(view *repoview.View, paths []string, remaining int) *stack {
	s := &stack{complete: true, found: make(map[string]bool), compositions: make(map[string]bool)}
	packages := make(map[string]Package)
	for _, rel := range paths {
		if !view.Files[rel].Regular() {
			continue
		}
		dir := path.Dir(rel)
		switch {
		case rel == "index.html":
			packages["."] = Package{Dir: "."}
		case rel == UIContractPath || strings.HasSuffix(rel, "/"+UIContractPath):
			dir = path.Dir(dir)
			if compmap.StaticComponentInput(path.Join(dir, "package.json")) {
				if _, ok := packages[dir]; !ok {
					packages[dir] = Package{Dir: dir}
				}
			}
		case rel == "supabase/config.toml" || strings.HasSuffix(rel, "/supabase/config.toml"), path.Base(rel) == "postgresql.conf":
			s.found["Postgres or Supabase"] = true
		case path.Ext(rel) == ".uproject" || path.Ext(rel) == ".uplugin":
			s.found["Unreal"] = true
		case path.Ext(rel) == ".blend" || path.Base(rel) == "blender_manifest.toml":
			s.found["Blender"] = true
		}
		if path.Base(rel) != "package.json" || !compmap.StaticComponentInput(rel) {
			continue
		}
		size := view.Files[rel].Size
		if size > int64(min(remaining, maxPackageBytes)) || remaining <= 0 {
			s.complete = false
			continue
		}
		raw, err := view.Read(rel, min(remaining, maxPackageBytes))
		if err != nil {
			s.complete = false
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
			s.complete = false
			continue
		}
		has := func(dep string) bool {
			return p.Dependencies[dep] != nil || p.DevDependencies[dep] != nil ||
				p.PeerDependencies[dep] != nil || p.OptionalDependencies[dep] != nil
		}
		if has("@supabase/supabase-js") || has("supabase") || has("pg") || has("postgres") {
			s.found["Postgres or Supabase"] = true
		}
		if has("express") || has("fastify") || has("@nestjs/core") || has("hono") {
			s.found["Server"] = true
		}
		three := has("three") || has("@react-three/fiber")
		if three {
			s.found["Three.js"] = true
		}
		app := slices.ContainsFunc(appDependencies, has) || strings.TrimSpace(p.Scripts["waypost:ui"]) != ""
		otherEngine := has("phaser") || has("pixi.js") || has("babylonjs") || has("@babylonjs/core")
		game := three || otherEngine
		if has("@remotion/renderer") || has("remotion") && (has("@remotion/cli") || rendersVideo(p.Scripts) ||
			view.Files[path.Join(dir, "remotion.config.ts")].Regular() || view.Files[path.Join(dir, "remotion.config.js")].Regular()) {
			s.found["Remotion"] = true
			if !app && !otherEngine && (!three || has("@remotion/three")) {
				s.compositions[dir] = true
				continue
			}
		}
		if game ||
			has("next") || has("expo") || has("react-native") || has("react") && has("react-dom") ||
			has("vite") && slices.ContainsFunc([]string{"react", "svelte", "vue", "solid-js"}, has) ||
			strings.TrimSpace(p.Scripts["waypost:ui"]) != "" {
			packages[dir] = Package{Dir: dir, Scripts: p.Scripts, Game: game}
		} else if has("remotion") && !app {
			s.compositions[dir] = true
		}
	}
	for _, dir := range sortedKeys(packages) {
		// A page or UI contract outweighs the manifest.
		delete(s.compositions, dir)
		s.ui = append(s.ui, packages[dir])
	}
	s.found["UI"] = len(s.ui) > 0
	return s
}

func rendersVideo(scripts map[string]string) bool {
	for _, script := range scripts {
		if remotionScript.MatchString(scriptText.ReplaceAllString(script, "_")) {
			return true
		}
	}
	return false
}

func (i *Inventory) stackFindings(r *Report, cfg *config.Config, registered map[string]metadata) {
	ids := make(map[string]bool)
	for name := range i.definitions {
		if id, ok := strings.CutPrefix(name, "skill:"); ok {
			ids[id] = true
		}
	}
	for name := range registered {
		if id, ok := strings.CutPrefix(name, "skill:"); ok {
			ids[id] = true
		}
	}
	if cfg != nil {
		for _, skill := range cfg.Skills {
			ids[skill.ID] = true
		}
	}
	for _, id := range sortedKeys(ids) {
		i.checkStack(r, cfg, id)
	}
}

func (i *Inventory) checkStack(r *Report, cfg *config.Config, id string) {
	var family string
	switch {
	case id == "frontend-ui" || id == "impeccable" || id == "frontend-design",
		strings.HasPrefix(id, "tailwind") || strings.HasPrefix(id, "react") || strings.HasPrefix(id, "nextjs"):
		family = "UI"
	case strings.HasPrefix(id, "supabase") || strings.HasPrefix(id, "postgres"):
		family = "Postgres or Supabase"
	case strings.HasPrefix(id, "remotion"):
		family = "Remotion"
	case strings.HasPrefix(id, "threejs") || strings.HasPrefix(id, "r3f"):
		family = "Three.js"
	case strings.HasPrefix(id, "blender"):
		family = "Blender"
	case strings.HasPrefix(id, "unreal"):
		family = "Unreal"
	case id == "bounds" && cfg != nil && cfg.Boundaries.IsEnabled():
		r.add("possible_stack_mismatch", "skill:bounds", "", "review overlap with Waypost's enabled boundary rules", 1, true)
		return
	default:
		return
	}
	if i.stack == nil {
		i.stack = scanStack(i.view, i.paths, i.remaining)
	}
	s := i.stack
	if !s.complete {
		r.incomplete("package.json")
		return
	}
	if !s.found[family] {
		r.add("possible_stack_mismatch", key("skill", id), "", "no "+family+" project detected; review skill compatibility", 1, true)
	}
}
