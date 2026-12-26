package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/repoview"
	"gopkg.in/yaml.v3"
)

func TestInitCIDependabotDiscoversManifestAndWorkspaceRoots(t *testing.T) {
	dir := t.TempDir()
	for rel, raw := range map[string]string{
		"go.mod":                           "module example.test/sample\n\ngo 1.26.3\n",
		"tools/go/go.mod":                  "module example.test/tools\n\ngo 1.26.3\n",
		"package.json":                     `{"name":"root","workspaces":["packages/*","!packages/standalone"]}`,
		"packages/member/package.json":     `{"name":"member"}`,
		"packages/standalone/package.json": `{"name":"standalone"}`,
		"other/package.json":               `{"name":"other"}`,
		"other/pnpm-workspace.yaml":        "packages: [plugins/*]\n",
		"other/plugins/lib/package.json":   `{"name":"lib"}`,
		"app/pyproject.toml":               "[project]\nname = 'sample'\n",
		"app/requirements.txt":             "pytest==9.0.0\n",
		"tools/py/requirements.txt":        "ruff==0.14.0\n",
		"rust/Cargo.toml":                  "[package]\nname = 'sample'\nversion = '1.0.0'\n",
		"node_modules/copy/package.json":   "{}",
	} {
		mustWriteFile(t, filepath.Join(dir, rel), raw)
	}
	var out, stderr bytes.Buffer
	if code := Run([]string{"init", "--dir", dir, "--ci"}, &out, &stderr); code != 0 {
		t.Fatalf("init exit %d: stdout=%s stderr=%s", code, &out, &stderr)
	}
	raw, err := os.ReadFile(filepath.Join(dir, starterDependabotPath))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Version int
		Updates []struct {
			Ecosystem string `yaml:"package-ecosystem"`
			Directory string
			Schedule  map[string]string
			Groups    map[string]struct {
				Patterns    []string
				UpdateTypes []string `yaml:"update-types"`
			}
		}
	}
	if err := yaml.Unmarshal(raw, &cfg); err != nil || cfg.Version != 2 {
		t.Fatalf("invalid Dependabot YAML: %s, %v", raw, err)
	}
	var got []string
	for _, update := range cfg.Updates {
		group := update.Groups["minor-and-patch"]
		if update.Schedule["interval"] != "weekly" || len(update.Groups) != 1 ||
			!slices.Equal(group.Patterns, []string{"*"}) || !slices.Equal(group.UpdateTypes, []string{"minor", "patch"}) {
			t.Fatalf("bad Dependabot settings: %+v", update)
		}
		got = append(got, update.Ecosystem+":"+update.Directory)
	}
	want := []string{"cargo:/rust", "github-actions:/", "gomod:/", "gomod:/tools/go",
		"npm:/", "npm:/other", "npm:/packages/standalone", "pip:/app", "pip:/tools/py"}
	if !slices.Equal(got, want) {
		t.Fatalf("ecosystems/directories: %v, want %v", got, want)
	}
}

func TestInitCIDependabotRespectsExistingConfigurationsAndOptOut(t *testing.T) {
	for _, tc := range []struct {
		name, existing string
		flags          []string
		wantGenerated  bool
	}{
		{"already yml", starterDependabotPath, []string{"--ci"}, false},
		{"already yaml", ".github/dependabot.yaml", []string{"--ci"}, false},
		{"already renovate", "renovate.json", []string{"--ci"}, false},
		{"already github renovate", ".github/renovate.json", []string{"--ci"}, false},
		{"opt out", "", []string{"--ci", "--no-dependabot"}, false},
		{"force opt out", starterDependabotPath, []string{"--ci", "--force", "--no-dependabot"}, false},
		{"without ci", "", nil, false},
		{"force overwrite", starterDependabotPath, []string{"--ci", "--force"}, true},
		{"force with renovate", "renovate.json", []string{"--ci", "--force"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			const existing = "# existing config\n"
			if tc.existing != "" {
				mustWriteFile(t, filepath.Join(dir, tc.existing), existing)
			}
			var out, stderr bytes.Buffer
			if code := Run(append([]string{"init", "--dir", dir}, tc.flags...), &out, &stderr); code != 0 {
				t.Fatalf("init exit %d: stdout=%s stderr=%s", code, &out, &stderr)
			}
			raw, err := os.ReadFile(filepath.Join(dir, starterDependabotPath))
			switch {
			case tc.wantGenerated:
				if err != nil || !bytes.Contains(raw, []byte("package-ecosystem: github-actions")) {
					t.Fatalf("missing generated config: %s, %v", raw, err)
				}
			case tc.existing == starterDependabotPath:
				if err != nil || string(raw) != existing {
					t.Fatalf("changed existing config: %s, %v", raw, err)
				}
			default:
				if !os.IsNotExist(err) {
					t.Fatalf("unexpected generated config: %s, %v", raw, err)
				}
			}
			if tc.existing != "" && tc.existing != starterDependabotPath {
				if got, err := os.ReadFile(filepath.Join(dir, tc.existing)); err != nil || string(got) != existing {
					t.Fatalf("changed %s: %s, %v", tc.existing, got, err)
				}
			}
			if slices.Contains(tc.flags, "--ci") {
				if _, err := os.Stat(filepath.Join(dir, starterWorkflowPath)); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestInitWorkflowSelectsPinnedRuntimeAndBranches(t *testing.T) {
	for _, fixture := range []struct {
		name            string
		files           map[string]string
		action, install string
	}{
		{"bare", nil, "", ""},
		{"Go", map[string]string{"go/go.mod": "module example.test/app\n\ngo 1.26.3\n"}, goAction, "go/go.mod"},
		{"Python", map[string]string{"app.py": "", "pytest.ini": "[pytest]\n"}, pythonAction, "python -m pip install pytest"},
		{"uv", map[string]string{"pyproject.toml": "[dependency-groups]\ndev = ['pytest>=8']\n[tool.ruff]\n", "tests/conftest.py": "", "uv.lock": "version = 1\n"}, uvAction, "uv sync --locked"},
		{"nested uv", map[string]string{"tools/pyproject.toml": "[project]\n", "tools/uv.lock": "version = 1\n"}, uvAction, `working-directory: "tools"`},
		{"npm", map[string]string{"package.json": `{}`, "package-lock.json": `{}`}, nodeAction, "npm ci"},
		{"pnpm", map[string]string{"package.json": `{"packageManager":"pnpm@10.3.0"}`, "pnpm-lock.yaml": "lockfileVersion: '9.0'\n"}, nodeAction, "pnpm install --frozen-lockfile"},
		{"yarn", map[string]string{"package.json": `{}`, "yarn.lock": "", ".yarnrc.yml": ""}, nodeAction, "yarn install --immutable"},
		{"bun", map[string]string{"package.json": `{}`, "bun.lock": ""}, nodeAction, "bun install --frozen-lockfile"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			dir := t.TempDir()
			mustGit(t, dir, "init", "-b", "main")
			mustGit(t, dir, "commit", "--allow-empty", "-m", "base")
			mustGit(t, dir, "branch", "dev")
			mustGit(t, dir, "update-ref", "refs/remotes/origin/trunk", "HEAD")
			mustGit(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
			for rel, body := range fixture.files {
				mustWriteFile(t, filepath.Join(dir, rel), body)
			}
			view, err := repoview.Working(dir)
			if err != nil {
				t.Fatal(err)
			}
			cm, err := compmap.BuildWithOptions(dir, nil, nil, compmap.BuildOptions{View: view})
			if err != nil {
				t.Fatal(err)
			}
			checks, err := agentgov.StarterChecks(view, cm)
			if err != nil {
				t.Fatal(err)
			}
			raw := starterWorkflow(view, checks)
			var parsed struct {
				On   map[string]struct{ Branches []string }             `yaml:"on"`
				Jobs map[string]struct{ Steps []struct{ Uses string } } `yaml:"jobs"`
			}
			if err := yaml.Unmarshal(raw, &parsed); err != nil {
				t.Fatal(err)
			}
			for _, event := range []string{"push", "pull_request"} {
				if want := []string{"trunk", "main", "dev"}; !slices.Equal(parsed.On[event].Branches, want) {
					t.Fatalf("%s branches: %+v", event, parsed.On[event])
				}
			}
			var actions []string
			for _, step := range parsed.Jobs["verify"].Steps {
				if step.Uses == "" {
					continue
				}
				if !regexp.MustCompile(`@[0-9a-f]{40}$`).MatchString(step.Uses) {
					t.Fatalf("floating action: %s", step.Uses)
				}
				actions = append(actions, step.Uses)
			}
			expected := []string{checkoutAction}
			if fixture.action != "" {
				expected = append(expected, fixture.action)
			}
			if fixture.name == "bun" {
				expected = append(expected, bunAction)
			}
			if !slices.Equal(actions, expected) {
				t.Fatalf("unexpected actions: %v, want %v", actions, expected)
			}
			body := string(raw)
			preflight := strings.Index(body, "sync --check --offline --ref HEAD")
			if fixture.install != "" && strings.Index(body, fixture.install) < preflight {
				t.Fatalf("missing or premature install %q: %s", fixture.install, body)
			}
			for _, needle := range []string{"permissions: { contents: read }", "fetch-depth: 0", "persist-credentials: false", "git update-ref refs/waypost/base", "github.run_id", "cancel-in-progress: ${{ github.event_name == 'pull_request' }}", "unset WAYPOST_CI_BASE", "$RUNNER_TEMP/waypost-bin", "$GITHUB_PATH", "sha256sum -c -", "doctor --offline"} {
				if !strings.Contains(body, needle) {
					t.Fatalf("missing %q: %s", needle, body)
				}
			}
			if strings.Count(body, "go install ") != 1 || strings.Contains(body, "GITHUB_ENV") ||
				strings.Index(body, "sha256sum -c -") > strings.Index(body, "doctor --offline") {
				t.Fatalf("expected a single, integrity-checked install: %s", body)
			}
			if len(strings.Split(body, "\n")) > 52 {
				t.Fatalf("workflow exceeded 51 lines: %s", body)
			}
		})
	}
}

// Every package that no workspace installs needs a step of its own, or CI runs
// its checks without its dependencies.
func TestInitWorkflowInstallsPackagesOutsideTheWorkspace(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]string
		want  []string
	}{
		"workspace globs": {map[string]string{
			"package.json": `{"workspaces":["packages/*","!packages/alone"]}`, "package-lock.json": "{}",
			"packages/member/package.json": "{}", "packages/alone/package.json": "{}", "tools/site/package.json": "{}", "packages/locked/package.json": "{}", "packages/locked/package-lock.json": "{}",
		}, []string{".", "packages/alone", "packages/locked", "tools/site"}},
		"pnpm": {map[string]string{
			"package.json": "{}", "pnpm-lock.yaml": "", "pnpm-workspace.yaml": "packages: [apps/*]\n", "apps/web/package.json": "{}", "scripts/package.json": "{}",
		}, []string{".", "scripts"}},
		"lock without a workspace": {map[string]string{"package.json": "{}", "package-lock.json": "{}", "site/package.json": "{}"}, []string{".", "site"}},
		"no root lock":             {map[string]string{"package.json": `{"workspaces":["packages/*"]}`, "packages/a/package.json": "{}"}, []string{".", "packages/a"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for rel, body := range tc.files {
				mustWriteFile(t, filepath.Join(dir, rel), body)
			}
			view, err := repoview.Working(dir)
			if err != nil {
				t.Fatal(err)
			}
			var workflow struct {
				Jobs map[string]struct {
					Steps []struct {
						Run string
						Dir string `yaml:"working-directory"`
					}
				}
			}
			if err := yaml.Unmarshal(starterWorkflow(view, nil), &workflow); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, step := range workflow.Jobs["verify"].Steps {
				if strings.HasPrefix(step.Run, "npm ") || strings.HasPrefix(step.Run, "pnpm ") {
					got = append(got, filepath.ToSlash(filepath.Join(".", step.Dir)))
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("installs in %q, want %q", got, tc.want)
			}
		})
	}
}
