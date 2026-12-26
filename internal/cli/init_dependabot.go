package cli

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/repoview"
	"gopkg.in/yaml.v3"
)

const (
	starterWorkflowPath   = ".github/workflows/waypost.yml"
	starterDependabotPath = ".github/dependabot.yml"
	checkoutAction        = "actions/checkout@11bd71901bbe5b1630ceea73d27597364c9af683"
	goAction              = "actions/setup-go@40f1582b2485089dde7abd97c1529aa768e1baff"
	nodeAction            = "actions/setup-node@49933ea5288caeca8642d1e84afbd3f7d6820020"
	pythonAction          = "actions/setup-python@a309ff8b426b58ec0e2a45f0f869d46889d02405"
	bunAction             = "oven-sh/setup-bun@0c5077e51419868618aeaa5fe8019c62421857d6"
	uvAction              = "astral-sh/setup-uv@36300bab3f61b84e19f32b6bd26b7897f3c7e951"
)

func shouldWriteDependabot(repo string, force bool) (bool, error) {
	if force {
		return true, nil
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		return false, err
	}
	defer root.Close()
	for _, rel := range []string{starterDependabotPath, ".github/dependabot.yaml", "renovate.json", ".github/renovate.json"} {
		if _, err := root.Lstat(filepath.FromSlash(rel)); err == nil {
			return false, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	return true, nil
}

func starterDependabot(view *repoview.View) ([]byte, error) {
	type group struct {
		Patterns    []string `yaml:",flow"`
		UpdateTypes []string `yaml:"update-types,flow"`
	}
	type update struct {
		Ecosystem string `yaml:"package-ecosystem"`
		Directory string
		Schedule  map[string]string `yaml:",flow"`
		Groups    map[string]group
	}
	cfg := struct {
		Version int
		Updates []update
	}{Version: 2}
	dirs := map[string]map[string]bool{"github-actions": {".": true}}
	var nodeDirs []string
	for _, rel := range view.Paths() {
		if !view.Files[rel].Regular() {
			continue
		}
		dir, name := path.Dir(rel), path.Base(rel)
		if name == "requirements.txt" {
			// Apply the same manifest-directory filter to nested requirements files.
			rel = path.Join(dir, "pyproject.toml")
		}
		if !compmap.StaticComponentInput(rel) {
			continue
		}
		ecosystem := ""
		switch name {
		case "go.mod":
			ecosystem = "gomod"
		case "package.json":
			nodeDirs = append(nodeDirs, dir)
			continue
		case "requirements.txt", "pyproject.toml":
			ecosystem = "pip"
		case "Cargo.toml":
			ecosystem = "cargo"
		default:
			continue
		}
		if dirs[ecosystem] == nil {
			dirs[ecosystem] = make(map[string]bool)
		}
		dirs[ecosystem][dir] = true
	}
	dirs["npm"] = dependabotNodeRoots(view, nodeDirs)
	for _, ecosystem := range slices.Sorted(maps.Keys(dirs)) {
		for _, dir := range slices.Sorted(maps.Keys(dirs[ecosystem])) {
			cfg.Updates = append(cfg.Updates, update{
				Ecosystem: ecosystem, Directory: path.Join("/", dir),
				Schedule: map[string]string{"interval": "weekly"},
				Groups: map[string]group{
					"minor-and-patch": {Patterns: []string{"*"}, UpdateTypes: []string{"minor", "patch"}},
				},
			})
		}
	}
	return yaml.Marshal(cfg)
}

func dependabotNodeRoots(view *repoview.View, dirs []string) map[string]bool {
	workspaces := make(map[string][]string)
	roots := make(map[string]bool)
	for _, dir := range dirs {
		if patterns := nodeWorkspacePatterns(view, dir); len(patterns) != 0 {
			workspaces[dir] = patterns
		}
	}
	for _, dir := range dirs {
		// A workspace root and a standalone package with its own lock both need entries.
		if workspaces[dir] != nil || hasNodeLock(view, dir) || !isNodeWorkspaceMember(dir, workspaces) {
			roots[dir] = true
		}
	}
	return roots
}

func nodeWorkspacePatterns(view *repoview.View, dir string) []string {
	var pnpm struct{ Packages []string }
	if raw, err := view.Read(path.Join(dir, "pnpm-workspace.yaml"), compmap.MaxStaticDiscoveryBytes); err == nil && yaml.Unmarshal(raw, &pnpm) == nil {
		if pnpm.Packages == nil {
			return []string{"**"}
		}
		return pnpm.Packages
	}
	var pkg struct{ Workspaces json.RawMessage }
	if raw, err := view.Read(path.Join(dir, "package.json"), compmap.MaxStaticDiscoveryBytes); err == nil && json.Unmarshal(raw, &pkg) == nil {
		var patterns []string
		if json.Unmarshal(pkg.Workspaces, &patterns) == nil {
			return patterns
		}
		var yarn struct{ Packages []string }
		if json.Unmarshal(pkg.Workspaces, &yarn) == nil {
			return yarn.Packages
		}
	}
	return nil
}

func isNodeWorkspaceMember(dir string, workspaces map[string][]string) bool {
	for parent := path.Dir(dir); dir != "."; parent = path.Dir(parent) {
		rel := dir
		if parent != "." {
			rel = strings.TrimPrefix(dir, parent+"/")
		}
		member := false
		for _, pattern := range workspaces[parent] {
			include := !strings.HasPrefix(pattern, "!")
			if compmap.MatchGlob(strings.TrimSuffix(strings.TrimPrefix(pattern, "!"), "/"), rel) {
				member = include
			}
		}
		if member {
			return true
		}
		if parent == "." {
			break
		}
	}
	return false
}
