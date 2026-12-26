package syncer

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"testing"

	"github.com/Farzin312/waypost/internal/config"
)

func TestTestPathKnowsEveryLanguage(t *testing.T) {
	for rel, want := range map[string]bool{
		"native/lake-test.cpp": true, "native/lake_test.cpp": true, "tools/canon-check.py": true, "tools/canon_check.py": true, "tools/ship-check.sh": true,
		"tools/check.sh": true, "tools/test_lake.py": true, "tools/lake_test.py": true, "a/b_test.go": true, "web/a.test.ts": true, "web/a.spec.tsx": true,
		"tests/data.json": true, "Source/Tests/Lake.cpp": true, "web/__tests__/a.js": true,
		"native/lake.cpp": false, "tools/checkout.py": false, "src/latest.py": false, "src/contest_data.go": false, "docs/ship-check.md": false, "tests/README.md": false,
		"src/attestation.sh": false, "src/check.go/x.txt": false,
	} {
		if got := testPath(rel); got != want {
			t.Errorf("%s is %v, want %v", rel, got, want)
		}
	}
}

func syncRepo(t *testing.T, policy string) (dir string, commit func(subject string, files ...string)) {
	dir = t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.test", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	syncWrite(t, dir, config.ConfigFileName, "schema_version: '1'\n"+policy)
	n := 0
	return dir, func(subject string, files ...string) {
		t.Helper()
		for _, rel := range files {
			n++
			syncWrite(t, dir, rel, fmt.Sprintf("# %s %d\n", subject, n))
		}
		git("add", ".")
		git("commit", "-q", "-m", subject)
	}
}

func TestGuidanceChurn(t *testing.T) {
	dir, commit := syncRepo(t, "")
	churn := func() []string {
		t.Helper()
		report, err := Run(dir, Options{Offline: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range report.Items {
			if item.Kind == "guidance_churn" && item.Actionable() {
				t.Fatalf("churn blocks: %+v", item)
			}
		}
		return subjectsOf(report, "guidance_churn")
	}
	commit("policy", "readme.txt")
	for range guidanceChurnCount - 1 {
		commit("docs: reword", "AGENTS.md", ".agents/skills/a/references/x.md")
	}
	if got := churn(); len(got) != 0 {
		t.Fatalf("below the threshold: %q", got)
	}
	commit("docs: reword", "AGENTS.md")
	if got := churn(); !slices.Equal(got, []string{"AGENTS.md"}) {
		t.Fatalf("%q", got)
	}
	commit("test: hold the rule", "AGENTS.md", "tools/rule_check.py")
	if got := churn(); len(got) != 0 {
		t.Fatalf("a check came with it: %q", got)
	}
}

// A kind that sync does not know is blocking, so every new one is listed here.
func TestNewFindingsNeverBlock(t *testing.T) {
	dir, commit := syncRepo(t, `components:
  - {id: old, root: old, lifecycle: {stage: archive, review_after: '2020-01-01'}}
  - {id: app, root: app, depends_on: [old]}
`)
	syncWrite(t, dir, "old/a.ts", "export const a = 1\n")
	syncWrite(t, dir, "app/a.ts", "export const a = 1\n")
	syncWrite(t, dir, "docs/decisions/0001-a.md", "---\nid: 0001\nstatus: accepted\nguard: gone\n---\n# A\n")
	syncWrite(t, dir, "docs/decisions/0002-b.md", "---\nid: 0002\nstatus: accepted\namends: [0001, 0099]\n---\n# B\n")
	outcomes := "schema_version: '1'\noutcomes:\n  - {id: broken}\n"
	for n := range 31 {
		outcomes += fmt.Sprintf("  - {id: o-%d, date: 2020-01-01, kind: failure, pattern: again, scope: [app], impact: low, summary: S, remedy_kind: none, status: open, review_after: 2020-02-01}\n", n)
	}
	for _, o := range []string{
		"{id: held, date: 2020-01-01, kind: failure, pattern: back, scope: [app], impact: low, summary: S, remedy_kind: check, remedy_ref: 'check:gone', status: mechanized}",
		"{id: fails, date: 2020-02-01, kind: failure, pattern: back, scope: [srcc/typo], impact: low, summary: S, remedy_kind: none, status: open}",
	} {
		outcomes += "  - " + o + "\n"
	}
	syncWrite(t, dir, "docs/decisions/outcomes.yaml", outcomes)
	syncWrite(t, dir, "AGENTS.md", "Follow ADR-0001.\n\n<!-- waypost:crutch id=a review_after=2020-01-01 drop_when=x -->\n<!-- waypost:crutch id=b -->\n")
	commit("all of it")
	report, err := Run(dir, Options{Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]bool)
	for _, item := range report.Items {
		seen[item.Kind] = true
		if item.Actionable() && item.Kind != "lock_stale" {
			t.Errorf("blocks: %+v", item)
		}
	}
	for _, kind := range []string{"decision_guard_missing", "decision_amends_missing", "outcomes_unreadable", "recurring_outcome", "outcome_review_due", "outcome_bloat",
		"outcome_remedy_missing", "outcome_regressed", "outcome_scope_unmatched",
		"legacy_review_due", "expired_inline_crutch", "invalid_inline_crutch"} {
		if !seen[kind] {
			t.Errorf("sync does not report %s: %v", kind, seen)
		}
	}
}
