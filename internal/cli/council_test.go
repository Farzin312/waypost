package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/lockfile"
	"github.com/Farzin312/waypost/internal/upgrade"
)

const managedVerifyLine = "- Run `waypost verify` before reporting completion. Policy lives in `.waypost.yaml` and `.waypost.lock`."

// councilFixture is a 1.3.0 project with the given AGENTS.md ("" for none).
func councilFixture(t *testing.T, agents string) (dir string, read func(string) string) {
	t.Helper()
	dir = t.TempDir()
	mustWriteFile(t, filepath.Join(dir, config.ConfigFileName), "schema_version: '1'\nextends: 'builtin:base@1.3.0' # mine\n")
	command(t, 0, "upgrade", "--dir", dir, "--apply", "--offline")
	if agents != "" {
		mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), agents)
	}
	return dir, func(rel string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
}

func councilUpgrade(dir string, extra ...string) []string {
	return append([]string{"upgrade", "--dir", dir, "--to", "builtin:base@1.4.0", "--offline"}, extra...)
}

func TestUpgradeAddsCouncilRuleAndPointer(t *testing.T) {
	const (
		head = "# Mine\n\nRun `waypost verify` my way.\n\n"
		tail = "\n## After\n\n- Run `waypost verify` outside too\n"
	)
	block := func(council string) string {
		return agentsBeginMarker + "\n## Waypost Contract\n\n" + preparationPointer + "\n- Custom line I added\n" +
			council + managedVerifyLine + "\n- Another custom line\n" + agentsEndMarker + "\n"
	}
	before, after := head+block("")+tail, head+block(councilPointer+"\n"+reviewPointer+"\n")+tail
	dir, read := councilFixture(t, before)
	files := []string{config.ConfigFileName, lockfile.LockFileName, "AGENTS.md"}
	snapshot := func() (out []string) {
		for _, rel := range files {
			out = append(out, read(rel))
		}
		return out
	}

	original := snapshot()
	for _, args := range [][]string{councilUpgrade(dir), councilUpgrade(dir, "--dry-run"), councilUpgrade(dir, "--format", "json")} {
		out := string(command(t, 0, args...))
		if !strings.Contains(out, "pending pointer block refresh") {
			t.Fatalf("preview hides the AGENTS.md change: %s", out)
		}
		if !slices.Equal(original, snapshot()) {
			t.Fatalf("%v changed files", args)
		}
	}

	var plan struct {
		upgrade.Plan
		AgentsMD string `json:"agents_md"`
	}
	if err := json.Unmarshal(command(t, 0, councilUpgrade(dir, "--apply", "--format", "json")...), &plan); err != nil ||
		!plan.Applied || !slices.Contains(plan.AddedRules, "consequential-fork-council (invariant)") ||
		len(plan.Warnings) != 0 || !strings.HasPrefix(plan.AgentsMD, "updated pointer block") {
		t.Fatalf("apply: %+v, %v", plan, err)
	}
	if got := read(config.ConfigFileName); got != strings.Replace(original[0], "@1.3.0", "@1.4.0", 1) {
		t.Fatalf("policy: %s", got)
	}
	if got := read(lockfile.LockFileName); !strings.Contains(got, "builtin:base@1.4.0") {
		t.Fatalf("lock: %s", got)
	}
	if got := read("AGENTS.md"); got != after {
		t.Fatalf("pointer:\n%s", got)
	}
	if !slices.ContainsFunc(effectiveConfig(t, dir).Rules, func(r config.Rule) bool {
		return r.ID == "consequential-fork-council" && r.Kind == "invariant"
	}) {
		t.Fatal("council rule is not effective")
	}

	applied := snapshot()
	for _, args := range [][]string{
		councilUpgrade(dir, "--apply"),
		{"prepare", "--dir", dir, "--apply", "--offline"},
		{"prepare", "--dir", dir, "--apply", "--offline"},
		councilUpgrade(dir, "--apply"),
	} {
		command(t, 0, args...)
		if !slices.Equal(applied, snapshot()) {
			t.Fatalf("%v is not idempotent:\n%s", args, read("AGENTS.md"))
		}
	}
	command(t, 0, "verify", "--dir", dir, "--frozen", "--all", "--offline")
}

func TestUpgradeLeavesUnmanagedAgentsFilesAlone(t *testing.T) {
	for _, tc := range []struct{ name, agents, warning string }{
		{"absent", "", ""},
		{"custom", "# Mine\n\nRun waypost prepare.\n", ""},
		{"broken markers", agentsBeginMarker + "\n" + preparationPointer + "\n", "ambiguous Waypost markers"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, read := councilFixture(t, tc.agents)
			var plan upgrade.Plan
			if err := json.Unmarshal(command(t, 0, councilUpgrade(dir, "--apply", "--format", "json")...), &plan); err != nil || !plan.Applied {
				t.Fatalf("apply: %+v, %v", plan, err)
			}
			if got := strings.Join(plan.Warnings, "\n"); tc.warning == "" && got != "" || !strings.Contains(got, tc.warning) {
				t.Fatalf("warnings: %q", got)
			}
			if tc.agents == "" {
				if _, err := os.Lstat(filepath.Join(dir, "AGENTS.md")); !os.IsNotExist(err) {
					t.Fatalf("created AGENTS.md: %v", err)
				}
			} else if got := read("AGENTS.md"); got != tc.agents {
				t.Fatalf("changed AGENTS.md: %s", got)
			}
		})
	}

	t.Run("symlink", func(t *testing.T) {
		dir, read := councilFixture(t, "")
		shared := agentsBeginMarker + "\n" + preparationPointer + "\n" + agentsEndMarker + "\n"
		mustWriteFile(t, filepath.Join(dir, "SHARED.md"), shared)
		if err := os.Symlink("SHARED.md", filepath.Join(dir, "AGENTS.md")); err != nil {
			t.Skip("symlinks unavailable:", err)
		}
		if out := string(command(t, 0, councilUpgrade(dir, "--apply")...)); strings.Contains(out, "AGENTS.md") {
			t.Fatalf("reported a linked file: %s", out)
		}
		if target, err := os.Readlink(filepath.Join(dir, "AGENTS.md")); err != nil || target != "SHARED.md" || read("SHARED.md") != shared {
			t.Fatalf("changed the link or its target: %q, %v", target, err)
		}
	})
}

func TestCouncilPointerPlacement(t *testing.T) {
	for _, tc := range []struct{ name, before, after string }{
		{"before customized verify bullet", "\n- Mine\n- Always run `waypost verify --all`.\n", "\n- Mine\n" + councilPointer + "\n- Always run `waypost verify --all`.\n"},
		{"prose mention is not a bullet", "\nRun `waypost verify` daily.\n", "\nRun `waypost verify` daily.\n" + councilPointer + "\n"},
		{"no final newline", "\n- Mine", "\n- Mine\n" + councilPointer + "\n"},
		{"crlf", "\r\n- Mine\r\n" + managedVerifyLine + "\r\n", "\r\n- Mine\r\n" + councilPointer + "\r\n" + managedVerifyLine + "\r\n"},
		{"present", "\n" + councilPointer + "\n", "\n" + councilPointer + "\n"},
		{"reworded", "\n- Weigh independent\n  perspectives first.\n", "\n- Weigh independent\n  perspectives first.\n"},
		{"other phrase", "\n- Ask me on consequential multi-option forks.\n", "\n- Ask me on consequential multi-option forks.\n"},
	} {
		if got := withCouncilPointer(tc.before); got != tc.after {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.after)
		}
	}
}

func TestReviewPointerPlacement(t *testing.T) {
	for _, tc := range []struct{ name, before, after string }{
		{"beside council, before verify", "\n- Mine\n" + councilPointer + "\n" + managedVerifyLine + "\n", "\n- Mine\n" + councilPointer + "\n" + reviewPointer + "\n" + managedVerifyLine + "\n"},
		{"no verify bullet or final newline", "\n- Mine", "\n- Mine\n" + reviewPointer + "\n"},
		{"crlf", "\r\n- Mine\r\n" + managedVerifyLine + "\r\n", "\r\n- Mine\r\n" + reviewPointer + "\r\n" + managedVerifyLine + "\r\n"},
		{"present", "\n" + reviewPointer + "\n", "\n" + reviewPointer + "\n"},
		{"reworded", "\n- Always start with `waypost\n  review --base main`.\n", "\n- Always start with `waypost\n  review --base main`.\n"},
	} {
		if got := withReviewPointer(tc.before); got != tc.after {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.after)
		}
	}
}
