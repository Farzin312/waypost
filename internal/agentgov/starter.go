package agentgov

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/repoview"
)

type nodeManifest struct {
	PackageManager string
	Scripts        map[string]string
}

func starterManifest(view *repoview.View, name string) nodeManifest {
	var pkg nodeManifest
	raw, err := view.Read(name, compmap.MaxStaticDiscoveryBytes)
	if err != nil || json.Unmarshal(raw, &pkg) != nil {
		return nodeManifest{}
	}
	return pkg
}

func StarterScripts(view *repoview.View, name string) map[string]string {
	return starterManifest(view, name).Scripts
}

func TypecheckScript(scripts map[string]string) string {
	for _, script := range []string{"typecheck", "type-check", "check-types", "types"} {
		if strings.TrimSpace(scripts[script]) != "" {
			return script
		}
	}
	return ""
}

var pytestDependency = regexp.MustCompile(`(?i)\bpytest\b`)
var ruffTable = regexp.MustCompile(`(?m)^\s*\[tool\.ruff(?:[.\]])`)

// StarterChecks infers fixed runner commands from static project inputs. It
// never copies a package script body into policy or executes a manifest.
func StarterChecks(view *repoview.View, cm *compmap.Map) ([]config.Check, error) {
	if len(cm.DiscoveryErrors) > 0 {
		return nil, cm.DiscoveryErrors[0]
	}
	var checks []config.Check
	used := make(map[string]int)
	add := func(dir, id, command, bin string, required bool, timeout int, patterns ...string) {
		used[id]++
		if used[id] > 1 {
			id = fmt.Sprintf("%s-%d", id, used[id])
		}
		paths := make([]string, len(patterns))
		for i, pattern := range patterns {
			paths[i] = path.Join(compmap.LiteralGlob(dir), pattern)
		}
		workdir := dir
		if workdir == "." {
			workdir = ""
		}
		checks = append(checks, config.Check{ID: id, Command: command, RequiresBin: bin, Paths: paths, Workdir: workdir, Required: config.BoolPtr(required), TimeoutSeconds: timeout})
	}
	roots := view.Paths()
	pythonTests := map[string]bool{}
	remaining := int64(maxInventoryBytes)
	for _, rel := range roots {
		if !view.Files[rel].Regular() {
			continue
		}
		dir, base := path.Dir(rel), path.Base(rel)
		if strings.HasSuffix(base, ".py") && strings.HasPrefix(base, "test") {
			// The tests package can have nested unit and integration packages.
			// Bound the project root exactly as for a Python manifest.
			if prefix, _, ok := strings.Cut("/"+rel, "/tests/"); ok {
				root := path.Clean(strings.TrimPrefix(prefix, "/"))
				if compmap.StaticComponentInput(path.Join(root, "pyproject.toml")) {
					pythonTests[root] = true
				}
			}
		}
		switch base {
		case "package.json", "pyproject.toml", "setup.cfg":
			if !compmap.StaticComponentInput(path.Join(dir, "pyproject.toml")) {
				continue
			}
			size := view.Files[rel].Size
			if size > compmap.MaxStaticDiscoveryBytes || size > remaining {
				return nil, fmt.Errorf("starter check discovery exceeded the manifest budget at %q. Review the project checks manually", rel)
			}
			remaining -= size
		}
	}
	pythonRoots := map[string]bool{}
	pm := compmap.PackageManagerFor(view, ".", "", cm.Ecosystem.PackageManager)
	tsPaths := []string{"**/*.ts", "**/*.tsx", "**/*.mts", "**/*.cts", "tsconfig*.json", "package.json"}
	jsPaths := append(slices.Clone(tsPaths), "**/*.js", "**/*.jsx", "**/*.mjs", "**/*.cjs")
	// Root checks keep their conventional IDs when multiple workspaces use the same runner.
	slices.SortStableFunc(roots, func(a, b string) int {
		if path.Dir(a) == "." && path.Dir(b) != "." {
			return -1
		}
		if path.Dir(b) == "." && path.Dir(a) != "." {
			return 1
		}
		return strings.Compare(a, b)
	})
	for _, rel := range roots {
		if !view.Files[rel].Regular() {
			continue
		}
		dir := path.Dir(rel)
		base := path.Base(rel)
		input := rel
		if base == "pytest.ini" || base == "setup.cfg" || base == "ruff.toml" || base == ".ruff.toml" {
			input = path.Join(dir, "pyproject.toml")
		}
		if !compmap.StaticComponentInput(input) {
			continue
		}
		switch base {
		case "package.json":
			pkg := starterManifest(view, rel)
			manager := compmap.PackageManagerFor(view, dir, pkg.PackageManager, pm)
			if dir == "." {
				pm = manager
			}
			scripts := pkg.Scripts
			if script := TypecheckScript(scripts); script != "" {
				add(dir, "ts-typecheck", manager+" run "+script, manager, true, 180, tsPaths...)
			}
			if strings.TrimSpace(scripts["test"]) != "" {
				command := manager + " test"
				if manager == "bun" {
					command = "bun run test"
				}
				add(dir, "ts-test", command, manager, true, 300, jsPaths...)
			}
			if strings.TrimSpace(scripts["lint"]) != "" {
				add(dir, "lint", manager+" run lint", manager, false, 180, jsPaths...)
			}
		case "go.mod":
			add(dir, "go-vet", "go vet ./...", "go", true, 120, "**/*.go", "go.mod", "go.sum")
			add(dir, "go-test", "go test ./...", "go", true, 180, "**/*.go", "go.mod", "go.sum")
		case "Cargo.toml":
			add(dir, "cargo-test", "cargo test", "cargo", true, 300, "**/*.rs", "Cargo.toml", "Cargo.lock")
		case "pyproject.toml", "pytest.ini", "setup.cfg", "ruff.toml", ".ruff.toml":
			pythonRoots[dir] = true
		}
	}
	for dir := range pythonTests {
		pythonRoots[dir] = true
	}
	if view.Files["conftest.py"].Regular() || view.Files["tests/conftest.py"].Regular() {
		pythonRoots["."] = true
	}
	for _, dir := range sortedStarterRoots(pythonRoots) {
		exists := func(rel string) bool { return view.Files[path.Join(dir, rel)].Regular() }
		pyproject, _ := view.Read(path.Join(dir, "pyproject.toml"), compmap.MaxStaticDiscoveryBytes)
		setup, _ := view.Read(path.Join(dir, "setup.cfg"), compmap.MaxStaticDiscoveryBytes)
		// A uv lock pins the tools too, so run them from its environment.
		run := func(tool, args string) (command, bin string) {
			if uvLocked(view, dir) {
				return "uv run " + tool + args, "uv"
			}
			return tool + args, tool
		}
		switch {
		case exists("pytest.ini") || exists("conftest.py") || exists("tests/conftest.py") || pytestDependency.Match(pyproject) || strings.Contains(string(setup), "[tool:pytest]"):
			command, bin := run("pytest", "")
			add(dir, "python-test", command, bin, true, 180, "**/*.py", "pyproject.toml", "pytest.ini")
		case pythonTests[dir]:
			command, bin := "python3 -m unittest discover -s tests", "python3"
			if uvLocked(view, dir) {
				command, bin = "uv run python -m unittest discover -s tests", "uv"
			}
			add(dir, "python-test", command, bin, true, 180, "**/*.py", "pyproject.toml")
		}
		if exists("ruff.toml") || exists(".ruff.toml") || ruffTable.Match(pyproject) {
			command, bin := run("ruff", " check .")
			add(dir, "ruff", command, bin, false, 180, "**/*.py", "pyproject.toml", "ruff.toml", ".ruff.toml")
		}
	}
	return checks, nil
}

// uvLocked reports whether a uv project or a workspace above it has a lock.
func uvLocked(view *repoview.View, dir string) bool {
	for {
		if view.Files[path.Join(dir, "uv.lock")].Regular() {
			return true
		}
		if dir == "." {
			return false
		}
		dir = path.Dir(dir)
	}
}

func sortedStarterRoots(roots map[string]bool) []string {
	dirs := make([]string, 0, len(roots))
	for dir := range roots {
		dirs = append(dirs, dir)
	}
	slices.Sort(dirs)
	return dirs
}

func HasDirectory(view *repoview.View, dir string) bool {
	// A clone has files for each directory. Also handle an empty local scaffold.
	for name := range view.Files {
		if strings.HasPrefix(name, dir+"/") {
			return true
		}
	}
	if view.Kind != "worktree" {
		return false
	}
	info, err := os.Lstat(filepath.Join(view.Repo, filepath.FromSlash(dir)))
	return err == nil && info.IsDir()
}

var starterSuffix = regexp.MustCompile(`-[0-9]+$`)

// Only the standard runner IDs use numeric workspace suffixes. User-defined
// checks such as e2e-1 and e2e-2 may be independent in the same directory.
func starterRunner(id string) string {
	switch name := starterSuffix.ReplaceAllString(id, ""); name {
	case "go-test", "go-vet", "cargo-test", "python-test", "ruff", "ts-test", "ts-typecheck", "lint":
		return name
	}
	return ""
}

// A new workspace can sort before a previous one. Match a runner to its
// directory, keep its existing ID and allocate new IDs only in free slots.
// Preset checks are inherited separately and don't belong to the starter.
func missingStarterChecks(view *repoview.View, root *config.Config, cm *compmap.Map) ([]config.Check, error) {
	checks, err := StarterChecks(view, cm)
	if err != nil {
		return nil, err
	}
	type scope struct{ runner, dir string }
	key := func(c config.Check) scope {
		return scope{starterRunner(c.ID), c.Workdir}
	}
	existing := make(map[scope]config.Check)
	used := make(map[string]bool)
	for _, c := range root.Checks {
		used[c.ID] = true
		if IsUICheck(c) {
			continue
		}
		k := key(c)
		if k.runner == "" {
			// A custom suite may cover every package with a single command.
			return nil, nil
		}
		if _, duplicate := existing[k]; duplicate {
			return nil, fmt.Errorf("multiple checks share the runner and directory of %q. Review project checks in .waypost.yaml", c.ID)
		}
		existing[k] = c
	}
	var missing []config.Check
	next := make(map[string]int)
	for _, c := range checks {
		k := key(c)
		if current, ok := existing[k]; ok {
			c.ID = current.ID
			bare := strings.Replace(strings.TrimPrefix(c.Command, "uv run "), "python -m", "python3 -m", 1)
			if c.RequiresBin == "uv" && current.Command == bare {
				// Releases before 0.10.0 ran the tool directly in uv projects.
				c.Command = bare
				c.RequiresBin, _, _ = strings.Cut(bare, " ")
			}
			if !reflect.DeepEqual(current, c) {
				return nil, fmt.Errorf("check %q no longer matches the detected runner in .waypost.yaml. Review the command and any missing checks before verification.", c.ID)
			}
			delete(existing, k)
			continue
		}
		for {
			next[k.runner]++
			c.ID = k.runner
			if n := next[k.runner]; n > 1 {
				c.ID = fmt.Sprintf("%s-%d", k.runner, n)
			}
			if !used[c.ID] {
				break
			}
		}
		used[c.ID] = true
		missing = append(missing, c)
	}
	// Do not move or delete configured checks. If a workspace or script
	// disappeared, flag the mismatch instead of silently hiding new runners.
	for _, c := range root.Checks {
		if _, unmatched := existing[key(c)]; unmatched {
			return nil, fmt.Errorf("check %q no longer matches a detected runner. Review .waypost.yaml for moved workspaces or removed scripts before verification.", c.ID)
		}
	}
	return missing, nil
}

func missingChecksMessage(checks []config.Check) string {
	var names []string
	for i, c := range checks {
		if i == 4 {
			names = append(names, fmt.Sprintf("%d more", len(checks)-i))
			break
		}
		names = append(names, c.ID)
	}
	return "Project checks missing: " + strings.Join(names, ", ") + ". Run waypost prepare --apply and review the new commands before verification."
}
