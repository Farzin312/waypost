package archgraph

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/repoview"
)

// RawImport represents one statically resolved intra-repository import.
type RawImport struct {
	File             string `json:"file"`
	Line             int    `json:"line"`
	Specifier        string `json:"specifier"`
	TargetFile       string `json:"target_file"`
	TargetPackageDir string `json:"target_package_dir,omitempty"` // Go imports address the package.'
}

type parsedRef struct {
	line int
	spec string
}

type scanResult struct {
	files      map[string]bool
	unparsed   map[string]string // source files in a language the graph cannot read
	goPackages map[string][]string
	imports    []RawImport
	errors     []string
}

// AnalyzeOptions optionally restricts scanning to a repository-relative file inventory.
// A nil allowlist scans the live tree.
type AnalyzeOptions struct {
	// ResolutionView supplies the trusted alias and module definitions for an
	// independent scan of the same source view.
	ResolutionView      *repoview.View
	View                *repoview.View
	AllowedFiles        map[string]bool
	SkipNonRegularFiles bool                                        // Inference only needs materialized regular inputs.
	AllowMissingFiles   bool                                        // Local inventories can include files deleted from the worktree.
	BaselineReader      func(relPath string) (*BaselineFile, error) // Defaults to reading the worktree.
}

func scanRepoImports(repo string, cm *compmap.Map, ignore []string, opts AnalyzeOptions) (scanResult, error) {
	if opts.View != nil {
		opts.AllowedFiles = opts.View.Inventory()
	}
	resolved, err := filepath.EvalSymlinks(repo)
	if err != nil {
		return scanResult{}, err
	}
	repo = resolved
	info, err := os.Stat(repo)
	if err != nil {
		return scanResult{}, err
	}
	if !info.IsDir() {
		return scanResult{}, fmt.Errorf("scan root %q is not a directory", repo)
	}

	result := scanResult{files: make(map[string]bool), unparsed: make(map[string]string), goPackages: make(map[string][]string)}
	refsByFile := make(map[string][]parsedRef)
	var goModules []goModuleInfo
	rustCrates := make(map[string]string)
	tsFiles := make(map[string]string)
	var nodeManifests []string
	addError := func(rel string, err error) {
		result.errors = append(result.errors, fmt.Sprintf("%s: %v", rel, err))
	}

	ignoreGlobs := compmap.CompileGlobs(ignore)
	read := func(rel string, limit int) ([]byte, error) {
		if opts.View != nil {
			return opts.View.Read(rel, limit)
		}
		return compmap.ReadBoundedRegularFile(repo, filepath.Join(repo, rel), limit)
	}
	resolutionRead, resolutionFiles := read, opts.AllowedFiles
	if opts.ResolutionView != nil {
		resolutionRead, resolutionFiles = opts.ResolutionView.Read, opts.ResolutionView.Inventory()
	}
	scanFile := func(rel string) {
		if compmap.MatchCompiled(ignoreGlobs, rel) {
			return
		}
		dir, base := path.Dir(rel), path.Base(rel)
		metadata := isResolutionInput(rel)
		if metadata && opts.ResolutionView != nil {
			return
		}
		if opts.SkipNonRegularFiles {
			if opts.View != nil {
				if !opts.View.Files[rel].Regular() {
					return
				}
			} else if info, err := os.Lstat(filepath.Join(repo, rel)); err == nil && !info.Mode().IsRegular() {
				return
			}
		}

		switch base {
		case "tsconfig.json", "tsconfig.base.json", "jsconfig.json":
			if opts.AllowMissingFiles && opts.View == nil {
				if _, err := os.Lstat(filepath.Join(repo, rel)); errors.Is(err, os.ErrNotExist) {
					return
				}
			}
			current := tsFiles[dir]
			if current == "" || tsConfigPriority(base) < tsConfigPriority(path.Base(current)) {
				tsFiles[dir] = rel
			}
			return
		}
		if base == "package.json" || base == "pnpm-workspace.yaml" {
			nodeManifests = append(nodeManifests, rel)
			return
		}
		if language := UnparsedLanguage(rel); language != "" && opts.regular(repo, rel) {
			result.unparsed[rel] = language
		}
		if !IsSupportedSource(rel) && base != "go.mod" && base != "Cargo.toml" {
			return
		}
		ext := strings.ToLower(path.Ext(rel))
		var refs []parsedRef
		var name string
		isManifest := base == "go.mod" || base == "Cargo.toml"
		cached := false
		if opts.View != nil {
			if isManifest {
				cached = opts.View.CachedParse(rel, base, &name)
			} else {
				cached = opts.View.CachedParse(rel, ext, &refs)
			}
		}
		if !cached {
			src, err := read(rel, maxSourceFileBytes)
			if err != nil {
				if !isManifest && isOversizedFileError(err) && cm != nil && len(cm.Components) > 0 && primaryOwnerOf(cm, rel) == "" {
					return
				}
				if !opts.AllowMissingFiles || !errors.Is(err, os.ErrNotExist) {
					addError(rel, err)
				}
				return
			}
			switch {
			case base == "go.mod":
				name = goModulePath(src)
			case base == "Cargo.toml":
				name = rustCrateName(src)
			case ext == ".go":
				refs = extractGoImports(rel, src)
			case ext == ".py":
				refs = extractPythonImports(src)
			case ext == ".rs":
				refs = extractRustImports(src)
			default:
				refs = extractTSImports(src)
			}
			if opts.View != nil {
				if isManifest {
					opts.View.CacheParse(rel, base, name)
				} else {
					opts.View.CacheParse(rel, ext, refs)
				}
			}
		}

		switch base {
		case "go.mod":
			if mod := name; mod != "" {
				goModules = append(goModules, goModuleInfo{dirRel: dir, modulePath: mod})
			}
			return
		case "Cargo.toml":
			if name != "" {
				if _, exists := rustCrates[name]; !exists {
					rustCrates[name] = path.Join(dir, "src")
				}
			}
			return
		}
		result.files[rel] = true
		if ext == ".go" {
			result.goPackages[dir] = append(result.goPackages[dir], rel)
		}
		refsByFile[rel] = refs
	}

	if opts.AllowedFiles != nil {
		skipped := make(map[string]bool)
		for _, rel := range mapKeysSorted(opts.AllowedFiles) {
			if !opts.AllowedFiles[rel] {
				continue
			}
			if !validRepoPath(rel) {
				addError(rel, errors.New("invalid repository-relative path"))
				continue
			}
			if opts.View == nil || opts.View.Kind != "commit" {
				skip := false
				for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
					value, cached := skipped[dir]
					if !cached {
						value = skipScanDir(cm, dir)
						skipped[dir] = value
					}
					if value {
						skip = true
						break
					}
				}
				if skip && !declaredScanPath(cm, rel) {
					continue
				}
			}
			scanFile(rel)
		}
	} else {
		err = filepath.WalkDir(repo, func(full string, d fs.DirEntry, walkErr error) error {
			rel, err := filepath.Rel(repo, full)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if walkErr != nil {
				if rel == "." {
					return walkErr
				}
				addError(rel, walkErr)
				return nil
			}
			if d.IsDir() {
				if rel != "." && (path.Base(rel) == ".git" || skipScanDir(cm, rel) && !hasDeclaredScanGlobs(cm)) {
					return filepath.SkipDir
				}
				return nil
			}
			for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
				if skipScanDir(cm, dir) && !declaredScanPath(cm, rel) {
					return nil
				}
			}
			scanFile(rel)
			return nil
		})
		if err != nil {
			return scanResult{}, err
		}
	}

	if rv := opts.ResolutionView; rv != nil {
		for _, rel := range rv.Paths() {
			if !isResolutionInput(rel) || compmap.MatchCompiled(ignoreGlobs, rel) {
				continue
			}
			dir, base := path.Dir(rel), path.Base(rel)
			switch base {
			case "tsconfig.json", "tsconfig.base.json", "jsconfig.json":
				if current := tsFiles[dir]; current == "" || tsConfigPriority(base) < tsConfigPriority(path.Base(current)) {
					tsFiles[dir] = rel
				}
			case "package.json", "pnpm-workspace.yaml":
				nodeManifests = append(nodeManifests, rel)
			case "go.mod", "Cargo.toml":
				var name string
				if !rv.CachedParse(rel, base, &name) {
					data, err := rv.Read(rel, maxSourceFileBytes)
					if err != nil {
						addError(rel, err)
						continue
					}
					if base == "go.mod" {
						name = goModulePath(data)
					} else {
						name = rustCrateName(data)
					}
					rv.CacheParse(rel, base, name)
				}
				if name == "" {
					continue
				}
				if base == "go.mod" {
					goModules = append(goModules, goModuleInfo{dirRel: dir, modulePath: name})
				} else if _, exists := rustCrates[name]; !exists {
					rustCrates[name] = path.Join(dir, "src")
				}
			}
		}
	}

	var tsConfigs []tsAliasConfig
	metadataView := opts.View
	if opts.ResolutionView != nil {
		metadataView = opts.ResolutionView
	}
	loader := tsConfigLoader{repo: repo, read: resolutionRead, ignore: ignore, allowedFiles: resolutionFiles, view: metadataView}
	for _, rel := range tsFiles {
		tc, err := loader.load(rel, nil)
		if err != nil {
			if !opts.AllowMissingFiles || !errors.Is(err, os.ErrNotExist) {
				addError(rel, err)
			}
			continue
		}
		tsConfigs = append(tsConfigs, tc)
	}
	sort.Slice(tsConfigs, func(i, j int) bool {
		if len(tsConfigs[i].baseDir) != len(tsConfigs[j].baseDir) {
			return len(tsConfigs[i].baseDir) > len(tsConfigs[j].baseDir)
		}
		return tsConfigs[i].baseDir < tsConfigs[j].baseDir
	})
	workspaces, problems := loadNodeWorkspaces(nodeManifests, resolutionRead)
	result.errors = append(result.errors, problems...)
	sort.SliceStable(goModules, func(i, j int) bool { return len(goModules[i].modulePath) > len(goModules[j].modulePath) })
	for _, files := range result.goPackages {
		sort.Strings(files)
	}

	for rel, refs := range refsByFile {
		tc := matchingTSConfig(rel, tsConfigs)
		for _, ref := range refs {
			imp := RawImport{File: rel, Line: ref.line, Specifier: ref.spec}
			switch strings.ToLower(path.Ext(rel)) {
			case ".go":
				imp.TargetPackageDir = resolveGoPackage(rel, ref.spec, goModules, result.goPackages)
				if files := result.goPackages[imp.TargetPackageDir]; len(files) > 0 {
					imp.TargetFile = files[0]
				}
			case ".py":
				imp.TargetFile = resolvePythonImport(rel, ref.spec, result.files)
			case ".rs":
				imp.TargetFile = resolveRustImport(rel, ref.spec, result.files, rustCrates)
			default:
				spec, _, _ := strings.Cut(ref.spec, "?") // Vite selects a loader with ?worker or ?raw.
				imp.TargetFile = resolveTSImport(rel, spec, tc, result.files)
				if imp.TargetFile == "" {
					imp.TargetFile = resolveWorkspaceImport(rel, spec, workspaces, result.files)
				}
			}
			if imp.TargetFile != "" && imp.TargetFile != rel {
				result.imports = append(result.imports, imp)
			}
		}
	}
	sort.Strings(result.errors)
	sort.Slice(result.imports, func(i, j int) bool {
		a, b := result.imports[i], result.imports[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		if a.TargetFile != b.TargetFile {
			return a.TargetFile < b.TargetFile
		}
		return a.Specifier < b.Specifier
	})
	return result, nil
}
