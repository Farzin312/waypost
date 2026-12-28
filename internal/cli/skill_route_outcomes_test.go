package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/decisions"
)

func TestRouteBeforeEditing(t *testing.T) {
	dir := newFixture(t)
	command(t, 0, "skills", "new", "site-copy", "--dir", dir, "--apply")
	entries := outcomesHead + outcomeText("closed", "closed", "check", "mechanized")
	entries += outcomeText("old", "old", "none", "retired")
	entries += strings.Replace(outcomeText("else", "else", "none", "open"), "[api]", "[web]", 1)
	for _, id := range []string{"d", "c", "b", "a"} {
		entries += outcomeText("issue-"+id, "recurring", "trial", "active")
	}
	entries += strings.NewReplacer("[api]", "[api/new.go]", "impact: low", "impact: high").Replace(
		outcomeText("future", "planned", "none", "open"))
	mustWriteFile(t, filepath.Join(dir, decisions.OutcomesFile), entries)
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-qm", "history")
	before := snapshot(t, dir)
	run := func(exit int, args ...string) string {
		t.Helper()
		return string(command(t, exit, append([]string{"skills", "route", "--offline", "--dir", dir}, args...)...))
	}
	full := run(0, "api/new.go")
	for _, s := range []string{"PREVIEW", "selected  (none)", "failure planned", "issue-a", "2 more"} {
		if !strings.Contains(full, s) {
			t.Fatalf("expected %q in clean-tree preview:\n%s", s, full)
		}
	}
	type result struct {
		Status string
		Cases  []struct {
			Outcomes []decisions.Outcome
			Omitted  int `json:"outcomes_omitted"`
			Rejected []any
		}
	}
	got := decodeJSON[result](t, []byte(run(0, "--brief", "api/new.go", "--format", "json")))
	c := got.Cases[0]
	if got.Status != "PREVIEW" || c.Omitted != 2 || len(c.Outcomes) != 3 || c.Outcomes[0].ID != "future" ||
		c.Outcomes[1].ID != "issue-a" || c.Outcomes[2].ID != "issue-b" || len(c.Rejected) != 0 {
		t.Fatalf("unexpected route before editing: %+v", got)
	}
	if out := run(0, "web/a.go", "--brief"); !strings.Contains(out, "failure else") ||
		strings.Contains(out, "left out  agent:") || strings.Contains(out, "site-copy") || strings.Contains(out, "issue-") {
		t.Fatalf("brief view pulled in unrelated history or entries: %s", out)
	}
	if out := run(0, "other.go"); !strings.Contains(out, "PREVIEW") || strings.Contains(out, "Learned") {
		t.Fatalf("unrelated preview: %s", out)
	}
	// Assertions must not leak incident text into CI or lose the reason for failure.
	if out := run(1, "api/new.go", "--brief", "--expect", "site-copy"); !strings.Contains(out, "on-demand") ||
		strings.Contains(out, "recurring") || strings.Contains(out, "PREVIEW") {
		t.Fatalf("bad failure message: %s", out)
	}
	check := decodeJSON[result](t, []byte(run(0, "--forbid", "site-copy", "api/new.go", "--format", "json")))
	if check.Status != "PASS" || len(check.Cases[0].Outcomes) != 0 {
		t.Fatalf("unexpected assertion output: %+v", check)
	}
	sameTree(t, dir, before)
}

func TestRouteWarnsOnDamagedLedger(t *testing.T) {
	dir := newFixture(t)
	mustWriteFile(t, filepath.Join(dir, decisions.OutcomesFile), "outcomes: [")
	out := string(command(t, 0, "skills", "route", "--dir", dir, "api/a.go", "--brief"))
	if !strings.Contains(out, "WARN") || !strings.Contains(out, "outcomes") || !strings.Contains(out, "PREVIEW") {
		t.Fatalf("damaged outcome log: %s", out)
	}
}

func TestRouteKeepsMissingGuardAndLimitsVisible(t *testing.T) {
	dir := newFixture(t)
	debt := strings.Replace(outcomeText("gone", "stale-cache", "check", "mechanized"),
		"summary: S", "summary: Old, remedy_ref: check:gone", 1)
	mustWriteFile(t, filepath.Join(dir, decisions.OutcomesFile), outcomesHead+debt)
	out := string(command(t, 0, "skills", "route", "--brief", "api/a.go", "--dir", dir))
	if !strings.Contains(out, "check:gone") || strings.Contains(out, "Learned") {
		t.Fatalf("missing guard gets a warning, closed history stays out: %s", out)
	}
	if text := string(command(t, 0, "skills", "route", "web/a.go", "--dir", dir)); strings.Contains(text, "check:gone") {
		t.Fatalf("irrelevant warning: %s", text)
	}
}

func TestRoutePointerRespectsExistingGuidance(t *testing.T) {
	for _, end := range []string{"\n", "\r\n"} {
		dir := t.TempDir()
		prefix := previousContextPointer + end + agentsBeginMarker + end + preparationPointer + end
		suffix := end + councilPointer + end + reviewPointer + end + agentsEndMarker + end
		for _, line := range []string{previousContextPointer, previousContextPointer + " Keep my custom line."} {
			mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), prefix+line+suffix)
			if _, err := refreshAgentsPointer(dir, true); err != nil {
				t.Fatal(err)
			}
			want := line
			if line == previousContextPointer {
				want = contextPointer
			}
			if got := readTestFile(t, dir, "AGENTS.md"); got != prefix+want+suffix {
				t.Fatalf("altered the wrong line: %q", got)
			}
			if state, err := refreshAgentsPointer(dir, false); err != nil || state != "unchanged" {
				t.Fatalf("second refresh: %q %v", state, err)
			}
		}
	}
}

func TestRouteBriefPreservesSelectionAndBudgetFailures(t *testing.T) {
	dir := newFixture(t)
	frozenFixture(t, dir, `agents_policy: {mode: enforce, max_auto_entries: 1}
skills:
  - {id: api-errors, source: repo, kind: invariant, trigger: auto, paths: ["api/**"]}
  - {id: api-storage, source: repo, kind: invariant, trigger: auto, paths: ["api/**"]}
`)
	for name, description := range map[string]string{
		"api-errors":  "Use when mapping response errors. Skip when migrating stored values.",
		"api-storage": "Use when migrating database tables. Skip when writing error messages.",
	} {
		mustWriteFile(t, filepath.Join(dir, ".agents/skills", name, "SKILL.md"),
			"---\nname: "+name+"\ndescription: "+description+"\n---\nCheck the contract.\n")
	}
	mustGit(t, dir, "add", "-A")
	before := snapshot(t, dir)
	report := decodeJSON[routeReport](t, command(t, 0, "skills", "route", "api/a.go", "--brief", "--dir", dir, "--format", "json"))
	c := report.Cases[0]
	if report.Status != "PREVIEW" || len(c.Selected) != 1 || len(c.Selected[0].Paths) != 0 || c.Selected[0].Path == "" ||
		len(c.Rejected) != 1 || c.Rejected[0].Reason != "budget_omitted" {
		t.Fatalf("brief route: %+v", report)
	}
	sameTree(t, dir, before)
}
