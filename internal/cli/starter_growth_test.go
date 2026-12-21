package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/verify"
)

func TestStarterKeepsWorkspaceIDsAcrossInsertions(t *testing.T) {
	for _, next := range []string{"services/api", "."} {
		t.Run(next, func(t *testing.T) {
			dir := t.TempDir()
			mustGit(t, dir, "init", "-b", "main")
			prepare := []string{"prepare", "--apply", "--dir", dir, "--offline"}
			command(t, 0, prepare...)
			module := func(where, name string, fail bool) {
				mustWriteFile(t, filepath.Join(dir, where, "go.mod"), "module example.test/"+name+"\n\ngo 1.23\n")
				body := "package example\nimport \"testing\"\nfunc TestWorks(t *testing.T) {"
				if fail {
					body += "t.Fatal(\"required failure\")"
				}
				mustWriteFile(t, filepath.Join(dir, where, "app_test.go"), body+"}\n")
			}
			module("services/web", "web", false)
			command(t, 0, prepare...)
			commit := func() {
				mustGit(t, dir, "add", "-A")
				mustGit(t, dir, "commit", "-qm", "new workspace")
			}
			commit()
			module(next, "api", true)
			commit()
			checkDoctor(t, dir, "WARN", "go-test-2")
			command(t, 0, prepare...)
			checks := effectiveConfig(t, dir).Checks
			if len(checks) != 4 || checks[1].ID != "go-test" || checks[1].Workdir != "services/web" ||
				checks[3].ID != "go-test-2" || checks[3].Workdir != strings.TrimPrefix(next, ".") {
				t.Fatalf("unexpected check ownership: %+v", checks)
			}
			commit()
			command(t, 0, prepare...)
			mustGit(t, dir, "diff", "--exit-code")
			raw := command(t, 1, "verify", "--mode", "ci", "--dir", dir, "--frozen", "--all", "--base", "HEAD~1", "--offline", "--format", "json")
			var r verify.Receipt
			if json.Unmarshal(raw, &r) != nil || !slices.ContainsFunc(r.Checks, func(c verify.CheckResult) bool {
				return c.ID == "go-test-2" && c.Status == "FAIL" && strings.Contains(c.OutputExcerpt, "required failure")
			}) {
				t.Fatalf("new test did not run: %s", raw)
			}
		})
	}
}

func TestStarterRecognizesNestedPythonAndRuff(t *testing.T) {
	dir := t.TempDir()
	cmd := []string{"prepare", "--apply", "--dir", dir, "--offline", "--ci"}
	command(t, 0, cmd...)
	mustWriteFile(t, filepath.Join(dir, "requirements.txt"), "")
	mustWriteFile(t, filepath.Join(dir, "app.py"), "# code")
	mustWriteFile(t, filepath.Join(dir, "tests/unit/__init__.py"), "")
	mustWriteFile(t, filepath.Join(dir, "tests/unit/test_example.py"), "import unittest\nclass Example(unittest.TestCase):\n    def test_failure(self):\n        self.fail('required failure')\n")
	command(t, 0, cmd...)
	checks := effectiveConfig(t, dir).Checks
	if len(checks) != 1 || checks[0].ID != "python-test" || checks[0].Command != "python3 -m unittest discover -s tests" {
		t.Fatalf("nested test: %+v", checks)
	}
	mustWriteFile(t, filepath.Join(dir, "ruff.toml"), "line-length = 88\n")
	command(t, 0, cmd...)
	if !slices.ContainsFunc(effectiveConfig(t, dir).Checks, func(c config.Check) bool { return c.ID == "ruff" }) {
		t.Fatal("missing Ruff check")
	}
	for _, f := range []string{"ruff.toml", ".ruff.toml"} {
		other := t.TempDir()
		mustWriteFile(t, filepath.Join(other, f), "")
		mustWriteFile(t, filepath.Join(other, "app.py"), "# python")
		command(t, 0, "init", "--dir", other, "--offline")
		if checks := effectiveConfig(t, other).Checks; len(checks) != 1 || checks[0].ID != "ruff" {
			t.Fatalf("%s: %+v", f, checks)
		}
	}
}

func TestStarterRespectsInheritedCheckAndFlagsRunnerDrift(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "CMakeLists.txt"), "")
	cmd := []string{"prepare", "--apply", "--dir", dir, "--offline"}
	command(t, 0, cmd...)
	mustWriteFile(t, filepath.Join(dir, "package.json"), `{"scripts":{"test":"exit 1"}}`)
	command(t, 0, cmd...)
	for _, id := range []string{"python-validators", "ts-test"} {
		if !slices.ContainsFunc(effectiveConfig(t, dir).Checks, func(c config.Check) bool { return c.ID == id }) {
			t.Fatalf("missing %q", id)
		}
	}
	before, err := os.ReadFile(filepath.Join(dir, config.ConfigFileName))
	if err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(dir, "package.json"), `{"packageManager":"pnpm@10","scripts":{"test":"exit 1","typecheck":"exit 1"}}`)
	got := command(t, 0, cmd...)
	if !strings.Contains(string(got), "no longer matches") {
		t.Fatalf("missing runner drift warning: %s", got)
	}
	if after, err := os.ReadFile(filepath.Join(dir, config.ConfigFileName)); err != nil || string(before) != string(after) {
		t.Fatal("changed a configured runner")
	}
}

// Captured from 0.6.0 prepare --apply followed by prepare --apply --ui on.
// The old sync editor appended checks last, unlike a fresh UI starter.
func TestLegacyStarterWithLaterUI(t *testing.T) {
	raw, err := os.ReadFile("testdata/legacy-base-with-ui.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, edit := range []string{"", "# user-owned\n"} {
		dir := t.TempDir()
		policy := string(raw) + edit
		file := filepath.Join(dir, config.ConfigFileName)
		mustWriteFile(t, file, policy)
		command(t, 0, "sync", "--apply", "--dir", dir, "--offline")
		mustWriteFile(t, filepath.Join(dir, "package.json"), `{"scripts":{"test":"exit 1"}}`)
		command(t, 0, "prepare", "--apply", "--dir", dir, "--offline", "--ui", "off")
		after, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if edit == "" {
			if !strings.Contains(string(after), "npm test") || !strings.Contains(string(after), "# waypost:starter-checks") {
				t.Fatalf("did not migrate an unchanged legacy UI upgrade: %s", after)
			}
		} else if string(after) != policy {
			t.Fatalf("changed a manually edited legacy policy: %s", after)
		}
	}
}

func TestStarterWarnsOnReplacedWorkspace(t *testing.T) {
	dir := t.TempDir()
	cmd := []string{"prepare", "--apply", "--dir", dir, "--offline"}
	command(t, 0, cmd...)
	mustWriteFile(t, filepath.Join(dir, "web", "go.mod"), "module example.test/web\n")
	command(t, 0, cmd...)
	if err := os.Rename(filepath.Join(dir, "web"), filepath.Join(dir, "api")); err != nil {
		t.Fatal(err)
	}
	checkDoctor(t, dir, "FAIL", "no longer matches") // The old directory is gone, so verify would fail too.
	raw := command(t, 0, cmd...)
	if !strings.Contains(string(raw), "no longer matches") || len(effectiveConfig(t, dir).Checks) != 2 {
		t.Fatalf("expected a warning without rewriting existing runners: %s", raw)
	}
}

func TestInitRefusesMalformedFirstManifest(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "package.json"), "{")
	command(t, 1, "init", "--dir", dir, "--offline", "--ci")
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 || files[0].Name() != "package.json" {
		t.Fatalf("partial initialization: %v %v", files, err)
	}
}
