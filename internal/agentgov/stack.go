package agentgov

import (
	"cmp"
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

// Find a renderer in command position after removing quoted text and comments.
// Scripts are evidence only and are never run. Unknown wrappers don't count.
var (
	scriptText     = regexp.MustCompile(`"[^"]*"|'[^']*'|\B#[^\n]*`)
	remotionScript = regexp.MustCompile(rendererCommand +
		`remotion\s+(?:render|still|studio|bundle)(?:[\s;&|]|$)`)
	hyperFramesScript = regexp.MustCompile(rendererCommand +
		`hyperframes(?:@[^\s;&|]+)?\s+(?:render|studio|preview)(?:[\s;&|]|$)`)
)

const rendererCommand = `(?:^|[;&|\n])\s*(?:(?:\w+=\S*|npx|bunx|pnpx|cross-env|npm exec|bun x|(?:pnpm|yarn)(?: exec| dlx| run)?|-\S*)\s+)*` +
	`(?:\S*/\.bin/)?`

var hyperFramesConfigs = []string{"hyperframes.json", "hyperframes.config.js", "hyperframes.config.ts", "hyperframes.config.mjs"}

// A page, player or app shell needs UI checks even when it also renders video.
var appDependencies = []string{
	"next", "nuxt", "expo", "vite", "react-native", "react-scripts", "astro", "gatsby", "react-router", "react-router-dom",
	"@remix-run/react", "@angular/core", "@sveltejs/kit", "@tanstack/react-router", "@tanstack/start",
	"electron", "parcel", "webpack", "webpack-dev-server", "@rspack/core", "@remotion/player", "@hyperframes/player",
}

type Package struct {
	Game    bool
	Dir     string
	Scripts map[string]string
}

type stack struct {
	ui           []Package
	compositions map[string]bool // package directories that only supply video
	htmlFilms    map[string]bool // compositions written as HTML pages
	found        map[string]bool
	unread       string // the first manifest that could not be read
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
	return packageScope(view, func(s *stack) map[string]bool { return s.compositions })
}

// HTMLCompositionScope is the subset whose pages are the film's source. An HTML
// page beside a Remotion composition is still a page.
func HTMLCompositionScope(view *repoview.View) func(rel string) bool {
	return packageScope(view, func(s *stack) map[string]bool { return s.htmlFilms })
}

func packageScope(view *repoview.View, dirs func(*stack) map[string]bool) func(rel string) bool {
	var s *stack
	return func(rel string) bool {
		if s == nil {
			s = scanStack(view, view.Paths(), maxInventoryBytes)
		}
		for dir := path.Dir(rel); ; dir = path.Dir(dir) {
			// HyperFrames can also mark a composition without a manifest.
			if dirs(s)[dir] {
				return true
			}
			if _, ok := view.Files[path.Join(dir, "package.json")]; ok {
				return false
			}
			if dir == "." || dir == "/" {
				return false
			}
		}
	}
}

func scanStack(view *repoview.View, paths []string, remaining int) *stack {
	s := &stack{found: make(map[string]bool), compositions: make(map[string]bool), htmlFilms: make(map[string]bool)}
	packages := make(map[string]Package)
	var libraries []string
	page := false
	for _, rel := range paths {
		if !view.Files[rel].Regular() {
			continue
		}
		dir := path.Dir(rel)
		switch {
		case rel == "index.html":
			page = true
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
		case mediaProject(rel):
			s.found["Video/Media"] = true
		case slices.Contains(hyperFramesConfigs, path.Base(rel)) && compmap.StaticComponentInput(path.Join(dir, "package.json")):
			s.found["HyperFrames"] = true
			if !hasFile(view, path.Join(dir, "package.json")) {
				s.compositions[dir], s.htmlFilms[dir] = true, true
			}
		}
		if path.Base(rel) != "package.json" || !compmap.StaticComponentInput(rel) {
			continue
		}
		size := view.Files[rel].Size
		if size > int64(min(remaining, maxPackageBytes)) || remaining <= 0 {
			s.unread = cmp.Or(s.unread, rel)
			continue
		}
		raw, err := view.Read(rel, min(remaining, maxPackageBytes))
		if err != nil {
			s.unread = cmp.Or(s.unread, rel)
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
			s.unread = cmp.Or(s.unread, rel)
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
		remotion := has("@remotion/renderer") || has("remotion") && (has("@remotion/cli") || rendersVideo(p.Scripts, remotionScript) ||
			view.Files[path.Join(dir, "remotion.config.ts")].Regular() || view.Files[path.Join(dir, "remotion.config.js")].Regular())
		if remotion {
			s.found["Remotion"] = true
		}
		hyperFrames := has("hyperframes") || has("@hyperframes/producer") || has("@hyperframes/engine") || rendersVideo(p.Scripts, hyperFramesScript) ||
			slices.ContainsFunc(hyperFramesConfigs, func(name string) bool { return view.Files[path.Join(dir, name)].Regular() })
		if hyperFrames {
			s.found["HyperFrames"] = true
		}
		if !app && !otherEngine && (hyperFrames || remotion && (!three || has("@remotion/three"))) {
			s.compositions[dir], s.htmlFilms[dir] = true, hyperFrames
			continue
		}
		if game ||
			has("next") || has("expo") || has("react-native") || has("react") && has("react-dom") ||
			has("vite") && slices.ContainsFunc([]string{"react", "svelte", "vue", "solid-js"}, has) ||
			strings.TrimSpace(p.Scripts["waypost:ui"]) != "" {
			packages[dir] = Package{Dir: dir, Scripts: p.Scripts, Game: game}
		} else if has("remotion") && !app {
			s.compositions[dir] = true
			libraries = append(libraries, dir)
		}
	}
	if _, exists := packages["."]; page && !exists && !s.htmlFilms["."] {
		packages["."] = Package{Dir: "."}
	}
	if !s.found["Remotion"] {
		// Without its renderer, a composition library may be embedded in an app.
		for _, dir := range libraries {
			delete(s.compositions, dir)
		}
	}
	if s.found["Remotion"] || s.found["HyperFrames"] {
		s.found["Video/Media"] = true
	}
	for _, dir := range sortedKeys(packages) {
		// A page or UI contract outweighs the manifest.
		delete(s.compositions, dir)
		delete(s.htmlFilms, dir)
		s.ui = append(s.ui, packages[dir])
	}
	s.found["UI"] = len(s.ui) > 0
	return s
}

// Editor timelines and episode pages mark a video project. Footage alone doesn't.
func mediaProject(rel string) bool {
	switch strings.ToLower(path.Ext(rel)) {
	case ".otio", ".kdenlive", ".mlt", ".fcpxml":
		return true
	case ".md":
		return strings.HasPrefix(rel, "episodes/")
	}
	return false
}

func rendersVideo(scripts map[string]string, command *regexp.Regexp) bool {
	for _, script := range scripts {
		if command.MatchString(scriptText.ReplaceAllString(script, "_")) {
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

// mediaSkills are generic: a product name says nothing that a repository shows.
var mediaSkills = []string{"ffmpeg", "video-", "audio-"}

func (i *Inventory) checkStack(r *Report, cfg *config.Config, id string) {
	var family string
	switch {
	case id == "frontend-ui" || id == "frontend-design",
		strings.HasPrefix(id, "tailwind") || strings.HasPrefix(id, "react") || strings.HasPrefix(id, "nextjs"):
		family = "UI"
	case strings.HasPrefix(id, "supabase") || strings.HasPrefix(id, "postgres"):
		family = "Postgres or Supabase"
	case strings.HasPrefix(id, "remotion"):
		family = "Remotion"
	case strings.HasPrefix(id, "hyperframes"):
		family = "HyperFrames"
	case slices.ContainsFunc(mediaSkills, func(prefix string) bool { return strings.HasPrefix(id, prefix) }):
		family = "Video/Media"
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
	switch {
	case s.found[family]:
	case s.unread != "":
		// This is advice about fit. It says nothing about the definitions, so it
		// must not stop them from being used.
		if !slices.ContainsFunc(r.Findings, func(f Finding) bool { return f.Code == "stack_unread" }) {
			r.add("stack_unread", s.unread, "", "this manifest could not be read, so skills were not compared with the project's stack", 1, true)
		}
	default:
		r.add("possible_stack_mismatch", key("skill", id), "", "no "+family+" project detected; review skill compatibility", 1, true)
	}
}
