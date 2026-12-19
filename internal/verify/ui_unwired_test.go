package verify

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/config"
)

const uiBasePolicy = "schema_version: '1'\n"

func uiFixture(t *testing.T, policy string, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	gitBoundaryFixture(t, dir, "init", "-b", "main")
	writeBoundaryFixture(t, dir, "README.md", "Project")
	writeBoundaryFixture(t, dir, config.ConfigFileName, uiBasePolicy+policy)
	for rel, body := range files {
		writeBoundaryFixture(t, dir, rel, body)
	}
	writeBoundaryLock(t, dir)
	gitBoundaryFixture(t, dir, "add", ".")
	gitBoundaryFixture(t, dir, "commit", "-m", "base")
	return dir
}

func assertUIWiring(t *testing.T, dir string, opts Options, missing string) {
	t.Helper()
	rec, err := Run(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Policy.PreflightFailures) != 0 || !rec.Policy.LockValid {
		t.Fatalf("invalid verification fixture: %+v", rec.Policy)
	}
	count := 0
	for _, result := range rec.Checks {
		if result.ID != "ui-unwired" {
			continue
		}
		count++
		if !result.Required || result.Status != StatusFail || result.ExitCode == 0 ||
			!strings.Contains(result.Reason, missing) || !strings.Contains(result.Reason, "waypost prepare --apply") ||
			!strings.Contains(result.Reason, "disable_checks: [ui-static]") {
			t.Fatalf("expected actionable failure, got %+v", result)
		}
	}
	if missing == "" {
		if count != 0 || rec.Summary.Outcome != StatusPass {
			t.Fatalf("unexpected failure: %+v, %+v", rec.Summary, rec.Checks)
		}
	} else if count != 1 || rec.Summary.Outcome != StatusFail || rec.Summary.Failed != 1 || rec.NoWorkReason != "" {
		t.Fatalf("expected one failure for %s, got %+v, %+v", missing, rec.Summary, rec.Checks)
	}
}

func TestVerifyNewUnwiredUI(t *testing.T) {
	const html = `<h1 style="color:#ef3456">Hello</h1>`
	dir := uiFixture(t, "extends: builtin:base@1.3.0\nagents_policy: {mode: enforce}\nguard_policy: {mode: enforce}\n", nil)
	writeBoundaryFixture(t, dir, "index.html", html)
	assertUIWiring(t, dir, Options{}, "index.html")
	for _, rel := range []string{"ui/contract.v1.yaml", "node_modules", ".waypost-ui.baseline.json"} {
		if _, err := os.Lstat(filepath.Join(dir, rel)); !os.IsNotExist(err) {
			t.Fatalf("verification should leave %s absent: %v", rel, err)
		}
	}
	gitBoundaryFixture(t, dir, "checkout", "-b", "candidate")
	gitBoundaryFixture(t, dir, "add", "index.html")
	gitBoundaryFixture(t, dir, "commit", "-m", "new UI")
	// A local opt-out must never override the committed CI policy.
	writeBoundaryFixture(t, dir, ".git/info/exclude", ".waypost.local.yaml\n")
	writeBoundaryFixture(t, dir, config.LocalConfigFileName, uiBasePolicy+"disable_checks: [ui-static]\n")
	assertUIWiring(t, dir, Options{Mode: "ci", Frozen: true, Base: "main"}, "index.html")
}

func TestVerifyUnwiredUISignals(t *testing.T) {
	const next = `{"dependencies":{"next":"1"}}`
	for _, tc := range []struct {
		name, rel, before, after, policy string
		fail                             bool
	}{
		{"new renderer", "apps/web/package.json", `{"dependencies":{"react":"1"}}`, `{"dependencies":{"react":"1","react-dom":"1"}}`, "", true},
		{"new manifest", "package.json", "", next, "", true},
		{"new contract", "apps/web/ui/contract.v1.yaml", "", "schema_version: '1'", "", true},
		{"app", "src/App.tsx", "", "export default () => <main/>", "", true},
		{"nested app", "apps/site/src/app/settings/account/page.jsx", "", "export default () => <main/>", "", true},
		{"server", "package.json", "", `{"dependencies":{"express":"1","react":"1"}}`, "", false},
		{"version bump", "package.json", next, `{"dependencies":{"next":"2"}}`, "", false},
		{"existing HTML", "index.html", "<html/>", "<main/>", "", false},
		{"opt out", "index.html", "", "<main/>", "disable_checks: [ui-static]\n", false},
		{"custom check", "index.html", "", "<main/>", "checks: [{id: brand, command: 'waypost-ui static --custom', paths: ['unrelated/**']}]\npolicy: {fail_closed_on_unmapped: false}\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := map[string]string{}
			if tc.before != "" {
				base[tc.rel] = tc.before
			}
			dir := uiFixture(t, tc.policy, base)
			writeBoundaryFixture(t, dir, tc.rel, tc.after)
			missing := ""
			if tc.fail {
				missing = tc.rel
			}
			assertUIWiring(t, dir, Options{Offline: true}, missing)
		})
	}
}

func TestVerifyUnwiredUIAllowsHyperFramesPages(t *testing.T) {
	dir := uiFixture(t, "", map[string]string{"package.json": "{}"})
	writeBoundaryFixture(t, dir, "index.html", "<main/>")
	assertUIWiring(t, dir, Options{}, "index.html")
	writeBoundaryFixture(t, dir, "hyperframes.json", "{}")
	assertUIWiring(t, dir, Options{}, "")
	gitBoundaryFixture(t, dir, "add", ".")
	gitBoundaryFixture(t, dir, "commit", "-m", "film")
	// A film isn't an existing interface, so a later app still needs wiring.
	writeBoundaryFixture(t, dir, "apps/web/package.json", `{"dependencies":{"next":"1"}}`)
	assertUIWiring(t, dir, Options{}, "apps/web/package.json")
}

func TestVerifyUnwiredUIIgnoresUnrelatedChanges(t *testing.T) {
	dir := uiFixture(t, "", map[string]string{"index.html": "<main/>", "package.json": `{"dependencies":{"next":"1"}}`})
	for _, rel := range []string{"README.md", "docs/index.html", "docs/App.tsx", "testdata/src/App.tsx", "src/App.test.tsx", "src/server.ts", "ui/tools.go", "tokens/build.js", "dist/index.html", "vendor/src/App.tsx"} {
		writeBoundaryFixture(t, dir, rel, "unrelated")
	}
	assertUIWiring(t, dir, Options{All: true}, "")
}

func TestVerifyUnwiredUIUsesTrustedChecks(t *testing.T) {
	dir := uiFixture(t, "", nil)
	gitBoundaryFixture(t, dir, "branch", "candidate")
	// The target acquired a UI check after the branch diverged.
	writeBoundaryFixture(t, dir, config.ConfigFileName, uiBasePolicy+"checks: [{id: ui-static, command: 'git --version', required: true}]\n")
	writeBoundaryLock(t, dir)
	gitBoundaryFixture(t, dir, "add", ".")
	gitBoundaryFixture(t, dir, "commit", "-m", "add UI check on target")
	gitBoundaryFixture(t, dir, "checkout", "candidate")
	writeBoundaryFixture(t, dir, "index.html", "<main/>")
	gitBoundaryFixture(t, dir, "add", ".")
	gitBoundaryFixture(t, dir, "commit", "-m", "new UI")
	assertUIWiring(t, dir, Options{Mode: "ci", Frozen: true, Base: "main"}, "")
}

func TestVerifyUnwiredUIWithoutDefaultBranch(t *testing.T) {
	dir := uiFixture(t, "", map[string]string{"package.json": "{}"})
	gitBoundaryFixture(t, dir, "branch", "-m", "trunk")
	// Git uses HEAD for the local diff if no default branch can be inferred.
	writeBoundaryFixture(t, dir, "package.json", `{"dependencies":{"next":"1"}}`)
	assertUIWiring(t, dir, Options{}, "package.json")
	gitBoundaryFixture(t, dir, "add", ".")
	gitBoundaryFixture(t, dir, "commit", "-m", "legacy UI")
	writeBoundaryFixture(t, dir, "src/App.tsx", "export default () => <main/>")
	assertUIWiring(t, dir, Options{}, "")
}

// Projects with unwired UI in the trusted base keep evolving without a
// retroactive setup requirement, locally and in CI.
func TestVerifyUnwiredUIAllowsLegacyChanges(t *testing.T) {
	const app = "export default function App() { return <main>Legacy application</main> }\n"
	const next = `{"dependencies":{"next":"1"}}`
	for _, tc := range []struct {
		name         string
		base, change map[string]string
		move         [2]string
	}{
		{"new component", map[string]string{"src/App.tsx": app}, map[string]string{"src/Settings.tsx": app}, [2]string{}},
		{"renamed component", map[string]string{"src/App.tsx": app}, nil, [2]string{"src/App.tsx", "web/Home.tsx"}},
		{"rewritten move", map[string]string{"src/App.tsx": app}, map[string]string{"web/Home.vue": "<template/>"}, [2]string{"src/App.tsx", "docs/old.txt"}},
		{"renamed package", map[string]string{"apps/web/package.json": next}, nil, [2]string{"apps/web", "apps/site"}},
		{"new workspace", map[string]string{"apps/web/package.json": next}, map[string]string{"apps/admin/package.json": next, "apps/admin/page.tsx": app}, [2]string{}},
		{"renderer for source-only UI", map[string]string{"package.json": "{}", "src/App.tsx": app}, map[string]string{"package.json": next}, [2]string{}},
		{"renderer for static page", map[string]string{"package.json": "{}", "index.html": "<main/>"}, map[string]string{"package.json": next}, [2]string{}},
		{"component for nested page", map[string]string{"web/index.html": "<main/>"}, map[string]string{"web/App.tsx": app}, [2]string{}},
		{"component for templates", map[string]string{"templates/home.html": "<main/>"}, map[string]string{"web/App.tsx": app}, [2]string{}},
		{"unwired contract", map[string]string{"ui/contract.v1.yaml": "schema_version: '1'"}, map[string]string{"index.html": "<main/>"}, [2]string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := uiFixture(t, "", tc.base)
			gitBoundaryFixture(t, dir, "checkout", "-b", "candidate")
			if tc.move[0] != "" {
				if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, tc.move[1])), 0o755); err != nil {
					t.Fatal(err)
				}
				gitBoundaryFixture(t, dir, "mv", tc.move[0], tc.move[1])
			}
			for rel, body := range tc.change {
				writeBoundaryFixture(t, dir, rel, body)
			}
			assertUIWiring(t, dir, Options{Offline: true}, "")
			gitBoundaryFixture(t, dir, "add", "-A")
			gitBoundaryFixture(t, dir, "commit", "-m", "evolve legacy UI")
			assertUIWiring(t, dir, Options{Mode: "ci", Frozen: true, Base: "main"}, "")
		})
	}
}

// Fixtures, docs and the candidate's own commits are not evidence of legacy UI.
func TestVerifyUnwiredUIIgnoresUntrustedEvidence(t *testing.T) {
	dir := uiFixture(t, "", map[string]string{
		"docs/package.json": `{"dependencies":{"next":"1"}}`, "docs/index.html": "<main/>",
		"testdata/App.tsx": "export default () => <main/>", "package.json": `{"dependencies":{"express":"1"}}`,
	})
	gitBoundaryFixture(t, dir, "checkout", "-b", "candidate")
	gitBoundaryFixture(t, dir, "mv", "testdata/App.tsx", "App.tsx")
	gitBoundaryFixture(t, dir, "commit", "-m", "first UI")
	writeBoundaryFixture(t, dir, "README.md", "Later edit")
	assertUIWiring(t, dir, Options{}, "App.tsx")
	gitBoundaryFixture(t, dir, "checkout", "README.md")
	assertUIWiring(t, dir, Options{Mode: "ci", Frozen: true, Base: "main"}, "App.tsx")
}

func TestVerifyUnwiredUIReadsBaseTreeWithoutPolicy(t *testing.T) {
	dir := uiFixture(t, "", map[string]string{"src/App.tsx": "export default () => <main/>"})
	// An invalid base lock prevents loading its policy, but not its inventory.
	writeBoundaryFixture(t, dir, ".waypost.lock", "{broken")
	gitBoundaryFixture(t, dir, "commit", "-am", "broken lock")
	gitBoundaryFixture(t, dir, "checkout", "-b", "candidate")
	writeBoundaryLock(t, dir)
	writeBoundaryFixture(t, dir, "src/Settings.tsx", "export default () => <form/>")
	assertUIWiring(t, dir, Options{}, "")
}
