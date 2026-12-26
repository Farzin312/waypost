package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/changeplan"
	"github.com/Farzin312/waypost/internal/cleanup"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/decisions"
)

func readTestFile(t *testing.T, elements ...string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(elements...))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestOutcomesCommand(t *testing.T) {
	t.Parallel()
	dir := decisionFixture(t, nil)
	run := func(code int, args ...string) string {
		t.Helper()
		return string(command(t, code, append(append([]string{"outcomes"}, args...), "--dir", dir)...))
	}
	if out := run(0); !strings.Contains(out, "optional") {
		t.Fatalf("empty list: %s", out)
	}
	policy := readTestFile(t, dir, ".waypost.yaml")
	add := []string{"add", "--kind", "failure", "--pattern", "stale-cache", "--scope", "api", "--scope", "web/**", "--summary", "The old page came back.", "--date", "2026-10-01"}
	if out := run(0, add...); !strings.Contains(out, "Added stale-cache-2026-10-01 to docs/decisions/outcomes.yaml") || !strings.Contains(out, "--review-after") {
		t.Fatalf("add: %s", out)
	}
	if out := run(0, append(add, "--remedy-kind", "check", "--remedy-ref", "cache-check")...); !strings.Contains(out, "stale-cache-2026-10-01-2") || strings.Contains(out, "--review-after") {
		t.Fatalf("second: %s", out)
	}
	for _, bad := range [][]string{
		append(add, "--id", "stale-cache-2026-10-01"), append(add, "--kind", "meh"), append(add, "--scope", "../x"), {"add"}, append(add, "extra"),
		{"close", "nobody", "--status", "retired"}, {"close", "stale-cache-2026-10-01"}, {"close", "stale-cache-2026-10-01", "--status", "open"}, {"close", "--status", "retired"},
		{"nonsense"}, {"list", "extra"}, {"list", "--format", "xml"},
	} {
		run(1, bad...)
	}
	if out := run(0, "close", "stale-cache-2026-10-01", "--status", "mechanized"); !strings.Contains(out, "--remedy-ref") {
		t.Fatalf("close without a check: %s", out)
	}
	open := decodeJSON[OutcomesOutput](t, []byte(run(0, "list", "--open", "--format", "json")))
	all := decodeJSON[OutcomesOutput](t, []byte(run(0, "--format", "json")))
	if len(open.Outcomes) != 1 || open.ClosedOmitted != 1 || len(all.Outcomes) != 2 || all.Outcomes[0].Status != "mechanized" {
		t.Fatalf("open %+v, all %+v", open, all)
	}
	if out := run(0, "list"); !strings.Contains(out, "failure stale-cache (medium impact): The old page came back. [check cache-check]") {
		t.Fatalf("text: %s", out)
	}
	if readTestFile(t, dir, ".waypost.yaml") != policy {
		t.Fatal("the policy changed")
	}
	if _, err := os.Stat(filepath.Join(dir, ".waypost.lock")); err == nil {
		t.Fatal("a lock appeared")
	}
	if status := runGitOutput(t, dir, "status", "--porcelain", "-uall"); status != "M api/a.go\n?? docs/decisions/outcomes.yaml" && strings.TrimSpace(status) != "M api/a.go\n?? docs/decisions/outcomes.yaml" {
		t.Fatalf("status %q", status)
	}
	rel := filepath.Join(dir, "docs/decisions/outcomes.yaml")
	mustWriteFile(t, rel, "outcomes: [")
	if out := run(1, add...); out != "" {
		t.Fatalf("edited a broken file: %s", out)
	}
	if out := run(0, "list"); !strings.Contains(out, "Unreadable docs/decisions/outcomes.yaml") {
		t.Fatalf("broken file: %s", out)
	}
	for _, args := range [][]string{{"context"}, {"context", "--changed"}, {"review"}, {"decisions"}} {
		command(t, 0, append(args, "--dir", dir)...)
	}
}

func TestOutcomesDoNotFollowLinks(t *testing.T) {
	t.Parallel()
	dir, outside := decisionFixture(t, nil), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "docs")); err != nil {
		t.Skip(err)
	}
	command(t, 1, "outcomes", "add", "--kind", "win", "--pattern", "a", "--scope", "api", "--summary", "S", "--dir", dir)
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("wrote outside: %v %v", entries, err)
	}
}

func outcomeText(id, pattern, remedy, status string) string {
	return fmt.Sprintf("  - {id: %s, date: 2026-10-01, kind: failure, pattern: %s, scope: [api], impact: low, summary: S, remedy_kind: %s, status: %s}\n", id, pattern, remedy, status)
}

const outcomesHead = "schema_version: \"1\"\noutcomes:\n"

func TestOutcomesAcross(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	repo := func(name, text string) string {
		dir := filepath.Join(root, name)
		mustWriteFile(t, filepath.Join(dir, decisions.OutcomesFile), text)
		mustGit(t, root, "init", "-q", "-b", "main", name)
		mustGit(t, dir, "add", ".")
		mustGit(t, dir, "commit", "-qm", "x")
		return dir
	}
	a := repo("a", outcomesHead+outcomeText("a1", "shared", "none", "open")+outcomeText("a2", "held", "none", "open")+outcomeText("a3", "gone", "none", "retired")+outcomeText("a4", "alone", "none", "open")+outcomeText("a5", "alone", "none", "open"))
	b := repo("b", outcomesHead+outcomeText("b1", "shared", "skill_edit", "open")+outcomeText("b2", "held", "check", "mechanized")+outcomeText("b3", "gone", "none", "open"))
	c := repo("c", outcomesHead+outcomeText("c1", "held", "none", "active"))
	broken := repo("broken", "outcomes: [")
	twin := filepath.Join(root, "twin")
	mustGit(t, a, "worktree", "add", "-q", twin)
	out := decodeJSON[AcrossOutput](t, command(t, 0, "outcomes", "across", a, twin, a+"/", b, c, broken, "--format", "json"))
	if len(out.Repositories) != 4 || len(out.Repositories[3].Diagnostics) != 1 {
		t.Fatalf("one repository was counted twice: %+v", out.Repositories)
	}
	if len(out.Patterns) != 2 || out.Patterns[0].Pattern != "held" || out.Patterns[0].Suggestion != suggestCore || out.Patterns[1].Pattern != "shared" || out.Patterns[1].Suggestion != suggestSkill {
		t.Fatalf("patterns: %+v", out.Patterns)
	}
	if text := string(command(t, 0, "outcomes", "across", a, b)); !strings.Contains(text, "- held in a, b. "+suggestSkill) {
		t.Fatalf("two repositories are not enough for core: %s", text)
	}
	command(t, 1, "outcomes", "across", a, twin)
	command(t, 1, "outcomes", "across", a, filepath.Join(root, "missing"))
	for _, dir := range []string{a, b, c, broken} {
		if status := runGitOutput(t, dir, "status", "--porcelain"); status != "" {
			t.Fatalf("across wrote to %s: %s", dir, status)
		}
	}
}

func TestOutcomesInContextAndReview(t *testing.T) {
	t.Parallel()
	dir := reviewFixture(t)
	text := outcomesHead
	for n := range 5 {
		text += outcomeText(fmt.Sprint("live-", n), "again", "none", "open")
	}
	text += outcomeText("held", "held", "check", "mechanized") + strings.Replace(outcomeText("other", "elsewhere", "none", "open"), "[api]", "[web]", 1)
	mustWriteFile(t, filepath.Join(dir, decisions.OutcomesFile), text)
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-qm", "outcomes")
	mustWriteFile(t, filepath.Join(dir, "api/api.go"), "package api\n\nvar X = 1\n")
	changed := decodeJSON[ContextChanged](t, command(t, 0, "context", "--changed", "--base", "HEAD", "--dir", dir, "--format", "json"))
	review := reviewJSON(t, dir, "--base", "HEAD")
	for name, got := range map[string][]decisions.Outcome{"context": changed.Outcomes, "review": review.Outcomes} {
		if len(got) != maxShownOutcomes || slices.ContainsFunc(got, func(o decisions.Outcome) bool { return o.Pattern != "again" }) {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if changed.Omitted["outcomes"] != 2 || review.Omitted["outcomes"] != 2 {
		t.Errorf("omitted: %v %v", changed.Omitted, review.Omitted)
	}
	if out := string(command(t, 0, "review", "--base", "HEAD", "--dir", dir)); !strings.Contains(out, "Learned here (+2 more)\n- failure again (low impact): S") {
		t.Errorf("review: %s", out)
	}
	if out := string(command(t, 0, "context", "--changed", "--base", "HEAD", "--dir", dir)); !strings.Contains(out, "Learned failure again (low impact): S") {
		t.Errorf("context: %s", out)
	}
}

func TestReviewContract(t *testing.T) {
	t.Parallel()
	dir := reviewFixture(t)
	clean := string(command(t, 0, "review", "--dir", dir))
	if out := reviewJSON(t, dir); out.Tier != "none" || out.Contract != nil || out.Agents != nil || strings.Contains(clean, "BLOCKER") {
		t.Fatalf("nothing to review: %+v\n%s", out, clean)
	}
	mustWriteFile(t, filepath.Join(dir, "api/api.go"), "package api\n\nvar X = 1\n")
	out := reviewJSON(t, dir)
	var classes []string
	for _, c := range out.Contract {
		classes = append(classes, c.Class)
	}
	if !slices.Equal(classes, []string{"BLOCKER", "INCOMPLETE", "DIRECTION_OR_TASTE"}) || !strings.Contains(out.Contract[2].Then, "never blocks") {
		t.Fatalf("contract: %+v", out.Contract)
	}
	if len(out.Agents) != 1 || !strings.Contains(out.Agents[0].Evidence, "the diff") || out.Skills[0].Evidence != "" {
		t.Fatalf("evidence: %+v", out.Agents)
	}
	text := string(command(t, 0, "review", "--dir", dir))
	if !strings.Contains(text, "- BLOCKER: ") || !strings.Contains(text, "  Give it the diff") {
		t.Fatalf("text: %s", text)
	}
}

func TestReviewersMatchTheirSubject(t *testing.T) {
	const skip = "Read-only reviewer. Skip for payments."
	for name, tc := range map[string]struct {
		id, description string
		tier            string
		paths, reasons  []string
		components      []string
		want            bool
	}{
		"general":                 {"code-reviewer", "Reviews a diff.", "focused", []string{"api/a.go"}, nil, nil, true},
		"plain name":              {"reviewer", "", "focused", []string{"api/a.go"}, nil, nil, true},
		"not a reviewer":          {"release-writer", "Writes notes about the api.", "deep", []string{"api/a.go"}, nil, nil, false},
		"subject in the path":     {"payment-auditor", "", "focused", []string{"src/payments/charge.ts"}, nil, nil, true},
		"subject in a component":  {"payment-auditor", "", "focused", []string{"src/x.ts"}, nil, []string{"payments-core"}, true},
		"another subject":         {"payment-auditor", "Checks money.", "deep", []string{"src/map/view.ts"}, nil, []string{"map"}, false},
		"words of the use":        {"trust-boundary-reviewer", "Use when replication or the directory service changes.", "focused", []string{"src/replication/a.cpp"}, nil, nil, true},
		"what it is not for":      {"trust-boundary-reviewer", skip, "focused", []string{"src/payments/a.ts"}, nil, nil, false},
		"trusted path":            {"trust-boundary-reviewer", skip, "deep", []string{"x"}, []string{"trust_path"}, nil, true},
		"security in a deep tier": {"security-reviewer", "Checks secrets.", "deep", []string{"src/map/view.ts"}, nil, nil, true},
		"security otherwise":      {"security-reviewer", "Checks secrets.", "focused", []string{"src/map/view.ts"}, nil, nil, false},
		"picture reviewer, code":  {"visual-critic", "Looks at the api.", "deep", []string{"api/a.go"}, nil, nil, false},
		"picture reviewer":        {"visual-critic", "", "focused", []string{"web/a.css"}, []string{"ui_surface"}, nil, true},
		"film reviewer, picture":  {"scene-continuity", "", "focused", []string{"web/a.css"}, []string{"ui_surface"}, nil, false},
		"film reviewer":           {"scene-continuity", "", "focused", []string{"cut.mp4"}, []string{"picture_surface"}, nil, true},
		"common folders":          {"docs-reviewer", "Reads the test pages.", "focused", []string{"docs/test/index.md"}, nil, nil, false},
	} {
		r := &ReviewOutput{Tier: tc.tier, DirectComponents: tc.components}
		for _, code := range tc.reasons {
			r.Reasons = append(r.Reasons, changeplan.ReviewReason{Code: code})
		}
		if got := r.reviews(tc.id, tc.description, tc.paths); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

func TestGrowthNamesTextThatMovedIntoEverySession(t *testing.T) {
	t.Parallel()
	dir := reviewFixture(t)
	rel := ".agents/skills/api-guide/references/x.md"
	mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), "# Rules\n")
	mustWriteFile(t, filepath.Join(dir, rel), "Weigh the anchor before the tide turns.\nStay.\n")
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-qm", "reference")
	mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), "# Rules\nWeigh the anchor before the tide turns.\n")
	mustWriteFile(t, filepath.Join(dir, rel), "Stay.\n")
	mustWriteFile(t, filepath.Join(dir, "api/api.go"), "package api\n\nvar X = 1\n")
	const want = "Words every session loads changed by +7"
	if out := string(command(t, 0, "skills", "--changed", "--base", "HEAD", "--dir", dir)); !strings.Contains(out, "Guidance changed by +0 words") || !strings.Contains(out, want) {
		t.Errorf("skills: %s", out)
	}
	if got := reviewJSON(t, dir, "--base", "HEAD").Guidance; !strings.Contains(got, want) {
		t.Errorf("review: %q", got)
	}
	mustWriteFile(t, filepath.Join(dir, rel), "Weigh the anchor before the tide turns.\nStay.\n"+strings.Repeat("word ", 260))
	if got := reviewJSON(t, dir, "--base", "HEAD").Guidance; !strings.Contains(got, "net_guidance_growth: 267 words") {
		t.Errorf("net growth: %q", got)
	}
}

func TestAmendedDecisionsAreLabelled(t *testing.T) {
	t.Parallel()
	dir := decisionFixture(t, map[string]string{
		"docs/decisions/0001-a.md": decisionFile("0001", "accepted", "api", "guard: api"),
		"docs/decisions/0023-b.md": decisionFile("0023", "accepted", "web", "amends: 0001"),
	})
	mustWriteFile(t, filepath.Join(dir, "api/a_test.go"), "package api\n")
	const label = "0001 (amended by 0023)"
	for _, args := range [][]string{{"context"}, {"context", "--changed"}, {"decisions"}, {"history"}} {
		if out := string(command(t, 0, append(args, "--dir", dir)...)); !strings.Contains(out, label) {
			t.Errorf("%v does not say it: %s", args, out)
		}
	}
	if out := string(command(t, 0, "decisions", "--dir", dir)); !strings.Contains(out, "amends: 0001") || !strings.Contains(out, "guard: api") {
		t.Errorf("metadata: %s", out)
	}
	if out := decodeJSON[ContextChanged](t, command(t, 0, "context", "--changed", "--dir", dir, "--format", "json")); len(out.Decisions) != 1 || !slices.Equal(out.Decisions[0].AmendedBy, []string{"0023"}) {
		t.Errorf("json: %+v", out.Decisions)
	}
	var b bytes.Buffer
	renderReview(&b, &ReviewOutput{Tier: "deep", Decisions: []reviewDecision{{ID: "0001", Title: "A", Path: "a.md", AmendedBy: []string{"0023"}}}})
	if !strings.Contains(b.String(), "- "+label+" A (a.md)") {
		t.Errorf("review: %s", b.String())
	}
}

func TestLegacyComponentsAreTagged(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	mustGit(t, dir, "init", "-b", "main")
	frozenFixture(t, dir, "components:\n  - {id: old, root: old, lifecycle: {stage: archive, review_after: '2020-01-01'}}\n  - {id: app, root: app, depends_on: [old]}\n")
	mustWriteFile(t, filepath.Join(dir, "old/x.ts"), "export const x = 1\n")
	mustWriteFile(t, filepath.Join(dir, "app/a.ts"), "import '../old/x'\n")
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-qm", "base")
	mustWriteFile(t, filepath.Join(dir, "old/x.ts"), "export const x = 2\n")
	for _, args := range [][]string{{"context"}, {"context", "--changed"}, {"review"}} {
		out := string(command(t, 0, append(args, "--dir", dir)...))
		if !strings.Contains(out, "old [LEGACY: archive]") || strings.Contains(out, "app [LEGACY") {
			t.Errorf("%v: %s", args, out)
		}
	}
	if out := decodeJSON[ContextChanged](t, command(t, 0, "context", "--changed", "--dir", dir, "--format", "json")); out.LegacyComponents["old"] != "archive" || len(out.LegacyComponents) != 1 {
		t.Errorf("json: %+v", out.LegacyComponents)
	}
	if out := string(command(t, 0, "graph", "--dir", dir)); !strings.Contains(out, "active component app imports old (archive)") {
		t.Errorf("graph: %s", out)
	}
	if out := string(command(t, 0, "outdated", "--offline", "--dir", dir)); !strings.Contains(out, "old") || strings.Contains(out, "No findings.") {
		t.Errorf("outdated: %s", out)
	}
}

func TestCleanupCommandOnlyReports(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	mustGit(t, dir, "init", "-b", "main")
	frozenFixture(t, dir, "components: [{id: old, root: old, lifecycle: {stage: archive, review_after: '2020-01-01'}}]\n")
	mustWriteFile(t, filepath.Join(dir, "old/x.ts"), "export const x = 1\n")
	mustWriteFile(t, filepath.Join(dir, ".gitignore"), ".next/\n")
	mustWriteFile(t, filepath.Join(dir, ".next/cache"), "12345")
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-qm", "base")
	for _, flag := range []string{"--apply", "--force", "--yes"} {
		command(t, 1, "cleanup", "--dir", dir, flag)
	}
	for _, args := range [][]string{{"--path", "/etc"}, {"--path", "../x"}, {"--local-dir", ".."}, {"--local-dir", "/tmp"}, {"--id", "nobody"}, {"--format", "xml"}, {"extra"}} {
		command(t, 1, append([]string{"cleanup", "--dir", dir}, args...)...)
	}
	before := runGitOutput(t, dir, "for-each-ref") + readTestFile(t, dir, ".waypost.lock")
	text := string(command(t, 0, "cleanup", "--dir", dir))
	for _, want := range []string{"nothing was changed", "ARCHIVE_TO_TAG component old (archive) · 1 files", "git tag -a", "Coverage gaps", "C++, Unreal assets"} {
		if !strings.Contains(text, want) {
			t.Errorf("misses %q: %s", want, text)
		}
	}
	text = string(command(t, 0, "cleanup", "--dir", dir, "--local-dir", ".next"))
	if !strings.Contains(text, "ASK_OWNER local dir .next · 1 files, 5 B") || !strings.Contains(text, "Questions for the owner") || strings.Contains(text, "component old") {
		t.Errorf("local folder: %s", text)
	}
	out := decodeJSON[cleanup.Report](t, command(t, 0, "cleanup", "--dir", dir, "--id", "old", "--format", "json"))
	if out.SchemaVersion != "1" || len(out.Candidates) != 1 || out.Candidates[0].Disposition != cleanup.ArchiveToTag {
		t.Errorf("json: %+v", out)
	}
	if after := runGitOutput(t, dir, "for-each-ref") + readTestFile(t, dir, ".waypost.lock"); after != before || runGitOutput(t, dir, "status", "--porcelain") != "" {
		t.Error("cleanup changed the repository")
	}
}

func TestNewPolicyFieldsSchemaConformance(t *testing.T) {
	t.Parallel()
	schema := loadJSONSchema(t, filepath.Join("..", "..", "schemas", "waypost.v1.schema.json"))
	const policy = `schema_version: "1"
agents_policy: {mode: ratchet, max_always_words: 2000, max_guidance_words: 20000, max_agent_words: 1200}
rules: [{id: r, kind: crutch, summary: S, why_needed: W, drop_when: D}]
skills: [{id: s, source: repo, kind: crutch, why_needed: W, drop_when: D}]
agents: [{id: a, kind: crutch, purpose: context-isolation, why_needed: W, drop_when: D}]
components: [{id: old, root: old, lifecycle: {stage: archive, archive_tag: old-v1, review_after: "2026-01-01", keep_reason: K, delete_when: D, decision: "0003"}}]
`
	for name, tc := range map[string]struct {
		old, new string
		valid    bool
	}{
		"all of them":   {"", "", true},
		"zero words":    {"max_always_words: 2000", "max_always_words: 0", false},
		"unknown stage": {"stage: archive", "stage: gone", false},
		"unknown field": {"stage: archive", "stage: archive, owner: me", false},
		"long note":     {"drop_when: D", "drop_when: " + strings.Repeat("x", 241), false},
	} {
		text := policy
		if tc.old != "" {
			text = strings.Replace(policy, tc.old, tc.new, 1)
		}
		file := filepath.Join(t.TempDir(), "policy.yaml")
		mustWriteFile(t, file, text)
		errs := validateAgainstSchema(schema, yamlFileToJSONGeneric(t, file), "policy")
		_, err := config.ParseBytes([]byte(text), "policy.yaml")
		if (len(errs) == 0) != tc.valid || (err == nil) != tc.valid {
			t.Errorf("%s: schema %v, loader %v", name, errs, err)
		}
	}
}

func TestNewListsStayInsideTheContextBudget(t *testing.T) {
	long := strings.Repeat("<", 240)
	c := ContextChanged{Omitted: map[string]int{}, LegacyComponents: map[string]string{}}
	r := &ReviewOutput{Tier: "deep", Contract: reviewContract(true), Omitted: map[string]int{}, Guidance: strings.Repeat("<", 640)}
	for n := range 100 {
		id := fmt.Sprint("component-", n)
		c.Impact.DirectComponents = append(c.Impact.DirectComponents, id)
		c.LegacyComponents[id] = "archive"
		c.AffectedPaths = append(c.AffectedPaths, long)
	}
	for range maxShownOutcomes {
		o := decisions.Outcome{Summary: long, Cost: long[:120], RemedyRef: long[:120], Scope: slices.Repeat([]string{long[:120]}, 5)}
		c.Outcomes, r.Outcomes = append(c.Outcomes, o), append(r.Outcomes, o)
	}
	for range maxReviewAgents {
		r.Agents = append(r.Agents, reviewDefinition{Description: long, Evidence: long})
	}
	c.bound()
	raw, err := json.Marshal(c)
	if err != nil || len(raw)+1 > changedContextBytes {
		t.Fatalf("context: %d bytes, %v", len(raw), err)
	}
	for id := range c.LegacyComponents {
		if !slices.Contains(c.Impact.DirectComponents, id) {
			t.Fatalf("a tag for %s, which is not listed", id)
		}
	}
	if raw, err = r.bound(); err != nil || len(raw) > reviewBytes || len(r.Contract) != 3 {
		t.Fatalf("review: %d bytes, %v", len(raw), err)
	}
}
