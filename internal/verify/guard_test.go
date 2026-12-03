package verify

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/guard"
	"github.com/Farzin312/waypost/internal/repoview"
)

func TestCIGuardTrustedFloor(t *testing.T) {
	const root = "schema_version: '1'\npolicy: {enforce_base_floor_in_ci: false}\n"
	const ratchet = "guard_policy: {mode: ratchet, baseline: policy/guard.json}\n"
	for _, name := range []string{"shrink", "expanded baseline", "disabled policy", "ignore paths", "immutable migration"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			gitBoundaryFixture(t, dir, "init", "-b", "main")
			writeBoundaryFixture(t, dir, config.ConfigFileName, root+ratchet)
			writeBoundaryFixture(t, dir, "app.js", "eval(input);\n")
			writeBoundaryFixture(t, dir, "migrations/001.sql", "CREATE TABLE item (id int);\n")
			recordGuardFixture(t, dir)
			writeBoundaryLock(t, dir)
			gitBoundaryFixture(t, dir, "add", ".")
			gitBoundaryFixture(t, dir, "commit", "-m", "trusted")
			gitBoundaryFixture(t, dir, "checkout", "-b", "feature")
			var want string
			switch name {
			case "shrink":
				writeBoundaryFixture(t, dir, "app.js", "const input = 1;\n")
				writeBoundaryFixture(t, dir, "migrations/002.sql", "ALTER TABLE item ADD COLUMN name text;\n")
				recordGuardFixture(t, dir)
			case "expanded baseline":
				writeBoundaryFixture(t, dir, "app.js", "eval(input);\neval(input);\n")
				recordGuardFixture(t, dir)
				want = "expands the trusted target baseline"
			case "disabled policy":
				writeBoundaryFixture(t, dir, config.ConfigFileName, root)
				want = "removes or downgrades guard_policy"
			case "ignore paths":
				writeBoundaryFixture(t, dir, config.ConfigFileName, root+"guard_policy: {mode: ratchet, baseline: policy/guard.json, ignore_paths: [app.js]}\n")
				writeBoundaryFixture(t, dir, "app.js", "eval(input);\neval(input);\n")
				want = "[unsafe_sink]"
			case "immutable migration":
				if err := os.Remove(filepath.Join(dir, "migrations/001.sql")); err != nil {
					t.Fatal(err)
				}
				want = "[immutable_migration]"
			}
			writeBoundaryLock(t, dir)
			gitBoundaryFixture(t, dir, "add", "-A")
			gitBoundaryFixture(t, dir, "commit", "-m", "candidate")
			r, err := Run(dir, Options{Mode: "ci", Base: "main", Frozen: true, Offline: true})
			if err != nil || !r.Policy.PolicyFloorEnforced {
				t.Fatalf("CI verify: %+v, %v", r, err)
			}
			for _, c := range r.Checks {
				if c.ID != config.GuardCheckID {
					continue
				}
				if !c.FromBaseFloor || !c.Required {
					t.Fatalf("guard missed floor: %+v", c)
				}
				if want == "" && (c.Status != StatusPass || !r.Policy.TrustBoundaryTriggered || !r.Policy.FullRepoEscalated) {
					t.Fatalf("shrink must pass and escalate: %+v, %+v", c, r.Policy)
				}
				if want != "" && (c.Status != StatusFail || !strings.Contains(c.OutputExcerpt, want) || r.Summary.Outcome != StatusFail) {
					t.Fatalf("guard must reject %s: %+v", want, c)
				}
				return
			}
			t.Fatalf("guard receipt missing: %+v", r.Checks)
		})
	}
}

func recordGuardFixture(t *testing.T, dir string) {
	t.Helper()
	view, err := repoview.Working(dir)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := guard.Analyze(view, &config.GuardPolicyConfig{Mode: "ratchet"}, nil).CurrentBaseline().Encode()
	if err != nil {
		t.Fatal(err)
	}
	writeBoundaryFixture(t, dir, "policy/guard.json", string(raw))
}
