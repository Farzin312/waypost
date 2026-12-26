package archgraph

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/compmap"
)

const MaxSourceFileBytes = 1024 * 1024

const maxSourceFileBytes = MaxSourceFileBytes

var scanSkipDirs = map[string]bool{
	".git":             true,
	".bounds":          true,
	".waypost":         true,
	".agents":          true,
	".claude":          true,
	".next":            true,
	".expo":            true,
	".venv":            true,
	"node_modules":     true,
	"vendor":           true,
	"dist":             true,
	"build":            true,
	"target":           true,
	"coverage":         true,
	"__pycache__":      true,
	"Binaries":         true,
	"Intermediate":     true,
	"Saved":            true,
	"DerivedDataCache": true,
	"ios":              true,
	"android":          true,
}

func isResolutionInput(rel string) bool {
	switch path.Base(rel) {
	case "go.mod", "Cargo.toml", "tsconfig.json", "tsconfig.base.json", "jsconfig.json", "package.json", "pnpm-workspace.yaml":
		return true
	default:
		return false
	}
}

func validRepoPath(rel string) bool {
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, "../") &&
		!filepath.IsAbs(rel) && path.Clean(rel) == rel
}

func skipScanDir(cm *compmap.Map, dir string) bool {
	name := path.Base(dir)
	if name == ".git" {
		return true
	}
	if !scanSkipDirs[name] && !strings.HasPrefix(name, ".") {
		return false
	}
	for _, c := range cm.Components {
		if c.Provenance != compmap.ProvenanceDeclared {
			continue
		}
		if c.Root == "." && len(c.Paths) == 0 || c.Root == dir || strings.HasPrefix(c.Root, dir+"/") || strings.HasPrefix(dir, c.Root+"/") {
			return false
		}
		for _, glob := range c.Paths {
			segments := strings.Split(strings.ReplaceAll(glob, "\\", "/"), "/")
			for i, segment := range segments {
				if segment == name && compmap.MatchGlob(strings.Join(segments[:i+1], "/"), dir) {
					return false
				}
			}
		}
	}
	return true
}

func hasDeclaredScanGlobs(cm *compmap.Map) bool {
	return slices.ContainsFunc(cm.Components, func(c compmap.Component) bool {
		return c.Provenance == compmap.ProvenanceDeclared && len(c.Paths) > 0
	})
}

func declaredScanPath(cm *compmap.Map, rel string) bool {
	for _, c := range cm.Components {
		if c.Provenance == compmap.ProvenanceDeclared && (c.Root == "." && len(c.Paths) == 0 || strings.HasPrefix(rel, c.Root+"/") || compmap.MatchAnyGlob(c.Paths, rel)) {
			return true
		}
	}
	return false
}

func isJSSource(rel string) bool {
	switch strings.ToLower(path.Ext(rel)) {
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".mts", ".cts":
		return true
	}
	return false
}

func IsSupportedSource(rel string) bool { return SourceLanguage(rel) != "" }

// WalkSourceFiles visits regular supported source files without reading their contents.
func WalkSourceFiles(repo string, cm *compmap.Map, ignore []string, visit func(rel, language string)) error {
	root, err := os.OpenRoot(repo)
	if err != nil {
		return err
	}
	defer root.Close()
	return fs.WalkDir(root.FS(), ".", func(rel string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if rel != "." && (skipScanDir(cm, rel) || compmap.MatchAnyGlob(ignore, rel)) {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() || !IsSupportedSource(rel) || compmap.MatchAnyGlob(ignore, rel) {
			return nil
		}
		visit(rel, SourceLanguage(rel))
		return nil
	})
}

// SourceLanguage returns the language used by the static source scanner.
func SourceLanguage(rel string) string {
	switch strings.ToLower(path.Ext(rel)) {
	case ".ts", ".tsx", ".mts", ".cts":
		return "typescript"
	case ".go":
		return "go"
	case ".py":
		return "python"
	case ".rs":
		return "rust"
	default:
		if isJSSource(rel) {
			return "javascript"
		}
		return ""
	}
}

func isOversizedFileError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "exceeds ")
}
