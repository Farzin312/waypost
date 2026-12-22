package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/verify"
)

func TestPrepareAfterFirstGoManifest(t *testing.T) {
	dir := t.TempDir()
	mustGit(t, dir, "init", "-b", "main")
	apply := []string{"prepare", "--dir", dir, "--apply", "--ci", "--offline"}
	command(t, 0, apply...)
	commit := func() {
		mustGit(t, dir, "add", "-A")
		mustGit(t, dir, "commit", "-qm", "step")
	}
	commit()
	mustWriteFile(t, filepath.Join(dir, "go.mod"), "module example.test/late\n\ngo 1.23\n")
	mustWriteFile(t, filepath.Join(dir, "main.go"), "package main\nfunc main() {}\n")
	mustWriteFile(t, filepath.Join(dir, "main_test.go"), "package main\nimport \"testing\"\nfunc TestDeliberateFailure(t *testing.T) { t.Fatal(\"caught by Waypost\") }\n")
	commit()
	run := func(want int, mode, outcome string) {
		t.Helper()
		raw := command(t, want, "verify", "--dir", dir, "--mode", mode, "--base", "HEAD~1", "--frozen", "--offline", "--format", "json")
		var r verify.Receipt
		if err := json.Unmarshal(raw, &r); err != nil || r.Summary.Outcome != outcome {
			t.Fatalf("verify %s, expected %s, got %s (%v)", mode, outcome, raw, err)
		}
		var counts struct {
			Summary struct {
				ProjectChecks *int `json:"project_checks"`
			} `json:"summary"`
		}
		wantChecks := 0
		if outcome == "FAIL" {
			wantChecks = 2
		}
		if err := json.Unmarshal(raw, &counts); err != nil || counts.Summary.ProjectChecks == nil || *counts.Summary.ProjectChecks != wantChecks {
			t.Fatalf("expected %d configured project checks separately from built-ins", wantChecks)
		}
		if outcome == "WARN" && !slices.ContainsFunc(r.Checks, func(c verify.CheckResult) bool {
			return c.Status == "WARN" && strings.Contains(c.Reason, "waypost prepare --apply")
		}) {
			t.Fatalf("missing repair advice: %s", raw)
		}
		if outcome == "FAIL" && !slices.ContainsFunc(r.Checks, func(c verify.CheckResult) bool { return c.ID == "go-test" && c.Status == "FAIL" }) {
			t.Fatalf("expected real go-test failure: %s", raw)
		}
	}
	run(0, "ci", "WARN")
	run(0, "local", "WARN")
	checkDoctor(t, dir, "WARN", "project_checks")
	for _, cmd := range [][]string{{"context", "--changed", "--base", "HEAD~1"}, {"prepare"}, {"sync", "--check"}} {
		raw := command(t, 0, append(cmd, "--dir", dir, "--offline")...)
		if !strings.Contains(string(raw), "waypost prepare --apply") {
			t.Fatalf("%s missing advice: %s", cmd, raw)
		}
	}
	if len(effectiveConfig(t, dir).Checks) != 0 {
		t.Fatal("read-only command edited policy")
	}
	command(t, 0, apply...)
	commit()
	checkDoctor(t, dir, "PASS", "go")
	command(t, 0, "sync", "--offline", "--dir", dir, "--check", "--ref", "HEAD")
	run(1, "ci", "FAIL")
	run(1, "local", "FAIL")
	command(t, 0, apply...)
	mustGit(t, dir, "diff", "--exit-code", "HEAD")
}

func TestLateProjectChecks(t *testing.T) {
	for _, tc := range []struct{ name, filename, body, check string }{
		{"node", "package.json", `{"scripts":{"test":"touch launched && exit 1","postinstall":"touch launched","waypost:other":"touch launched"}}`, "ts-test"},
		{"python", "pyproject.toml", "[tool.pytest.ini_options]\n", "python-test"},
		{"rust", "Cargo.toml", "[package]\nname = \"example\"\nversion = \"0.1.0\"\n", "cargo-test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cmd := []string{"prepare", "--apply", "--dir", dir, "--offline"}
			command(t, 0, cmd...)
			mustWriteFile(t, filepath.Join(dir, tc.filename), tc.body)
			command(t, 0, cmd...)
			cfg := effectiveConfig(t, dir)
			if len(cfg.Checks) != 1 || cfg.Checks[0].ID != tc.check || !cfg.Checks[0].IsRequired() {
				t.Fatal(cfg.Checks)
			}
			if _, err := os.Stat(filepath.Join(dir, "launched")); !os.IsNotExist(err) {
				t.Fatalf("setup ran a project command: %v", err)
			}
			command(t, 0, "sync", "--dir", dir, "--check", "--offline")
		})
	}
}

func TestPrepareReactivatesOnlyGeneratedDisables(t *testing.T) {
	dir := t.TempDir()
	command(t, 0, "init", "--preset", "app-ui", "--offline", "--dir", dir)
	app := filepath.Join(dir, "package.json")
	apply := []string{"prepare", "--dir", dir, "--offline", "--apply", "--ui", "off"}
	for _, script := range []string{`{"scripts":{"type-check":"touch launched"}}`, `{"scripts":{"type-check":"touch launched","test":"touch launched"}}`} {
		mustWriteFile(t, app, script)
		command(t, 0, apply...)
		cfg := effectiveConfig(t, dir)
		if !slices.ContainsFunc(cfg.Checks, func(c config.Check) bool { return c.ID == "ts-typecheck" && c.Command == "npm run type-check" }) ||
			slices.Contains(cfg.DisableChecks, "ts-typecheck") || strings.Contains(script, "\"test\"") == slices.Contains(cfg.DisableChecks, "ts-test") {
			t.Fatalf("checks %v disabled %v", cfg.Checks, cfg.DisableChecks)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "launched")); !os.IsNotExist(err) {
		t.Fatalf("unexpected execution: %v", err)
	}
}

func TestPrepareRespectsCustomChecksAndOptOuts(t *testing.T) {
	for _, policy := range []string{"disable_checks: [ts-test]\n", "checks: [{id: project, command: 'make check'}]\n", "checks: &empty []\n", "checks: []\n"} {
		dir := t.TempDir()
		frozenFixture(t, dir, policy)
		mustWriteFile(t, filepath.Join(dir, "package.json"), `{"scripts":{"test":"touch launched"}}`)
		before, err := os.ReadFile(filepath.Join(dir, config.ConfigFileName))
		if err != nil {
			t.Fatal(err)
		}
		command(t, 0, "prepare", "--apply", "--offline", "--dir", dir)
		if raw, err := os.ReadFile(filepath.Join(dir, config.ConfigFileName)); err != nil || string(raw) != string(before) {
			t.Fatalf("changed custom policy: %s %v", raw, err)
		}
	}
}

func TestStarterPolicyOwnership(t *testing.T) {
	for _, tc := range []struct {
		name                                              string
		legacy, custom, disabled, duplicate, stale, wired bool
	}{
		{name: "unmodified legacy", legacy: true, wired: true},
		{name: "edited legacy", legacy: true, custom: true},
		{name: "managed", wired: true},
		{name: "explicit disable", disabled: true},
		{name: "unmarked duplicate", duplicate: true},
		{name: "removed starter marker", custom: true},
		{name: "stale lock", stale: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			command(t, 0, "init", "--dir", dir, "--ui", "on", "--offline")
			read := func() string {
				raw, err := os.ReadFile(filepath.Join(dir, config.ConfigFileName))
				if err != nil {
					t.Fatal(err)
				}
				return string(raw)
			}
			before := read()
			if tc.legacy || tc.custom {
				start := strings.Index(before, "# waypost:starter-checks")
				if start < 0 {
					t.Fatal("starter opt-out missing")
				}
				before = before[:start] + before[start+strings.IndexByte(before[start:], '\n')+1:]
				if tc.legacy {
					before = strings.Replace(before, "Waypost v1 project policy.", "Waypost v1 repository contract.", 1)
					before = strings.ReplaceAll(before, " # waypost:until-script", "")
					// Starters from before 0.6.2 always pinned preset 1.3.0.
					before = strings.Replace(before, "@1.5.0", "@1.3.0", 1)
				}
				if tc.custom {
					before += "# Manual policy\n"
				}
			}
			if tc.duplicate {
				before = strings.Replace(before, "- ts-test # waypost:until-script", "- ts-test # waypost:until-script\n    - ts-test", 1)
			}
			if tc.disabled {
				before = strings.Replace(before, "- ts-test # waypost:until-script", "- ts-test", 1)
			}
			if tc.stale {
				before += "# Later edit\n"
			}
			mustWriteFile(t, filepath.Join(dir, config.ConfigFileName), before)
			if !tc.stale {
				command(t, 0, "sync", "--apply", "--dir", dir, "--offline")
			}
			mustWriteFile(t, filepath.Join(dir, "package.json"), `{"scripts":{"test":"touch unexpected"}}`)
			apply := []string{"prepare", "--apply", "--offline", "--dir", dir, "--ui", "off"}
			if tc.stale {
				command(t, 1, apply...)
			} else {
				command(t, 0, apply...)
				command(t, 0, "sync", "--check", "--offline", "--dir", dir)
			}
			cfg := effectiveConfig(t, dir)
			if got := slices.ContainsFunc(cfg.Checks, func(c config.Check) bool { return c.ID == "ts-test" && c.Command == "npm test" }); got != tc.wired {
				t.Fatalf("wanted wired=%v, policy:\n%s", tc.wired, read())
			}
			if !tc.wired && read() != before {
				t.Fatalf("changed manually managed policy:\n%s", read())
			}
			if tc.wired {
				// An initially empty policy must still recognize a second wave of scripts.
				mustWriteFile(t, filepath.Join(dir, "package.json"), `{"scripts":{"test":"touch unexpected","types":"touch unexpected"}}`)
				command(t, 0, apply...)
				if !strings.Contains(read(), "npm run types") {
					t.Fatal(read())
				}
			}
		})
	}
}

func TestLatePolicyStaysQuietOnOwnerChoices(t *testing.T) {
	for _, policy := range []string{"disable_checks: [ts-test]\n", "checks: []\n", "extends: ./team.yaml\n"} {
		dir := t.TempDir()
		mustWriteFile(t, filepath.Join(dir, "team.yaml"), "schema_version: '1'\ndisable_checks: [ts-test]\n")
		frozenFixture(t, dir, policy)
		mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), preparationPointer)
		mustWriteFile(t, filepath.Join(dir, "package.json"), `{"scripts":{"test":"touch launched"}}`)
		for _, args := range [][]string{{"prepare", "--apply"}, {"doctor"}, {"context", "--changed"}, {"verify", "--format", "json"}, {"sync", "--check"}} {
			raw := command(t, 0, append(args, "--offline", "--dir", dir)...)
			if strings.Contains(string(raw), "Project checks missing") || strings.Contains(string(raw), "waypost-project-checks") {
				t.Errorf("%v gave inapplicable setup advice: %s", args, raw)
			}
		}
	}
}

func TestStarterFiltersAndIntegrity(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "tool.py"), "# helper")
	mustWriteFile(t, filepath.Join(dir, "tests", "not-python.ts"), "")
	for _, prefix := range []string{"a/b/c/d/e", ".private", "vendor", "node_modules", "dist", ".venv"} {
		mustWriteFile(t, filepath.Join(dir, prefix, "pytest.ini"), "[pytest]\n")
	}
	command(t, 0, "init", "--dir", dir, "--offline")
	if checks := effectiveConfig(t, dir).Checks; len(checks) > 0 {
		t.Errorf("unexpected tests: %v", checks)
	}
	other := t.TempDir()
	command(t, 0, "init", "--dir", other, "--offline")
	mustWriteFile(t, filepath.Join(other, "package.json"), "{")
	mustWriteFile(t, filepath.Join(other, "go.mod"), "module demo\n")
	command(t, 1, "prepare", "--apply", "--dir", other, "--offline")
	if len(effectiveConfig(t, other).Checks) > 0 {
		t.Fatal("partially rewrote invalid project")
	}
}

func TestLatePythonWorkflow(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "app.py"), "# module")
	command(t, 0, "init", "--ci", "--offline", "--dir", dir)
	mustWriteFile(t, filepath.Join(dir, "pytest.ini"), "[pytest]\n")
	command(t, 0, "prepare", "--apply", "--dir", dir, "--offline")
	raw, err := os.ReadFile(filepath.Join(dir, starterWorkflowPath))
	if err != nil || !strings.Contains(string(raw), "pip install pytest") {
		t.Fatalf("untouched workflow failed to gain pytest: %v", err)
	}
}

func TestMutedV1CheckIsVisibleAndNeverRuns(t *testing.T) {
	dir := t.TempDir()
	mustGit(t, dir, "init", "-b", "main")
	frozenFixture(t, dir, "checks: [{id: test, command: 'touch unexpected'}]\ndisable_checks: [test]\n")
	mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), preparationPointer)
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-qm", "existing v1 policy")
	mustWriteFile(t, filepath.Join(dir, "app.go"), "package app\n")
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-qm", "app")
	checkDoctor(t, dir, "WARN", "disable_checks")
	for _, mode := range []string{"local", "ci"} {
		raw := command(t, 0, "verify", "--dir", dir, "--mode", mode, "--all", "--offline", "--frozen", "--base", "HEAD~1", "--format", "json")
		var r verify.Receipt
		if err := json.Unmarshal(raw, &r); err != nil || r.Summary.Outcome != "WARN" || !strings.Contains(string(raw), "disable_checks") || r.Summary.ProjectChecks == nil || *r.Summary.ProjectChecks != 0 {
			t.Fatalf("%s did not report the muted check: %s", mode, raw)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "unexpected")); !os.IsNotExist(err) {
		t.Fatalf("muted check ran: %v", err)
	}
}

func TestStarterWorkspaceNamesAndPackageManagers(t *testing.T) {
	dir := t.TempDir()
	command(t, 0, "prepare", "--apply", "--dir", dir, "--offline")
	mustWriteFile(t, filepath.Join(dir, "package.json"), `{"packageManager":"pnpm@10.0.0"}`)
	mustWriteFile(t, filepath.Join(dir, "apps", "[id]", "package.json"), `{"scripts":{"test":"do not execute"}}`)
	mustWriteFile(t, filepath.Join(dir, "apps", "two", "package.json"), `{"packageManager":"bun@1.3.0","scripts":{"test":"do not execute"}}`)
	command(t, 0, "prepare", "--apply", "--dir", dir, "--offline")
	checks := effectiveConfig(t, dir).Checks
	if len(checks) != 2 || checks[0].Workdir != "apps/[id]" || checks[0].Command != "pnpm test" || checks[1].Command != "bun run test" ||
		!compmap.MatchAnyGlob(checks[0].Paths, "apps/[id]/server.ts") || compmap.MatchAnyGlob(checks[0].Paths, "apps/i/server.ts") {
		t.Fatalf("unexpected workspace runners: %+v", checks)
	}
}

func TestStarterWarnsWhenSourceHasNoRunner(t *testing.T) {
	for _, tc := range []struct {
		name, path, manifest, src string
		warn                      bool
	}{
		{"node", "package.json", `{"scripts":{"start":"node app.js"}}`, "app.js", true},
		{"python", "pyproject.toml", "[project]\nname='example'", "app.py", true},
		{"app", "package.json", `{"dependencies":{"next":"16"}}`, "page.tsx", true},
		{"requirements", "requirements.txt", "", "app.py", true},
		{"film", "package.json", `{"dependencies":{"remotion":"4","@remotion/renderer":"4"}}`, "short.tsx", false},
		{"metadata", "package.json", `{"private":true}`, "README.md", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mustWriteFile(t, filepath.Join(dir, tc.path), tc.manifest)
			mustWriteFile(t, filepath.Join(dir, tc.src), "")
			if tc.name == "app" {
				command(t, 0, "init", "--dir", dir, "--ui", "on", "--offline")
				if raw := command(t, 0, "sync", "--check", "--dir", dir, "--offline"); !strings.Contains(string(raw), "No project checks") {
					t.Fatalf("UI contract alone cannot test an application: %s", raw)
				}
				return
			}
			command(t, 0, "prepare", "--apply", "--dir", dir, "--offline")
			raw := command(t, 0, "verify", "--dir", dir, "--offline", "--format", "json")
			got := strings.Contains(string(raw), "No project checks")
			if got != tc.warn {
				t.Fatalf("wanted notice %v: %s", tc.warn, raw)
			}
		})
	}
}
