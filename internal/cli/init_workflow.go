package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/uiprovision"
	"github.com/Farzin312/waypost/internal/version"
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

func choosePreset(view *repoview.View, cm *compmap.Map) string {
	var hasCPP, hasTS, hasPython bool
	for _, c := range cm.Components {
		switch c.Language {
		case "cpp":
			hasCPP = true
		case "python":
			hasPython = true
		case "typescript", "javascript":
			hasTS = true
		}
	}
	if hasCPP || hasPython && agentgov.HasDirectory(view, "tools") {
		return "polyglot-native"
	}
	for rel, file := range view.Files {
		if file.Regular() && (path.Base(rel) == "CMakeLists.txt" || path.Ext(rel) == ".uproject") &&
			compmap.StaticComponentInput(path.Join(path.Dir(rel), "package.json")) {
			return "polyglot-native"
		}
	}
	if hasTS {
		scripts := agentgov.StarterScripts(view, "package.json")
		if agentgov.TypecheckScript(scripts) != "" && scripts["test"] != "" {
			return "app-ts"
		}
	}
	return "base"
}

func deployTrustPaths(view *repoview.View) []string {
	var paths []string
	for _, rel := range view.Paths() {
		if !view.Files[rel].Regular() {
			continue
		}
		name := path.Base(rel)
		if name == "Dockerfile" || name == "vercel.json" || name == "fly.toml" || name == "wrangler.toml" ||
			strings.HasPrefix(name, ".env") && strings.HasSuffix(name, ".example") ||
			strings.HasPrefix(name, "docker-compose") && strings.HasSuffix(name, ".yml") {
			paths = append(paths, compmap.LiteralGlob(rel))
		}
	}
	return paths
}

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

func starterWorkflow(view *repoview.View, checks []config.Check) []byte {
	branches, _ := json.Marshal(starterBranches(view))
	var w strings.Builder
	fmt.Fprintf(&w, `name: Waypost
on:
  pull_request:
    branches: %[1]s
  push:
    branches: %[1]s
permissions: { contents: read }
concurrency:
  group: ${{ github.event_name == 'push' && github.run_id || github.workflow_ref }}
  cancel-in-progress: ${{ github.event_name == 'pull_request' }}
jobs:
  verify:
    runs-on: ubuntu-latest
    steps:
      - uses: %[2]s
        with: { fetch-depth: 0, persist-credentials: false }
      - name: Validate committed Waypost policy
        id: waypost
        run: |
          WP="$RUNNER_TEMP/waypost-bin"
          GOBIN="$WP" CGO_ENABLED=0 GOENV=off GOWORK=off GOTOOLCHAIN=auto go install github.com/Farzin312/waypost/cmd/waypost@v%[3]s
          echo "$WP" >> "$GITHUB_PATH"
          echo "sha=$(sha256sum "$WP/waypost" | cut -d ' ' -f1)" >> "$GITHUB_OUTPUT"
          "$WP/waypost" sync --check --offline --ref HEAD
`, branches, checkoutAction, version.CLIVersion)

	paths := view.Paths()
	var goFile string
	for _, rel := range paths {
		if view.Files[rel].Regular() && path.Base(rel) == "go.mod" && compmap.StaticComponentInput(rel) {
			goFile = rel
			if rel == "go.mod" {
				break
			}
		}
	}
	if goFile != "" {
		fmt.Fprintf(&w, "      - uses: %s\n        with: { go-version-file: %q, cache: false }\n", goAction, goFile)
	}

	packages := make(map[string]string)
	rootPM := compmap.ViewPackageManager(view, ".", "npm")
	for _, rel := range paths {
		if view.Files[rel].Regular() && path.Base(rel) == "package.json" && compmap.StaticComponentInput(rel) {
			dir := path.Dir(rel)
			// A workspace's root lock installs its member packages.
			if dir != "." && hasNodeWorkspaceLock(view) && !hasNodeLock(view, dir) {
				continue
			}
			packages[dir] = rootPM
			if dir != "." {
				packages[dir] = compmap.ViewPackageManager(view, dir, rootPM)
			}
		}
	}
	needsUI := slices.ContainsFunc(checks, func(c config.Check) bool { return c.RequiresBin == uiprovision.Binary })
	if len(packages) > 0 || needsUI {
		nodeVersion := `node-version: "22"`
		for _, rel := range []string{".nvmrc", ".node-version"} {
			if view.Files[rel].Regular() {
				nodeVersion = "node-version-file: " + rel
				break
			}
		}
		fmt.Fprintf(&w, "      - uses: %s\n        with: { %s }\n", nodeAction, nodeVersion)
		packageDirs := slices.Sorted(maps.Keys(packages))
		if slices.ContainsFunc(packageDirs, func(dir string) bool { return packages[dir] == "bun" }) {
			fmt.Fprintf(&w, "      - uses: %s\n", bunAction)
		}
		if slices.ContainsFunc(packageDirs, func(dir string) bool { return packages[dir] == "pnpm" || packages[dir] == "yarn" }) {
			w.WriteString("      - run: corepack enable\n")
		}
		for _, dir := range packageDirs {
			var install string
			switch packages[dir] {
			case "npm":
				install = "npm install --no-package-lock"
				if view.Files[path.Join(dir, "package-lock.json")].Regular() || view.Files[path.Join(dir, "npm-shrinkwrap.json")].Regular() {
					install = "npm ci"
				}
			case "pnpm":
				install = "pnpm install --frozen-lockfile"
				if !view.Files[path.Join(dir, "pnpm-lock.yaml")].Regular() {
					install = "pnpm install --lockfile=false"
				}
			case "yarn":
				install = "yarn install --frozen-lockfile"
				if view.Files[path.Join(dir, ".yarnrc.yml")].Regular() || view.Files[".yarnrc.yml"].Regular() {
					install = "yarn install --immutable"
				}
			case "bun":
				install = "bun install --no-save"
				if view.Files[path.Join(dir, "bun.lock")].Regular() || view.Files[path.Join(dir, "bun.lockb")].Regular() {
					install = "bun install --frozen-lockfile"
				}
			}
			fmt.Fprintf(&w, "      - run: %s\n", install)
			if dir != "." {
				fmt.Fprintf(&w, "        working-directory: %q\n", dir)
			}
		}
	}

	var uvDirs []string
	for _, rel := range paths {
		if view.Files[rel].Regular() && path.Base(rel) == "uv.lock" && compmap.StaticComponentInput(path.Join(path.Dir(rel), "pyproject.toml")) {
			uvDirs = append(uvDirs, path.Dir(rel))
		}
	}
	if len(uvDirs) > 0 {
		fmt.Fprintf(&w, "      - uses: %s\n        with: { enable-cache: false }\n", uvAction)
	}
	for _, dir := range uvDirs {
		w.WriteString("      - run: uv sync --locked\n")
		if dir != "." {
			fmt.Fprintf(&w, "        working-directory: %q\n", dir)
		}
	}
	if slices.ContainsFunc(paths, func(rel string) bool {
		inUV := slices.ContainsFunc(uvDirs, func(dir string) bool { return dir == "." || strings.HasPrefix(rel, dir+"/") })
		if !view.Files[rel].Regular() || inUV {
			return false
		}
		name := path.Base(rel)
		return (name == "pytest.ini" || name == "pyproject.toml" || name == "setup.cfg" || name == "ruff.toml" || name == ".ruff.toml" || strings.HasSuffix(name, ".py")) &&
			compmap.StaticComponentInput(path.Join(path.Dir(rel), "pyproject.toml"))
	}) {
		pythonVersion := `python-version: "3.12"`
		if view.Files[".python-version"].Regular() {
			pythonVersion = "python-version-file: .python-version"
		}
		fmt.Fprintf(&w, "      - uses: %s\n        with: { %s }\n", pythonAction, pythonVersion)
		var requirements []string
		for _, rel := range []string{"requirements.txt", "requirements-dev.txt"} {
			if view.Files[rel].Regular() {
				requirements = append(requirements, "-r "+rel)
			}
		}
		for _, bin := range []string{"pytest", "ruff"} {
			if slices.ContainsFunc(checks, func(c config.Check) bool { return c.RequiresBin == bin }) {
				requirements = append(requirements, bin)
			}
		}
		if len(requirements) > 0 {
			fmt.Fprintf(&w, "      - run: python -m pip install %s\n", strings.Join(requirements, " "))
		}
	}

	if needsUI {
		fmt.Fprintf(&w, `      - name: Install pinned waypost-ui
        env: { PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD: "1" }
        run: |
          WP="$RUNNER_TEMP/waypost-bin"
          echo "${{ steps.waypost.outputs.sha }}  $WP/waypost" | /usr/bin/sha256sum -c -
          UI="$("$WP/waypost" ui ensure --bundled --format path)"
          test "$("$UI" --version)" = "%s"
          dirname "$UI" >> "$GITHUB_PATH"
`, uiprovision.PinnedVersion)
	}

	w.WriteString(`      - name: Verify Waypost policy
        env:
          EVENT_BASE: ${{ github.event.pull_request.base.sha || github.event.before }}
        run: |
          unset WAYPOST_CI_BASE
          WP="$RUNNER_TEMP/waypost-bin"
          echo "${{ steps.waypost.outputs.sha }}  $WP/waypost" | /usr/bin/sha256sum -c -
          "$WP/waypost" doctor --offline
          [[ "$EVENT_BASE" =~ ^([0-9a-f]{40}|[0-9a-f]{64})$ ]]
          BASE="$EVENT_BASE"
          if [[ ! "$BASE" =~ ^(0{40}|0{64})$ ]]; then
            BASE="$(git rev-parse --verify --end-of-options "$BASE^{commit}")"
            git update-ref refs/waypost/base "$BASE"
            BASE=refs/waypost/base
          fi
          "$WP/waypost" verify --mode ci --frozen --offline --allow-bootstrap --base "$BASE" --receipt "$RUNNER_TEMP/receipt.v1.json"
`)
	return []byte(w.String())
}

func hasNodeWorkspaceLock(view *repoview.View) bool {
	if !hasNodeLock(view, ".") {
		return false
	}
	var pkg struct{ Workspaces json.RawMessage }
	raw, err := view.Read("package.json", compmap.MaxStaticDiscoveryBytes)
	return view.Files["pnpm-workspace.yaml"].Regular() || err == nil && json.Unmarshal(raw, &pkg) == nil && len(pkg.Workspaces) > 0
}

func hasNodeLock(view *repoview.View, dir string) bool {
	return slices.ContainsFunc([]string{"pnpm-lock.yaml", "yarn.lock", "bun.lock", "bun.lockb", "package-lock.json", "npm-shrinkwrap.json"}, func(rel string) bool {
		return view.Files[path.Join(dir, rel)].Regular()
	})
}

var workflowBranch = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)

func starterBranches(view *repoview.View) []string {
	var names []string
	add := func(name string) {
		if workflowBranch.MatchString(name) && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if view.GitDir != "" {
		if remote, err := gitdiff.Git(view.Repo, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD"); err == nil {
			add(strings.TrimPrefix(strings.TrimSpace(string(remote)), "refs/remotes/origin/"))
		}
		refs, _ := gitdiff.Git(view.Repo, "for-each-ref", "--format=%(refname)", "refs/heads", "refs/remotes/origin")
		lines := strings.Fields(string(refs))
		for _, branch := range []string{"main", "master", "dev"} {
			if slices.Contains(lines, "refs/heads/"+branch) || slices.Contains(lines, "refs/remotes/origin/"+branch) {
				add(branch)
			}
		}
		if len(names) == 0 {
			current, _ := gitdiff.Git(view.Repo, "symbolic-ref", "--quiet", "--short", "HEAD")
			add(strings.TrimSpace(string(current)))
		}
	}
	if len(names) == 0 {
		return []string{"main"}
	}
	return names
}
