package cli

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/decisions"
)

func TestReviewOutcomeFollowsOnlyTheAffectedChange(t *testing.T) {
	dir := reviewFixture(t)
	const question = "Can a reader tell a delayed answer from an empty one?"
	entries := outcomesHead
	for _, id := range []string{"a", "b", "c"} {
		entries += strings.Replace(outcomeText(id, "late", "none", "open"), "impact: low", "impact: high", 1)
	}
	entries += strings.Replace(outcomeText("other", "wrong-scope", "review", "active"), "[api]", "[web]", 1)
	mustWriteFile(t, filepath.Join(dir, decisions.OutcomesFile), entries)
	command(t, 0, "outcomes", "add", "--dir", dir, "--id", "slow", "--kind", "failure", "--scope", "api/api.go", "--pattern", "slow-reply", "--summary", question, "--impact", "low", "--remedy-kind", "review", "--remedy-ref", "skill:api-guide", "--status", "active")
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-qm", "local checks")
	if got := reviewJSON(t, dir); got.Tier != "none" {
		t.Fatalf("empty diff: %+v", got)
	}
	mustWriteFile(t, filepath.Join(dir, "api/api_test.go"), "package api\n\nvar y = 1\n")
	if got := reviewJSON(t, dir); got.Tier != "none" {
		t.Fatalf("unrelated test: %+v", got)
	}
	mustWriteFile(t, filepath.Join(dir, "api/api.go"), "package api\n\nvar x = 1\n")
	before := snapshot(t, dir)
	got := reviewJSON(t, dir)
	if got.Tier != "focused" || !slices.Equal(codes(got), []string{"review_outcome"}) || got.MaxPasses != 2 ||
		len(got.Outcomes) != 3 || got.Outcomes[0].ID != "slow" || got.Omitted["outcomes"] != 1 || contextTier(t, dir) != "focused" {
		t.Fatalf("tested change should still get the scoped question: %+v", got)
	}
	for _, args := range [][]string{{"review"}, {"context", "--changed"}, {"skills", "route", "--brief", "api/api.go"}} {
		out := string(command(t, 0, append(args, "--dir", dir)...))
		for _, want := range []string{question, "skill:api-guide", "late", "failed 3 times"} {
			if !strings.Contains(out, want) || strings.Contains(out, "wrong-scope") {
				t.Errorf("%v missing %q or used unrelated evidence: %s", args, want, out)
			}
		}
	}
	if out := string(command(t, 0, "skills", "route", "--dir", dir, "--expect", "auto-api", "api/api.go", "--format", "json")); strings.Contains(out, question) || strings.Contains(out, "slow-reply") {
		t.Error(out)
	}
	sameTree(t, dir, before)
	command(t, 1, "outcomes", "close", "slow", "--dir", dir, "--status", "mechanized")
	command(t, 1, "outcomes", "close", "slow", "--dir", dir, "--status", "mechanized", "--remedy-ref", "skill:api-guide")
	command(t, 0, "outcomes", "close", "slow", "--dir", dir, "--status", "mechanized", "--remedy-ref", "api/api_test.go")
	if got := reviewJSON(t, dir); slices.Contains(codes(got), "review_outcome") || slices.ContainsFunc(got.Outcomes, func(o decisions.Outcome) bool { return o.ID == "slow" }) {
		t.Fatalf("closed check still routed: %+v", got)
	}
}

func TestReviewLearningIsExplicitAndPrivate(t *testing.T) {
	dir := reviewFixture(t)
	args := []string{"outcomes", "add", "--dir", dir, "--scope", "api", "--kind", "failure", "--pattern", "format", "--summary", "Check the units.", "--remedy-kind", "review"}
	for _, bad := range [][]string{{"--kind", "win"}, {"--status", "mechanized"}, {"--summary", "password=sample-secret-value"}, {"--remedy-ref", "Bearer example-token"}, {"--summary", "Authorization: Basic a2V5OmRlbW8="}, {"--summary", "https://demo:fake-password@example.org"}} {
		command(t, 1, append(args, bad...)...)
	}
	mustWriteFile(t, filepath.Join(dir, "api/api.go"), "package api\n\nvar x = 1\n")
	before := snapshot(t, dir)
	out := reviewJSON(t, dir)
	if !strings.Contains(out.LoopRule, "pattern") || !strings.Contains(out.LoopRule, "--remedy-kind review") || !strings.Contains(out.LoopRule, "source") {
		t.Fatal(out.LoopRule)
	}
	sameTree(t, dir, before)
}

func TestAcrossRequiresSharedEvidence(t *testing.T) {
	var dirs []string
	for _, name := range []string{"a", "b", "c"} {
		dir := filepath.Join(t.TempDir(), name)
		mustWriteFile(t, filepath.Join(dir, ".agents/agents/audit.md"), "Auditor")
		entries := outcomesHead + strings.Replace(sharedOutcome(name+"-alias", "alias", "check", "mechanized"), "scope:", "remedy_ref: audit, scope:", 1) + outcomeText(name, "private", "check", "mechanized") +
			sharedOutcome(name+"-bare", "bare", "none", "mechanized") +
			sharedOutcome(name+"-human", "human", "review", "active")
		if name == "c" {
			entries += outcomeText("unshared", "human", "check", "mechanized")
		}
		mustWriteFile(t, filepath.Join(dir, decisions.OutcomesFile), entries)
		dirs = append(dirs, dir)
	}
	raw := command(t, 0, append([]string{"outcomes", "across", "--format", "json"}, dirs...)...)
	got := decodeJSON[AcrossOutput](t, raw)
	if len(got.Patterns) != 3 || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "unshared") {
		t.Fatalf("%s", raw)
	}
	for _, p := range got.Patterns {
		if p.Suggestion == suggestCore || p.Mechanical {
			t.Fatalf("no referenced guard: %+v", p)
		}
	}
}

func sharedOutcome(id, pattern, kind, status string) string {
	return strings.Replace(outcomeText(id, pattern, kind, status), "scope:", "portability: shared, scope:", 1)
}

func TestOutcomeTextHandlesProseAndSensitiveValues(t *testing.T) {
	dir := reviewFixture(t)
	for _, summary := range []string{"Refresh bearer token-rotation failed after deploy.", "API token: cross-origin-refresh raced with logout.", "Check bearer v1.2 migration.", "Bearer tokens expired after a deploy.", "The bearer of a guest pass saw admin pages.", "Reset password: users got no email.", "API token: refresh raced with logout."} {
		command(t, 0, "outcomes", "add", "--kind", "failure", "--scope", "api", "--pattern", "bad-session", "--dir", dir, "--summary", summary)
		if !strings.Contains(string(command(t, 0, "outcomes", "list", "--dir", dir)), summary) {
			t.Fatalf("changed prose: %s", summary)
		}
	}
	secret := "example-value"
	text := outcomesHead + strings.Replace(outcomeText("manual", "reset", "review", "active"), "summary: S", "summary: password="+secret+", remedy_ref: token="+secret+".txt, review_after: 2020-01-01", 1) +
		strings.Replace(outcomeText("bad", "typo", "none", "open"), "[api]", "[../password="+secret+"]", 1) + outcomeText("valid", "finishing", "review", "open")
	mustWriteFile(t, filepath.Join(dir, decisions.OutcomesFile), text)
	mustWriteFile(t, filepath.Join(dir, "api/api.go"), "package api\nvar x = 1\n")
	for _, args := range [][]string{{"outcomes", "list"}, {"sync", "--offline"}, {"outdated", "--offline"}, {"context", "--changed"}, {"review"}, {"skills", "route", "--brief", "api/api.go"}} {
		raw := command(t, 0, append(args, "--dir", dir, "--format", "json")...)
		if strings.Contains(string(raw), secret) {
			t.Errorf("%v exposed an outcome value", args)
		}
	}
	raw := command(t, 0, "outcomes", "across", dir, t.TempDir(), "--format", "json")
	if strings.Contains(string(raw), secret) {
		t.Fatal("diagnostic leaked in comparison")
	}
	if r := reviewJSON(t, dir); len(r.Outcomes) != 1 || r.Outcomes[0].ID != "valid" || len(r.CoverageGaps) == 0 {
		t.Fatalf("not isolated: %+v", r)
	}
}

func TestGuidanceAloneIsNotAGuard(t *testing.T) {
	dir := reviewFixture(t)
	args := []string{"outcomes", "add", "--dir", dir, "--scope", "api", "--kind", "failure", "--id", "one", "--pattern", "unit", "--summary", "Check units.", "--remedy-kind", "check"}
	for _, ref := range []string{"./.agents/skills/api-guide/SKILL.md", "SKILL:api-guide", ", skill:api-guide", "api-guide", "AGENTS.md"} {
		command(t, 1, append(args, "--status", "mechanized", "--remedy-ref", ref)...)
	}
	command(t, 0, args...)
	closeArgs := []string{"outcomes", "close", "one", "--dir", dir, "--status", "mechanized", "--remedy-ref"}
	command(t, 1, append(closeArgs, "api-guide")...)
	command(t, 1, append(closeArgs, "agent:api-auditor, skill:api-guide")...)
	command(t, 0, append(closeArgs, "skill:api-guide, api/api_test.go")...)
}
