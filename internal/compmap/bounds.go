package compmap

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Farzin312/waypost/internal/repopath"
	"gopkg.in/yaml.v3"
)

type BoundsInterface struct {
	Name string `yaml:"name"`
	Kind string `yaml:"kind"`
	Path string `yaml:"path"`
	File string `yaml:"file"`
}

func (i *BoundsInterface) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		return node.Decode(&i.Name)
	}
	type mapping BoundsInterface
	return node.Decode((*mapping)(i))
}

type boundsConsume struct {
	Subsystem string `yaml:"subsystem"`
}

func (c *boundsConsume) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		return node.Decode(&c.Subsystem)
	}
	type mapping boundsConsume
	return node.Decode((*mapping)(c))
}

type boundsManifestYAML struct {
	Name        string            `yaml:"name"`
	Role        string            `yaml:"role"`
	Description string            `yaml:"description"`
	Paths       []string          `yaml:"paths"`
	Files       []string          `yaml:"files"`
	Consumes    []boundsConsume   `yaml:"consumes"`
	Exposes     []BoundsInterface `yaml:"exposes"`
}

type BoundsSubsystem struct {
	Component Component
	Exposes   []BoundsInterface
}

type BoundsProject struct {
	Enforce    string
	Subsystems []BoundsSubsystem
	Warnings   []string
	Errors     []DiscoveryError
}

// LoadBoundsProject reads legacy manifests and retains their interface metadata for migration.
func LoadBoundsProject(absRepo string, allowedFiles map[string]bool) (*BoundsProject, error) {
	return loadBoundsProject(absRepo, allowedFiles, ReadBoundedRegularFile)
}

func LoadBoundsProjectForMigration(absRepo string) (*BoundsProject, error) {
	if _, err := ReadBoundedRegularFile(absRepo, filepath.Join(absRepo, ".bounds/root.yaml"), MaxStaticDiscoveryBytes); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return loadBoundsProject(absRepo, nil, ReadSameRepoRegularFile)
}

func loadBoundsProject(absRepo string, allowedFiles map[string]bool, readManifest func(string, string, int) ([]byte, error)) (*BoundsProject, error) {
	result := &BoundsProject{}
	var root struct {
		Enforce    string   `yaml:"enforce"`
		Subsystems []string `yaml:"subsystems"`
	}
	const rootFile = ".bounds/root.yaml"
	if allowedFiles == nil || allowedFiles[rootFile] {
		raw, err := readManifest(absRepo, filepath.Join(absRepo, rootFile), MaxStaticDiscoveryBytes)
		switch {
		case err == nil:
			if err := readBoundsYAML(raw, &root); err != nil {
				return nil, DiscoveryError{rootFile, err}
			}
		case !errors.Is(err, os.ErrNotExist):
			return nil, DiscoveryError{rootFile, err}
		}
	}
	result.Enforce = root.Enforce
	allowedSubsystems := make(map[string]bool, len(root.Subsystems))
	for _, id := range root.Subsystems {
		allowedSubsystems[id] = true
	}

	manifestsDir := filepath.Join(absRepo, ".bounds", "manifests")
	var entries []string
	if allowedFiles != nil {
		for rel := range allowedFiles {
			if path.Dir(rel) == ".bounds/manifests" {
				entries = append(entries, path.Base(rel))
			}
		}
		sort.Strings(entries)
	} else {
		if err := insideRepo(absRepo, manifestsDir); err != nil {
			return nil, err
		}
		files, err := os.ReadDir(manifestsDir)
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			entries = append(entries, file.Name())
		}
	}
	knownDirs := make(map[string]bool)
	for f := range allowedFiles {
		for dir := filepath.Dir(f); dir != "." && !knownDirs[dir]; dir = filepath.Dir(dir) {
			knownDirs[dir] = true
		}
	}
	loaded := make(map[string]bool)
	for _, e := range entries {
		ext := filepath.Ext(e)
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		stem := strings.TrimSuffix(e, ext)
		if len(allowedSubsystems) > 0 && !allowedSubsystems[stem] {
			continue
		}
		rel := ".bounds/manifests/" + e
		if allowedFiles != nil && !allowedFiles[rel] {
			continue
		}
		raw, err := readManifest(absRepo, filepath.Join(manifestsDir, e), MaxStaticDiscoveryBytes)
		if err != nil {
			result.Errors = append(result.Errors, DiscoveryError{rel, err})
			continue
		}
		var bm boundsManifestYAML
		if err := readBoundsYAML(raw, &bm); err != nil {
			result.Errors = append(result.Errors, DiscoveryError{rel, err})
			continue
		}
		id := nonEmptyStr(bm.Name, stem)
		if len(allowedSubsystems) > 0 {
			id = stem
		}
		if loaded[id] {
			result.Warnings = append(result.Warnings, fmt.Sprintf("%s duplicates subsystem %q", rel, id))
			continue
		}
		loaded[id] = true
		var globs []string
		root := "."
		paths := append(bm.Paths, bm.Files...)
		for _, p := range paths {
			clean := strings.Trim(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(p)), "./"), "/")
			if clean == "" || clean == "." {
				continue
			}
			if err := repopath.ValidateGlob(clean); err != nil {
				result.Warnings = append(result.Warnings, fmt.Sprintf("%s: %v", rel, err))
				continue
			}
			prefix := clean
			switch idx := strings.IndexAny(clean, "*?["); {
			case idx >= 0:
				prefix = strings.TrimSuffix(clean[:idx], "/")
				if idx == 0 || clean[idx-1] != '/' {
					prefix = filepath.ToSlash(filepath.Dir(prefix))
				}
				globs = append(globs, clean)
			default:
				isDir, isFile := knownDirs[filepath.FromSlash(clean)], allowedFiles[clean]
				if allowedFiles == nil {
					if info, err := os.Stat(filepath.Join(absRepo, clean)); err == nil {
						isDir, isFile = info.IsDir(), !info.IsDir()
					}
				}
				if isFile || (!isDir && filepath.Ext(clean) != "" && !strings.HasSuffix(p, "/")) {
					prefix = filepath.ToSlash(filepath.Dir(clean))
					globs = append(globs, clean)
				} else {
					globs = append(globs, clean+"/**")
				}
			}
			if root == "." {
				root = normalizeRoot(prefix)
			}
		}
		if len(globs) == 0 {
			globs = defaultPathsForRoot(root)
		}

		var deps []string
		for _, c := range bm.Consumes {
			deps = append(deps, c.Subsystem)
		}
		desc := strings.TrimSpace(bm.Description)
		if strings.HasPrefix(strings.ToUpper(desc), "TODO") {
			desc = ""
		}
		result.Subsystems = append(result.Subsystems, BoundsSubsystem{
			Component: Component{
				ID:           id,
				Root:         root,
				Kind:         nonEmptyStr(bm.Role, "subsystem"),
				Language:     inferBoundsLanguage(absRepo, paths),
				Description:  desc,
				DependsOn:    uniqueSorted(deps),
				Paths:        uniqueSorted(globs),
				ManifestFile: rel,
				Provenance:   ProvenanceToolObserved,
			},
			Exposes: bm.Exposes,
		})
	}
	for _, id := range root.Subsystems {
		if !loaded[id] {
			result.Warnings = append(result.Warnings, fmt.Sprintf("listed subsystem %q could not be loaded", id))
		}
	}
	return result, nil
}

func inferBoundsLanguage(absRepo string, paths []string) string {
	for _, p := range paths {
		lp := strings.ToLower(p)
		switch {
		case strings.Contains(lp, ".ts") || strings.Contains(lp, ".tsx"):
			return "typescript"
		case strings.Contains(lp, ".py"):
			return "python"
		case strings.Contains(lp, ".go"):
			return "go"
		case strings.Contains(lp, ".rs"):
			return "rust"
		}
	}
	switch {
	case fileExists(filepath.Join(absRepo, "tsconfig.json")):
		return "typescript"
	case fileExists(filepath.Join(absRepo, "pyproject.toml")) || fileExists(filepath.Join(absRepo, "requirements.txt")):
		return "python"
	case fileExists(filepath.Join(absRepo, "go.mod")):
		return "go"
	case fileExists(filepath.Join(absRepo, "Cargo.toml")):
		return "rust"
	case fileExists(filepath.Join(absRepo, "package.json")):
		return "javascript"
	default:
		return ""
	}
}

func readBoundsYAML(raw []byte, out any) error {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(out); err != nil {
		return err
	}
	if dec.Decode(new(yaml.Node)) != io.EOF {
		return errors.New("expected one YAML document")
	}
	return nil
}
