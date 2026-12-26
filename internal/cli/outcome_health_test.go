package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/decisions"
)

// A lesson whose guard is gone must be visible wherever someone looks.
func TestBrokenOutcomesSurfaceInEveryCommand(t *testing.T) {
	dir := newFixture(t)
	entry := func(id, date, pattern, scope, remedy, ref, status string) string {
		return "  - {id: " + id + ", date: " + date + ", kind: failure, pattern: " + pattern + ", scope: [" + scope + "], impact: low, summary: S, remedy_kind: " + remedy + ", remedy_ref: \"" + ref + "\", status: " + status + "}\n"
	}
	mustWriteFile(t, filepath.Join(dir, decisions.OutcomesFile), outcomesHead+
		entry("lost", "2026-10-01", "lost-guard", "api", "check", "cache-check", "mechanized")+
		entry("typo", "2026-10-01", "typo", "srcc/typo", "none", "", "open")+
		entry("held", "2026-10-01", "again", "api", "check", "api/a.go", "mechanized")+
		entry("back", "2026-10-02", "again", "api", "none", "", "open"))
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-qm", "outcomes")
	mustWriteFile(t, filepath.Join(dir, "api/a.go"), "package a\n\nvar x = 1\n")
	for _, args := range [][]string{{"sync", "--offline"}, {"doctor", "--offline"}} {
		out := string(command(t, 0, append(args, "--dir", dir)...))
		for _, code := range []string{"outcome_remedy_missing", "outcome_scope_unmatched", "outcome_regressed"} {
			if !strings.Contains(out, code) {
				t.Errorf("%s hides %s:\n%s", args[0], code, out)
			}
		}
	}
	if out := string(command(t, 0, "outdated", "--offline", "--dir", dir)); !strings.Contains(out, "cache-check") {
		t.Errorf("outdated hides the missing guard:\n%s", out)
	}
	r := reviewJSON(t, dir)
	if len(r.Outcomes) > 3 || !strings.Contains(r.NextRemedy, "restore") {
		t.Errorf("review: %d outcomes, next remedy %q", len(r.Outcomes), r.NextRemedy)
	}
}
