package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/verify"
	"gopkg.in/yaml.v3"
)

func editStarterChecks(t *testing.T, dir string, edit func(*config.Config)) {
	t.Helper()
	policy := filepath.Join(dir, config.ConfigFileName)
	data, err := os.ReadFile(policy)
	if err != nil {
		t.Fatal(err)
	}
	root, err := config.ParseBytes(data, config.ConfigFileName)
	if err != nil {
		t.Fatal(err)
	}
	edit(root)
	raw, err := yaml.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, policy, agentgov.StarterHeader+string(raw))
	command(t, 0, "sync", "--apply", "--dir", dir, "--offline")
}

func TestStarterDoesNotReassignOptOuts(t *testing.T) {
	for _, tc := range []struct {
		id, manifest, body string
	}{
		{"go-test", "go.mod", "module example.test/project\n"},
		{"go-test-2", "go.mod", "module example.test/project\n"},
		{"lint", "package.json", `{"scripts":{"lint":"exit 1"}}`},
		{"ts-test", "package.json", `{"scripts":{"test":"exit 1"}}`},
	} {
		t.Run(tc.id, func(t *testing.T) {
			dir := t.TempDir()
			mustGit(t, dir, "init", "-b", "main")
			apply := []string{"prepare", "--dir", dir, "--apply", "--offline"}
			command(t, 0, apply...)
			write := func(workspace string) {
				mustWriteFile(t, filepath.Join(dir, workspace, tc.manifest), tc.body)
				if tc.manifest == "go.mod" {
					mustWriteFile(t, filepath.Join(dir, workspace, "thing.go"), "package thing\n")
				}
			}
			if tc.id == "go-test-2" {
				write("api")
			}
			write("web")
			command(t, 0, apply...)
			editStarterChecks(t, dir, func(root *config.Config) {
				var found bool
				root.Checks = slices.DeleteFunc(root.Checks, func(c config.Check) bool {
					if c.Workdir == "web" && c.ID == tc.id {
						found = true
						return true
					}
					return false
				})
				if !found {
					t.Fatal("missing generated check")
				}
				root.DisableChecks = []string{tc.id}
			})
			mustGit(t, dir, "add", "-A")
			mustGit(t, dir, "commit", "-qm", "explicit local choice")
			write("auth")
			if tc.manifest == "go.mod" {
				mustWriteFile(t, filepath.Join(dir, "auth", "bad_test.go"), "package thing\nimport \"testing\"\nfunc TestBad(t *testing.T) { t.Fatal(\"failing new workspace\") }\n")
			}
			checkDoctor(t, dir, "WARN", "disable_checks")
			output := command(t, 0, apply...)
			if !strings.Contains(string(output), "disable_checks") {
				t.Fatalf("did not explain ambiguous workspace: %s", output)
			}
			cfg := effectiveConfig(t, dir)
			if !slices.Contains(cfg.DisableChecks, tc.id) {
				t.Fatal("lost explicit opt-out")
			}
			for _, c := range cfg.Checks {
				if c.Workdir != "api" && strings.HasPrefix(c.ID, strings.TrimSuffix(tc.id, "-2")) {
					t.Fatalf("reassigned disabled runner to %s as %s", c.Workdir, c.ID)
				}
			}
			if tc.manifest == "go.mod" && !slices.ContainsFunc(cfg.Checks, func(c config.Check) bool {
				return c.Workdir == "auth" && (c.ID == "go-vet-2" || c.ID == "go-vet-3")
			}) {
				t.Fatal("unrelated checks should still be added")
			}
			mustGit(t, dir, "add", "-A")
			mustGit(t, dir, "commit", "-qm", "added workspace")
			raw := command(t, 0, "verify", "--mode", "ci", "--dir", dir, "--offline", "--all", "--base", "HEAD~1", "--frozen", "--format", "json")
			var r verify.Receipt
			if json.Unmarshal(raw, &r) != nil || r.Summary.Outcome != "WARN" || !slices.ContainsFunc(r.Checks, func(c verify.CheckResult) bool {
				return c.ID == "waypost-project-checks" && c.Status == "WARN" && strings.Contains(c.Reason, "disable_checks")
			}) {
				t.Fatalf("verification silently passed: %s", raw)
			}
			command(t, 0, apply...)
			mustGit(t, dir, "diff", "--exit-code")
		})
	}
}

func TestStarterManualOptOutAlongsideDormantScript(t *testing.T) {
	dir := t.TempDir()
	command(t, 0, "init", "--preset", "app-ts", "--dir", dir, "--offline")
	policy := filepath.Join(dir, config.ConfigFileName)
	raw, err := os.ReadFile(policy)
	if err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, policy, strings.Replace(string(raw), "disable_checks:\n", "disable_checks:\n    - ts-test-2\n", 1))
	command(t, 0, "sync", "--apply", "--dir", dir, "--offline")
	mustWriteFile(t, filepath.Join(dir, "app", "package.json"), `{"scripts":{"test":"exit 1"}}`)
	checkDoctor(t, dir, "WARN", "ts-test-2")
	command(t, 0, "prepare", "--apply", "--dir", dir, "--offline")
	if checks := effectiveConfig(t, dir).Checks; len(checks) != 0 {
		t.Fatal(checks)
	}
}

func TestStarterLeavesNumberedCustomCommandsAlone(t *testing.T) {
	dir := t.TempDir()
	command(t, 0, "init", "--offline", "--dir", dir)
	editStarterChecks(t, dir, func(root *config.Config) {
		root.Checks = []config.Check{{ID: "e2e-1", Command: "make smoke"}, {ID: "e2e-2", Command: "make browser"}}
	})
	checkDoctor(t, dir, "PASS", "config")
}

func TestStarterWarnsWhenUnittestCannotRecurse(t *testing.T) {
	for _, sub := range []string{"", "apps/cli"} {
		dir := t.TempDir()
		write := func(file string) { mustWriteFile(t, filepath.Join(dir, sub, "tests", file), "# Python\n") }
		write("test_ok.py")
		write("unit/deeper/test_ignored.py")
		write("unit/deeper/__init__.py")
		command(t, 0, "init", "--offline", "--dir", dir)
		checkDoctor(t, dir, "WARN", "unit/__init__.py")
		write("unit/__init__.py")
		checkDoctor(t, dir, "PASS", "python3")
	}
}
