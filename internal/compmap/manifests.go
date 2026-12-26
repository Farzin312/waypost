package compmap

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/repoview"
)

type inferredItem struct {
	comp      Component
	nodePkg   string
	nodeDeps  []string
	localDeps []string // relative repo root dirs (from go.mod replace or Cargo.toml path)
}

// inferManifests walks absRepo safely (read-only, max depth 4) and extracts
// manifest-level components without executing any repository code.
// StaticComponentInput identifies files used to infer component ownership and dependencies.
func StaticComponentInput(rel string) bool {
	switch rel {
	case ".bounds/root.yaml", "tsconfig.json", "requirements.txt":
		return true
	}
	dir, name := filepath.ToSlash(filepath.Dir(rel)), filepath.Base(rel)
	if dir == ".bounds/manifests" {
		return strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml")
	}
	if (dir == "tools" || dir == "scripts") && strings.HasSuffix(name, ".py") {
		return true // presence only
	}
	if dir != "." {
		parts := strings.Split(dir, "/")
		if len(parts) > 4 {
			return false
		}
		for _, part := range parts {
			if skipDirs[part] || strings.HasPrefix(part, ".") {
				return false
			}
		}
	}
	switch name {
	case "go.mod", "package.json", "Cargo.toml", "pyproject.toml":
		return true
	}
	return strings.HasSuffix(name, ".uproject")
}

// PinTouched checks declared and discovered artifact inputs for a pin.
func (m *Map) PinTouched(pin config.CrossRepoPin, path string) bool {
	return slices.Contains(m.PinInputs[pin.ID], path) || PinTouches(pin, path)
}

// PinTouches reports direct artifact/source edits, separately from consumer impact.
func PinTouches(pin config.CrossRepoPin, rel string) bool {
	return (pin.Source != nil && (pin.Source.Manifest == rel ||
		filepath.ToSlash(filepath.Join(filepath.Dir(pin.Source.Manifest), "package-lock.json")) == rel)) ||
		pin.Artifact == rel || MatchAnyGlob(pin.Paths, rel)
}

func inferManifests(absRepo string, allowedFiles map[string]bool, view *repoview.View, read func(string, int) ([]byte, error), discoveryErrors *[]DiscoveryError) ([]Component, []string, error) {
	var items []inferredItem
	var gaps []string
	rootsWithManifest := make(map[string]bool)
	var paths []string
	if allowedFiles != nil {
		paths = mapKeysSorted(allowedFiles)
	} else {
		err := filepath.WalkDir(absRepo, func(full string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(absRepo, full)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if rel != "." && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".") || strings.Count(rel, "/") >= 4) {
					return filepath.SkipDir
				}
				return nil
			}
			paths = append(paths, rel)
			return nil
		})
		if err != nil {
			return nil, nil, err
		}
	}
	tree := make(map[string]bool, len(paths))
	commands := make(map[string][]string)
	python := make(map[string]int)
	for _, rel := range paths {
		tree[rel] = true
		dir := filepath.ToSlash(filepath.Dir(rel))
		if (dir == "tools" || dir == "scripts") && strings.HasSuffix(rel, ".py") {
			python[dir]++
		}
		if parent := filepath.ToSlash(filepath.Dir(dir)); filepath.Base(parent) == "cmd" && !slices.Contains(commands[filepath.ToSlash(filepath.Dir(parent))], dir) {
			commands[filepath.ToSlash(filepath.Dir(parent))] = append(commands[filepath.ToSlash(filepath.Dir(parent))], dir)
		}
	}
	for _, rel := range paths {
		if !StaticComponentInput(rel) {
			continue
		}
		dirRel := normalizeRoot(filepath.ToSlash(filepath.Dir(rel)))
		base := filepath.Base(rel)
		if !slices.Contains([]string{"go.mod", "package.json", "Cargo.toml", "pyproject.toml"}, base) && !strings.HasSuffix(base, ".uproject") {
			continue
		}
		raw, err := read(rel, MaxStaticDiscoveryBytes)
		if err != nil {
			*discoveryErrors = append(*discoveryErrors, DiscoveryError{rel, err})
			continue
		}
		if base == "package.json" && !json.Valid(raw) {
			*discoveryErrors = append(*discoveryErrors, DiscoveryError{rel, errors.New("malformed JSON")})
			continue
		}
		var item inferredItem
		switch {
		case base == "go.mod":
			item.comp, item.localDeps = parseGoMod(raw, absRepo, dirRel, rel, commands[dirRel])
		case base == "package.json":
			item.comp, item.nodePkg, item.nodeDeps = parsePackageJSON(raw, dirRel, rel, tree[joinRel(dirRel, "tsconfig.json")], view)
		case base == "Cargo.toml":
			item.comp, item.localDeps = parseCargoToml(raw, dirRel, rel)
		case base == "pyproject.toml":
			item.comp = parsePyprojectToml(raw, dirRel, rel)
		default:
			var gap string
			var err error
			item.comp, gap, err = parseUProject(raw, dirRel, rel)
			if err != nil {
				*discoveryErrors = append(*discoveryErrors, DiscoveryError{rel, err})
				continue
			}
			gaps = append(gaps, gap)
		}
		items = append(items, item)
		rootsWithManifest[dirRel] = true
	}
	for _, dir := range []string{"tools", "scripts"} {
		if count := python[dir]; count > 0 && !rootsWithManifest[dir] {
			items = append(items, inferredItem{comp: Component{
				ID: dir + "-python", Root: dir, Kind: "python-tooling", Language: "python",
				Description: fmt.Sprintf("Python scripts/validators in %s/ (%d top-level .py files)", dir, count),
				Paths:       []string{dir + "/**"}, Provenance: ProvenanceInferred,
			}})
		}
	}

	// Assign final deduplicated IDs BEFORE wiring intra-repo dependencies.
	type rootLangKey struct {
		root string
		lang string
	}
	usedIDs := make(map[string]bool, len(items))
	pkgNameToID := make(map[string]string)
	rootLangToID := make(map[rootLangKey]string)
	for i := range items {
		id := items[i].comp.ID
		if usedIDs[id] {
			cand := fmt.Sprintf("%s-%s", id, items[i].comp.Language)
			if usedIDs[cand] {
				for n := 2; ; n++ {
					alt := fmt.Sprintf("%s-%d", cand, n)
					if !usedIDs[alt] {
						cand = alt
						break
					}
				}
			}
			id = cand
			items[i].comp.ID = id
		}
		usedIDs[id] = true
		if items[i].nodePkg != "" {
			pkgNameToID[items[i].nodePkg] = id
		}
		rlk := rootLangKey{root: normalizeRoot(items[i].comp.Root), lang: items[i].comp.Language}
		if _, exists := rootLangToID[rlk]; !exists {
			rootLangToID[rlk] = id
		}
	}

	comps := make([]Component, 0, len(items))
	for i := range items {
		if len(items[i].nodeDeps) > 0 {
			for _, depName := range items[i].nodeDeps {
				if targetID, exists := pkgNameToID[depName]; exists && targetID != items[i].comp.ID {
					items[i].comp.DependsOn = append(items[i].comp.DependsOn, targetID)
				}
			}
		}
		if len(items[i].localDeps) > 0 {
			for _, depRoot := range items[i].localDeps {
				rlk := rootLangKey{root: normalizeRoot(depRoot), lang: items[i].comp.Language}
				if targetID, exists := rootLangToID[rlk]; exists && targetID != items[i].comp.ID {
					items[i].comp.DependsOn = append(items[i].comp.DependsOn, targetID)
				}
			}
		}
		items[i].comp.DependsOn = uniqueSorted(items[i].comp.DependsOn)
		comps = append(comps, items[i].comp)
	}

	return comps, gaps, nil
}

func normalizeRoot(r string) string {
	r = strings.TrimSpace(filepath.ToSlash(r))
	if r == "" || r == "./" || r == "." {
		return "."
	}
	return strings.Trim(r, "/")
}

func defaultPathsForRoot(root string) []string {
	if root == "." {
		return []string{"**"}
	}
	return []string{root + "/**"}
}

func joinRel(root, sub string) string {
	sub = strings.TrimPrefix(filepath.ToSlash(sub), "./")
	if root == "." {
		return sub
	}
	return root + "/" + sub
}

func slugFromRootOrName(root, name, fallback string) string {
	cand := name
	if cand == "" && root != "." {
		cand = root
	}
	if cand == "" {
		cand = fallback
	}
	cand = strings.ToLower(cand)
	cand = strings.TrimPrefix(cand, "@")
	var b strings.Builder
	prevDash := false
	for _, r := range cand {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	res := strings.Trim(b.String(), "-")
	if res == "" {
		return fallback
	}
	return res
}
