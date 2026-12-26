package verify

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/config"
)

func retirementPolicy(mode, extra string) string {
	return fmt.Sprintf(`schema_version: '1'
policy: {require_frozen_lock_in_ci: true}
components: [{id: app, root: .}]
retirements:
  - {id: old-tool, retired: Old Tool, replaced_by: New Tool, mode: %s, match: {literals: [old tool]}%s}
`, mode, extra)
}

const noRetirements = "schema_version: '1'\npolicy: {require_frozen_lock_in_ci: true}\ncomponents: [{id: app, root: .}]\n"

func record(id, status, extra string) string {
	return "---\nid: " + id + "\nstatus: " + status + "\n" + extra + "\n---\n# R\n"
}

func commitTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, text := range files {
		if text == "" {
			if err := os.Remove(filepath.Join(dir, rel)); err != nil {
				t.Fatal(err)
			}
			continue
		}
		writeBoundaryFixture(t, dir, rel, text)
	}
	writeBoundaryLock(t, dir)
	gitBoundaryFixture(t, dir, "add", "-A")
	gitBoundaryFixture(t, dir, "commit", "-q", "--allow-empty", "-m", "x")
}

func stalenessCheck(r *Receipt) *CheckResult {
	for i := range r.Checks {
		if r.Checks[i].ID == config.StalenessCheckID {
			return &r.Checks[i]
		}
	}
	return nil
}

func TestStalenessInCI(t *testing.T) {
	const adr2, adr3 = "docs/decisions/0002-a.md", "docs/decisions/0003-b.md"
	padding := strings.Repeat("Words that keep the rename similar.\n", 20)
	for name, tc := range map[string]struct {
		base, head map[string]string
		status     string // "" when no check runs
		text       string // in the excerpt
		tampering  bool
	}{
		"nothing declared": {map[string]string{".waypost.yaml": noRetirements, "AGENTS.md": "old tool\n"}, map[string]string{"AGENTS.md": "old tool\nold tool\n"}, "", "", false},
		"clean":            {map[string]string{".waypost.yaml": retirementPolicy("enforce", "")}, map[string]string{"AGENTS.md": "New Tool, not old tool.\n"}, StatusPass, "", false},
		"warn":             {map[string]string{".waypost.yaml": retirementPolicy("warn", "")}, map[string]string{"AGENTS.md": "old tool\n"}, StatusWarn, "AGENTS.md:1 mentions Old Tool once; use New Tool", false},
		"ratchet, old":     {map[string]string{".waypost.yaml": retirementPolicy("ratchet", ""), "AGENTS.md": "old tool\n"}, map[string]string{"AGENTS.md": "x\n\nold tool\n"}, StatusWarn, "AGENTS.md:3", false},
		"ratchet, more":    {map[string]string{".waypost.yaml": retirementPolicy("ratchet", ""), "AGENTS.md": "old tool\n"}, map[string]string{"AGENTS.md": "old tool\n\nold tool\n"}, StatusFail, "up from 1", false},
		"ratchet, renamed": {map[string]string{".waypost.yaml": retirementPolicy("ratchet", ""), ".agents/a.md": "old tool\n" + padding}, map[string]string{".agents/a.md": "", ".agents/b.md": "old tool\n" + padding}, StatusWarn, ".agents/b.md:1", false},
		"ratchet, new entry over old text": {map[string]string{".waypost.yaml": noRetirements, "AGENTS.md": "old tool\n"}, map[string]string{".waypost.yaml": retirementPolicy("ratchet", "")},
			StatusWarn, "AGENTS.md:1", false},
		"enforce": {map[string]string{".waypost.yaml": retirementPolicy("enforce", ""), "AGENTS.md": "old tool\n"}, map[string]string{"x.txt": "x\n"}, StatusFail, "AGENTS.md:1", false},
		"removed": {map[string]string{".waypost.yaml": retirementPolicy("enforce", "")}, map[string]string{".waypost.yaml": noRetirements}, StatusFail, "PR weakens retirement old-tool: it is removed", true},
		"lowered": {map[string]string{".waypost.yaml": retirementPolicy("enforce", "")}, map[string]string{".waypost.yaml": retirementPolicy("warn", "")},
			StatusFail, "lowers mode from enforce to warn", true},
		"allowed": {map[string]string{".waypost.yaml": retirementPolicy("ratchet", "")}, map[string]string{".waypost.yaml": retirementPolicy("ratchet", ", allow: [AGENTS.md]"), "AGENTS.md": "old tool\n"},
			StatusFail, "widens allow", true},
		// The old replacement text still decides, so it cannot be used as an excuse.
		"replacement reworded": {map[string]string{".waypost.yaml": retirementPolicy("enforce", "")},
			map[string]string{".waypost.yaml": strings.ReplaceAll(retirementPolicy("enforce", ""), "New Tool", "old"), "AGENTS.md": "old tool\n"}, StatusFail, "AGENTS.md:1", true},
		"replacement widened": {map[string]string{".waypost.yaml": retirementPolicy("enforce", "")},
			map[string]string{".waypost.yaml": strings.ReplaceAll(retirementPolicy("enforce", ""), "New Tool", "the")}, StatusFail, "excuses more text through replaced_by", true},
		"replacement added": {map[string]string{".waypost.yaml": strings.ReplaceAll(retirementPolicy("ratchet", ""), "replaced_by: New Tool, ", "")},
			map[string]string{".waypost.yaml": retirementPolicy("ratchet", "")}, StatusFail, "excuses more text through replaced_by", true},
		"replacement widened, decision superseded": {map[string]string{".waypost.yaml": retirementPolicy("enforce", ", decision: '0002'"), adr2: record("0002", "accepted", "")},
			map[string]string{".waypost.yaml": strings.ReplaceAll(retirementPolicy("enforce", ", decision: '0003'"), "New Tool", "Next Tool"), adr2: record("0002", "superseded by 0003", ""), adr3: record("0003", "accepted", "")}, StatusPass, "", false},
		"removed, was a warning": {map[string]string{".waypost.yaml": retirementPolicy("warn", "")}, map[string]string{".waypost.yaml": noRetirements}, "", "", false},
		"removed, decision superseded": {map[string]string{".waypost.yaml": retirementPolicy("enforce", ", decision: '0002'"), adr2: record("0002", "accepted", "")},
			map[string]string{".waypost.yaml": noRetirements, "AGENTS.md": "old tool\n", adr2: record("0002", "superseded by 0003", ""), adr3: record("0003", "accepted", "supersedes: 0002")}, StatusPass, "", false},
		"removed, decision superseded long ago": {map[string]string{".waypost.yaml": retirementPolicy("enforce", ", decision: '0002'"), adr2: record("0002", "superseded by 0003", ""), adr3: record("0003", "accepted", "supersedes: 0002")},
			map[string]string{".waypost.yaml": noRetirements}, StatusFail, "is removed", true},
		"removed, decision superseded for a part": {map[string]string{".waypost.yaml": retirementPolicy("enforce", ", decision: '0002'"), adr2: record("0002", "accepted", "")},
			map[string]string{".waypost.yaml": noRetirements, adr2: record("0002", "superseded for layout only", "")}, StatusFail, "is removed", true},
		"removed, decision superseded by nothing": {map[string]string{".waypost.yaml": retirementPolicy("enforce", ", decision: '0002'"), adr2: record("0002", "accepted", "")},
			map[string]string{".waypost.yaml": noRetirements, adr2: record("0002", "superseded", "")}, StatusFail, "is removed", true},
		"not searched": {map[string]string{".waypost.yaml": retirementPolicy("enforce", "")}, map[string]string{"AGENTS.md": strings.Repeat("x", 16<<20+1)}, StatusFail, "retirement_scan_skipped", false},
		"removed, decision stands": {map[string]string{".waypost.yaml": retirementPolicy("enforce", ", decision: '0002'"), adr2: record("0002", "accepted", "")},
			map[string]string{".waypost.yaml": noRetirements}, StatusFail, "is removed", true},
		"decisions only": {map[string]string{".waypost.yaml": noRetirements}, map[string]string{adr2: record("0002", "accepted", ""), adr3: record("0003", "accepted", "supersedes: 0002")},
			StatusWarn, "decision_supersession_conflict", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			gitBoundaryFixture(t, dir, "init", "-q", "-b", "main")
			commitTree(t, dir, tc.base)
			commitTree(t, dir, tc.head)
			receipt, err := Run(dir, Options{Mode: "ci", Base: "HEAD^", Offline: true})
			if err != nil {
				t.Fatal(err)
			}
			check := stalenessCheck(receipt)
			if tc.status == "" {
				if check != nil {
					t.Fatalf("unexpected check: %+v", check)
				}
				return
			}
			if check == nil || check.Status != tc.status || !strings.Contains(check.OutputExcerpt, tc.text) {
				t.Fatalf("want %s with %q, got %+v; preflight %q", tc.status, tc.text, check, receipt.Policy.PreflightFailures)
			}
			if got := len(receipt.Policy.TamperingFindings) > 0; got != tc.tampering {
				t.Errorf("tampering %q", receipt.Policy.TamperingFindings)
			}
			if failed := receipt.Summary.Outcome == StatusFail; failed != (tc.status == StatusFail) {
				t.Errorf("outcome %s, preflight %q", receipt.Summary.Outcome, receipt.Policy.PreflightFailures)
			}
		})
	}
}

// A branch that started before the target gained a retirement does not remove it.
func TestStaleBranchDoesNotWeakenARetirement(t *testing.T) {
	dir := t.TempDir()
	gitBoundaryFixture(t, dir, "init", "-q", "-b", "main")
	commitTree(t, dir, map[string]string{".waypost.yaml": noRetirements, "AGENTS.md": "old tool\n"})
	gitBoundaryFixture(t, dir, "checkout", "-q", "-b", "feature")
	commitTree(t, dir, map[string]string{"a.txt": "a\n"})
	gitBoundaryFixture(t, dir, "checkout", "-q", "main")
	commitTree(t, dir, map[string]string{".waypost.yaml": retirementPolicy("ratchet", "")})
	gitBoundaryFixture(t, dir, "checkout", "-q", "feature")
	receipt, err := Run(dir, Options{Mode: "ci", Base: "main", Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	check := stalenessCheck(receipt)
	if check == nil || check.Status != StatusWarn || !check.FromBaseFloor || len(receipt.Policy.TamperingFindings) != 0 {
		t.Errorf("%+v, tampering %q", check, receipt.Policy.TamperingFindings)
	}
}

func TestLocalRatchetNeedsABase(t *testing.T) {
	dir := t.TempDir()
	gitBoundaryFixture(t, dir, "init", "-q", "-b", "trunk-without-default")
	writeBoundaryFixture(t, dir, ".waypost.yaml", retirementPolicy("ratchet", ""))
	writeBoundaryFixture(t, dir, "AGENTS.md", "old tool\n")
	receipt, err := Run(dir, Options{Mode: "local", Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	if check := stalenessCheck(receipt); check == nil || check.Status != StatusWarn {
		t.Errorf("%+v", check)
	}
	commitTree(t, dir, map[string]string{"AGENTS.md": "x\n"})
	writeBoundaryFixture(t, dir, "AGENTS.md", "old tool\n")
	if receipt, err = Run(dir, Options{Mode: "local", Base: "HEAD", Offline: true}); err != nil {
		t.Fatal(err)
	}
	if check := stalenessCheck(receipt); check == nil || check.Status != StatusFail {
		t.Errorf("%+v", check)
	}
}
