package compmap

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Farzin312/waypost/internal/repoview"
)

func parseGoMod(raw []byte, repoRoot, dirRel, rel string, entrypoints []string) (Component, []string) {
	modName := ""
	var localDeps []string
	if raw != nil {
		sc := bufio.NewScanner(strings.NewReader(string(raw)))
		inReplace := false
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if idx := strings.Index(line, "//"); idx >= 0 {
				line = strings.TrimSpace(line[:idx])
			}
			if line == "" {
				continue
			}
			if strings.HasPrefix(line, "module ") {
				modName = strings.TrimSpace(strings.TrimPrefix(line, "module "))
			} else if strings.HasPrefix(line, "replace (") {
				inReplace = true
			} else if inReplace && line == ")" {
				inReplace = false
			} else if inReplace || strings.HasPrefix(line, "replace ") {
				spec := strings.TrimPrefix(line, "replace ")
				if parts := strings.Split(spec, "=>"); len(parts) == 2 {
					rhs := strings.TrimSpace(parts[1])
					fields := strings.Fields(rhs)
					if len(fields) >= 1 {
						target := strings.Trim(fields[0], `"`)
						if strings.HasPrefix(target, "./") || strings.HasPrefix(target, "../") {
							joined := filepath.ToSlash(filepath.Clean(filepath.Join(dirRel, target)))
							if !strings.HasPrefix(joined, "../") && joined != ".." {
								localDeps = append(localDeps, joined)
							}
						} else if filepath.IsAbs(target) {
							if relTarget, err := filepath.Rel(repoRoot, target); err == nil {
								relSlash := filepath.ToSlash(filepath.Clean(relTarget))
								if !strings.HasPrefix(relSlash, "../") && relSlash != ".." {
									localDeps = append(localDeps, relSlash)
								}
							}
						}
					}
				}
			}
		}
	}
	id := slugFromRootOrName(dirRel, filepath.Base(modName), "go-module")

	return Component{
		ID:           id,
		Root:         dirRel,
		Kind:         "go-module",
		Language:     "go",
		Description:  modName,
		Entrypoints:  entrypoints,
		Paths:        defaultPathsForRoot(dirRel),
		ManifestFile: rel,
		Provenance:   ProvenanceInferred,
	}, localDeps
}

func parsePackageJSON(raw []byte, dirRel, rel string, tsconfig bool, view *repoview.View) (Component, string, []string) {
	type pkgJSON struct {
		Name            string            `json:"name"`
		Main            string            `json:"main"`
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	var pj pkgJSON
	if view == nil || !view.CachedParse(rel, "package.json", &pj) {
		if json.Unmarshal(raw, &pj) == nil && view != nil {
			view.CacheParse(rel, "package.json", pj)
		}
	}
	id := slugFromRootOrName(dirRel, pj.Name, "node-package")
	var eps []string
	if pj.Main != "" {
		eps = append(eps, joinRel(dirRel, pj.Main))
	}
	lang := "javascript"
	if tsconfig {
		lang = "typescript"
	} else if _, ok := pj.DevDependencies["typescript"]; ok {
		lang = "typescript"
	}
	var allDeps []string
	for k := range pj.Dependencies {
		allDeps = append(allDeps, k)
	}
	for k := range pj.DevDependencies {
		allDeps = append(allDeps, k)
	}
	return Component{
		ID:           id,
		Root:         dirRel,
		Kind:         "package",
		Language:     lang,
		Description:  pj.Name,
		Entrypoints:  eps,
		Paths:        defaultPathsForRoot(dirRel),
		ManifestFile: rel,
		Provenance:   ProvenanceInferred,
	}, pj.Name, allDeps
}

var cargoPathDepRE = regexp.MustCompile(`\bpath\s*=\s*(?:"([^"]+)"|'([^']+)')`)

func isCargoDepSection(section string) bool {
	s := strings.TrimSpace(section)
	if s == "dependencies" || s == "dev-dependencies" || s == "build-dependencies" || s == "workspace.dependencies" {
		return true
	}
	return strings.HasSuffix(s, ".dependencies") || strings.HasSuffix(s, ".dev-dependencies") || strings.HasSuffix(s, ".build-dependencies") ||
		strings.HasPrefix(s, "dependencies.") || strings.HasPrefix(s, "dev-dependencies.") || strings.HasPrefix(s, "build-dependencies.")
}

func parseCargoToml(raw []byte, dirRel, rel string) (Component, []string) {
	name := extractTomlName(raw)
	var localDeps []string
	if raw != nil {
		sc := bufio.NewScanner(strings.NewReader(string(raw)))
		inDepSection := false
		for sc.Scan() {
			line := sc.Text()
			if idx := strings.IndexByte(line, '#'); idx >= 0 {
				line = line[:idx]
			}
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				continue
			}
			if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
				sec := strings.Trim(trimmed, "[]")
				inDepSection = isCargoDepSection(sec)
				continue
			}
			if !inDepSection {
				continue
			}
			for _, m := range cargoPathDepRE.FindAllStringSubmatch(trimmed, -1) {
				depPath := m[1]
				if depPath == "" {
					depPath = m[2]
				}
				if depPath != "" {
					joined := filepath.ToSlash(filepath.Clean(filepath.Join(dirRel, depPath)))
					if !strings.HasPrefix(joined, "../") && joined != ".." {
						localDeps = append(localDeps, joined)
					}
				}
			}
		}
	}
	return Component{
		ID:           slugFromRootOrName(dirRel, name, "rust-crate"),
		Root:         dirRel,
		Kind:         "crate",
		Language:     "rust",
		Description:  name,
		Paths:        defaultPathsForRoot(dirRel),
		ManifestFile: rel,
		Provenance:   ProvenanceInferred,
	}, localDeps
}

func parsePyprojectToml(raw []byte, dirRel, rel string) Component {
	name := extractTomlName(raw)
	return Component{
		ID:           slugFromRootOrName(dirRel, name, "python-package"),
		Root:         dirRel,
		Kind:         "python-package",
		Language:     "python",
		Description:  name,
		Paths:        defaultPathsForRoot(dirRel),
		ManifestFile: rel,
		Provenance:   ProvenanceInferred,
	}
}

func parseUProject(raw []byte, dirRel, rel string) (Component, string, error) {
	type uModule struct {
		Name string `json:"Name"`
		Type string `json:"Type"`
	}
	type uProj struct {
		EngineAssociation string    `json:"EngineAssociation"`
		Modules           []uModule `json:"Modules"`
	}
	var up *uProj
	if err := json.Unmarshal(raw, &up); err != nil {
		return Component{}, "", err
	}
	if up == nil {
		return Component{}, "", errors.New("expected an Unreal project object")
	}
	baseName := strings.TrimSuffix(filepath.Base(rel), ".uproject")
	var eps []string
	for _, m := range up.Modules {
		if m.Name != "" {
			eps = append(eps, joinRel(dirRel, "Source/"+m.Name))
		}
	}
	gap := fmt.Sprintf("Unreal project %s (%s): static inference reads .uproject metadata only; C++ Build.cs graphs, Blueprints, shaders, and binary assets require declared checks or engine tools", rel, up.EngineAssociation)
	return Component{
		ID:           slugFromRootOrName(dirRel, baseName, "unreal-project"),
		Root:         dirRel,
		Kind:         "unreal-project",
		Language:     "cpp",
		Description:  fmt.Sprintf("Unreal Engine %s project (%s)", up.EngineAssociation, baseName),
		Entrypoints:  eps,
		Paths:        defaultPathsForRoot(dirRel),
		ManifestFile: rel,
		Provenance:   ProvenanceInferred,
	}, gap, nil
}

func extractTomlName(raw []byte) string {
	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "name") && strings.Contains(line, "=") {
			parts := strings.SplitN(line, "=", 2)
			val := strings.TrimSpace(parts[1])
			val = strings.Trim(val, `"'`)
			if val != "" {
				return val
			}
		}
	}
	return ""
}
