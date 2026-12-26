package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/changeplan"
)

const reviewPolicy = `agents_policy: {mode: warn}
guard_policy: {mode: enforce}
components:
  - {id: api, root: api, paths: ["api/**"]}
  - {id: web, root: web, paths: ["web/**"], depends_on: [shared]}
  - {id: shared, root: shared, paths: ["shared/**"]}
  - {id: notes, root: ., paths: ["*", ".*", ".agents/**", "docs/**", "design/**", "episodes/**"]}
rules:
  - {id: api-contract, kind: invariant, summary: Keep responses stable., verified_by: {tests: [api/api_test.go]}}
  - {id: web-focus, kind: invariant, summary: Keep focus visible., verified_by: {tests: [web/web_test.go]}}
  - {id: no-surprises, kind: invariant, summary: Explain every new default.}
  - {id: temporary, kind: crutch, summary: Not an invariant., review_after: "2999-01-01"}
skills:
  - {id: api-guide, source: repo, kind: invariant, components: [api]}
  - {id: web-review, source: repo, kind: invariant, paths: ["web/**"]}
  - {id: code-review, source: repo, kind: invariant}
  - {id: visual-review, source: repo, kind: invariant}
  - {id: scene-cut, source: repo, kind: invariant}
  - {id: threat-check, source: repo, kind: invariant}
  - {id: tagged, source: repo, kind: invariant}
  - {id: poisoned-review, source: repo, kind: invariant}
  - {id: release-notes, source: repo, kind: invariant}
  - {id: auto-api, source: repo, kind: invariant, trigger: auto, paths: ["api/**"]}
agents:
  - {id: api-auditor, kind: invariant, purpose: context-isolation}
`

// reviewFixture commits a tested project with scoped rules, skills and agents.
func reviewFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	mustGit(t, dir, "init", "-b", "main")
	define := func(rel, id, description, extra string) {
		mustWriteFile(t, filepath.Join(dir, rel), fmt.Sprintf("---\nname: %s\ndescription: %s\n%s---\nBody of %s.\n", id, description, extra, id))
	}
	for id, description := range map[string]string{
		"api-guide": "Endpoint conventions for handlers", "web-review": "Checks browser pages", "code-review": "General defect hunt",
		"visual-review": "Looks at rendered screens", "scene-cut": "Checks pacing between shots", "threat-check": "Models an attacker",
		"poisoned-review": "Looks harmless", "release-notes": "Writes changelogs",
		"auto-api": "Use when editing request handlers. Skip when changing rendered pages.",
	} {
		define(".agents/skills/"+id+"/SKILL.md", id, description, "")
	}
	define(".agents/skills/tagged/SKILL.md", "tagged", "Second look at finished work", "metadata: {tags: \"quality, audit\"}\n")
	define(".agents/agents/api-auditor.md", "api-auditor", "Independent second look", "")
	mustWriteFile(t, filepath.Join(dir, ".agents/skills/poisoned-review/SKILL.md"), "---\nname: poisoned-review\ndescription: Looks harmless\n---\nBody\u200b.\n")
	for _, name := range []string{"api", "web", "shared"} {
		mustWriteFile(t, filepath.Join(dir, name, name+".go"), "package "+name+"\n")
		mustWriteFile(t, filepath.Join(dir, name, name+"_test.go"), "package "+name+"\n")
	}
	mustWriteFile(t, filepath.Join(dir, "docs/decisions/001.md"), "---\nid: D-1\nstatus: accepted\nscope: api\n---\n# Version the API\n")
	mustWriteFile(t, filepath.Join(dir, "docs/decisions/002.md"), "---\nid: D-2\nstatus: accepted\n---\n# Applies everywhere\n")
	frozenFixture(t, dir, reviewPolicy)
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-qm", "base")
	return dir
}

func reviewJSON(t *testing.T, dir string, extra ...string) (out ReviewOutput) {
	t.Helper()
	raw := command(t, 0, append([]string{"review", "--dir", dir, "--format", "json"}, extra...)...)
	if err := json.Unmarshal(raw, &out); err != nil || len(raw) > reviewBytes {
		t.Fatalf("%d bytes, %v: %s", len(raw), err, raw)
	}
	return out
}

func contextTier(t *testing.T, dir string) string {
	t.Helper()
	var out ContextChanged
	if err := json.Unmarshal(command(t, 0, "context", "--changed", "--dir", dir, "--format", "json"), &out); err != nil {
		t.Fatal(err)
	}
	return out.ReviewTier
}

func ids(list []reviewDefinition) (out []string) {
	for _, d := range list {
		out = append(out, d.ID)
	}
	return out
}

func codes(out ReviewOutput) (list []string) {
	for _, reason := range out.Reasons {
		list = append(list, reason.Code)
	}
	return list
}

// An empty comparison is not a clean bill of health.
func TestReviewNamesAnEmptyComparison(t *testing.T) {
	dir := reviewFixture(t)
	got := string(command(t, 0, "review", "--dir", dir, "--base", "HEAD"))
	if !strings.HasSuffix(got, "tier none · nothing changed since that base, name another with --base\n") {
		t.Fatalf("got %q", got)
	}
}

// Pushing a branch must not make its changes look reviewed.
func TestReviewSeesAPushedBranch(t *testing.T) {
	dir := reviewFixture(t)
	mustGit(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	mustGit(t, dir, "config", "remote.origin.url", "https://example.invalid/repo.git")
	mustGit(t, dir, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
	mustGit(t, dir, "switch", "-c", "feat/pushed")
	mustWriteFile(t, filepath.Join(dir, ".github/workflows/ci.yml"), "on: push\n")
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-m", "change CI")
	mustGit(t, dir, "update-ref", "refs/remotes/origin/feat/pushed", "HEAD")
	mustGit(t, dir, "config", "branch.feat/pushed.remote", "origin")
	mustGit(t, dir, "config", "branch.feat/pushed.merge", "refs/heads/feat/pushed")
	if out := reviewJSON(t, dir); out.Tier != "deep" || out.BaseRef != "origin/main" {
		t.Fatalf("got tier %q against %q", out.Tier, out.BaseRef)
	}
}

func TestReviewStaysSilentOnTestedChange(t *testing.T) {
	dir := reviewFixture(t)
	mustWriteFile(t, filepath.Join(dir, "api/api.go"), "package api\n\nvar X = 1\n")
	mustWriteFile(t, filepath.Join(dir, "api/api_test.go"), "package api\n\nvar y = X\n")
	out := reviewJSON(t, dir)
	want := fmt.Sprintf("Waypost review · base %s · tier none · no review needed\n", shortHash(out.BaseSHA))
	if got := string(command(t, 0, "review", "--dir", dir)); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if out.Tier != "none" || out.MaxPasses != 0 || out.Reasons == nil || len(out.Reasons)+len(out.Invariants)+len(out.Skills)+len(out.Agents)+len(out.Decisions) != 0 ||
		out.LoopRule != "" || !slices.Equal(out.DirectComponents, []string{"api"}) {
		t.Fatalf("none is not compact: %+v", out)
	}
	if tier := contextTier(t, dir); tier != "" {
		t.Fatalf("context reports tier %q", tier)
	}
	if got := string(command(t, 0, "verify", "--dir", dir)); strings.Contains(got, "Review tier") {
		t.Fatalf("verify advises a review: %s", got)
	}
}

func TestReviewAdaptsToTheChange(t *testing.T) {
	dir := reviewFixture(t)
	mustWriteFile(t, filepath.Join(dir, "api/api.go"), "package api\n\nvar X = 1\n")
	status := func() string { return runGitOutput(t, dir, "status", "--porcelain") }
	before := status()
	out := reviewJSON(t, dir, "--base", "main")
	if out.Tier != "focused" || out.MaxPasses != 2 || out.LoopRule != reviewLoopRule || !slices.Equal(codes(out), []string{"untested_components"}) ||
		!slices.Equal(out.UntestedComponents, []string{"api"}) {
		t.Fatalf("assessment: %+v", out)
	}
	if len(out.Invariants) != 2 || out.Invariants[0].ID != "api-contract" || out.Invariants[1].ID != "no-surprises" {
		t.Fatalf("invariants: %+v", out.Invariants)
	}
	if len(out.Decisions) != 1 || out.Decisions[0].ID != "D-1" {
		t.Fatalf("decisions: %+v", out.Decisions)
	}
	if got := ids(out.Skills); !slices.Equal(got, []string{"auto-api", "api-guide", "code-review", "tagged"}) || !slices.Equal(ids(out.Agents), []string{"api-auditor"}) {
		t.Fatalf("skills %v, agents %v", got, ids(out.Agents))
	}
	if s := out.Skills[1]; s.Category != "skill" || s.Path != ".agents/skills/api-guide/SKILL.md" || s.Description != "Endpoint conventions for handlers" {
		t.Fatalf("definition: %+v", s)
	}
	text := string(command(t, 0, "review", "--dir", dir))
	for _, want := range []string{"tier focused · max 2 passes", "Reason untested_components api", "- api-contract Keep responses", "- api-guide (.agents/skills/api-guide/SKILL.md)", "Loop Reproduce each finding"} {
		if !strings.Contains(text, want) {
			t.Errorf("text misses %q:\n%s", want, text)
		}
	}
	if again := reviewJSON(t, dir, "--base", "main"); fmt.Sprint(again) != fmt.Sprint(out) {
		t.Fatalf("not deterministic:\n%+v\n%+v", out, again)
	}
	if after := status(); after != before {
		t.Fatalf("review wrote files: %s", after)
	}
	if tier := contextTier(t, dir); tier != "focused" {
		t.Fatalf("context tier %q", tier)
	}

	// The footer is advice: the exit code, JSON and Markdown artifacts keep their form.
	artifact := filepath.Join(t.TempDir(), "receipt.md")
	if got := string(command(t, 0, "verify", "--dir", dir, "--markdown", artifact)); !strings.HasSuffix(got, "\nReview tier focused, run waypost review for this project's brief.\n") {
		t.Fatalf("verify footer: %s", got)
	}
	raw, err := os.ReadFile(artifact)
	if err != nil || strings.Contains(string(raw)+string(command(t, 0, "verify", "--dir", dir, "--format", "json")), "Review tier") {
		t.Fatalf("footer leaked into a receipt: %v", err)
	}
}

func TestReviewSurfacesSelectVisualAndMediaSkills(t *testing.T) {
	dir := reviewFixture(t)
	for _, tc := range []struct {
		path, code string
		skills     []string
	}{
		{"web/page.css", "ui_surface", []string{"web-review", "code-review", "tagged", "visual-review"}},
		{"episodes/one.md", "media_surface", []string{"code-review", "scene-cut", "tagged", "visual-review"}},
	} {
		mustWriteFile(t, filepath.Join(dir, tc.path), "new\n")
		out := reviewJSON(t, dir)
		if out.Tier != "focused" || !slices.Equal(codes(out), []string{tc.code}) || !slices.Equal(ids(out.Skills), tc.skills) {
			t.Errorf("%s: %s %v %v", tc.path, out.Tier, codes(out), ids(out.Skills))
		}
		if err := os.Remove(filepath.Join(dir, tc.path)); err != nil {
			t.Fatal(err)
		}
	}
	c := &changeInspection{composition: func(rel string) bool { return strings.HasPrefix(rel, "film/") }}
	for rel, want := range map[string]string{
		"web/App.tsx": "ui", "design/shape.md": "ui", "design/mock.png": "ui", "web/App.test.tsx": "", "design/decisions.md": "", "design/solver.go": "", "api/api.go": "",
		"design/story.md": "media", "film/src/Intro.tsx": "media", "film/src/timing.ts": "media", "film/src/timing.test.ts": "", "cuts/one.otio": "media", "lib/timing.ts": "",
	} {
		got := ""
		if c.mediaSurface(rel) {
			got = "media"
		} else if uiSurface(rel) {
			got = "ui"
		}
		if got != want {
			t.Errorf("%s is %q, want %q", rel, got, want)
		}
	}
}

// A film can ship from anywhere, and a diff shows none of it.
func TestReviewWatchesChangedFilms(t *testing.T) {
	dir := reviewFixture(t)
	mustWriteFile(t, filepath.Join(dir, "native/Content/Media/old.mp4"), "old")
	mustWriteFile(t, filepath.Join(dir, "native/Content/Media/kept.mp4"), "old")
	mustWriteFile(t, filepath.Join(dir, "episodes/one/old.mp4"), "old")
	commit := func() {
		mustGit(t, dir, "add", "-A")
		mustGit(t, dir, "commit", "-qm", "state")
	}
	commit()
	reasons := func(rel string) []string {
		t.Helper()
		mustWriteFile(t, filepath.Join(dir, rel), "new")
		out := reviewJSON(t, dir)
		mustGit(t, dir, "checkout", "-q", "--", ".")
		mustGit(t, dir, "clean", "-qfd")
		if media := slices.Contains(codes(out), "media_surface"); media != slices.Contains(ids(out.Skills), "scene-cut") {
			t.Errorf("%s: %v selects %v", rel, codes(out), ids(out.Skills))
		}
		return slices.DeleteFunc(codes(out), func(code string) bool { return !strings.HasSuffix(code, "_surface") })
	}
	check := func(rel string, want ...string) {
		t.Helper()
		if got := reasons(rel); !slices.Equal(got, want) {
			t.Errorf("%s gives %v, want %v", rel, got, want)
		}
	}
	for _, rel := range []string{"native/Content/Media/kept.mp4", "native/Content/Media/new.MOV", "web/public/film.webm", "assets/film.m4v", "episodes/one/cut.mp4"} {
		check(rel, "media_surface")
	}
	for _, rel := range []string{"web/tests/clip.mp4", "native/Tests/clip.mp4", "pkg/testdata/clip.mp4", "web/fixtures/clip.webm", "docs/demo.mp4", "evidence/run.mov", "episodes/one/fixtures/demo.mp4", "episodes/one/scratch/demo.MP4", "episodes/one/docs/demo.mp4", "scratch/try.mp4", "tmp/try.mp4", "api/api.go", "native/Content/Media/plate.png"} {
		check(rel)
	}
	for _, rel := range []string{"native/Content/Media/old.mp4", "episodes/one/old.mp4"} {
		if err := os.Remove(filepath.Join(dir, rel)); err != nil {
			t.Fatal(err)
		}
		if got := codes(reviewJSON(t, dir)); slices.Contains(got, "media_surface") {
			t.Errorf("removing %s gives %v", rel, got)
		}
		mustGit(t, dir, "checkout", "-q", "--", ".")
	}

	// Under a UI contract the page that shows the film is checked as well.
	mustWriteFile(t, filepath.Join(dir, "web/ui/contract.v1.yaml"), "schema_version: \"1\"\n")
	commit()
	check("web/public/film.mp4", "media_surface", "picture_surface")
	check("web/public/a.webp", "picture_surface")
	check("native/Content/Media/kept.mp4", "media_surface")
	mustWriteFile(t, filepath.Join(dir, "ui/contract.v1.yaml"), "schema_version: \"1\"\n")
	commit()
	check("episodes/one/cut.mp4", "media_surface", "picture_surface")
	check("episodes/one/fixtures/demo.mp4")
	check("episodes/one.md", "media_surface")
}

func TestReviewDeepTriggers(t *testing.T) {
	const sink = "const run = (x) => eval(x)\n"
	t.Run("guard", func(t *testing.T) {
		dir := reviewFixture(t)
		mustWriteFile(t, filepath.Join(dir, "api/run.js"), sink)
		mustWriteFile(t, filepath.Join(dir, "api/run.test.js"), "")
		out := reviewJSON(t, dir)
		if out.Tier != "deep" || !slices.Equal(codes(out), []string{"guard_findings"}) || !strings.Contains(out.Reasons[0].Items[0], "unsafe_sink api/run.js:1") ||
			!slices.Contains(ids(out.Skills), "threat-check") {
			t.Fatalf("%+v", out)
		}
		if tier := contextTier(t, dir); tier != "deep" {
			t.Fatalf("context disagrees: %q", tier)
		}
	})
	t.Run("warn mode ignores old findings", func(t *testing.T) {
		dir := reviewFixture(t)
		mustWriteFile(t, filepath.Join(dir, "api/run.js"), sink)
		frozenFixture(t, dir, strings.Replace(reviewPolicy, "guard_policy: {mode: enforce}", "guard_policy: {mode: warn}", 1))
		mustGit(t, dir, "add", "-A")
		mustGit(t, dir, "commit", "-qm", "debt")
		mustWriteFile(t, filepath.Join(dir, "api/run.js"), sink+"// note\n")
		mustWriteFile(t, filepath.Join(dir, "api/run.test.js"), "")
		if out := reviewJSON(t, dir); out.Tier != "none" {
			t.Fatalf("old finding escalated: %+v", out)
		}
		mustWriteFile(t, filepath.Join(dir, "api/run.js"), sink+"const more = (x) => eval(x + 1)\n")
		if out := reviewJSON(t, dir); !slices.Equal(codes(out), []string{"guard_findings"}) {
			t.Fatalf("new finding missed: %+v", out)
		}
	})
	t.Run("trust and unmapped", func(t *testing.T) {
		dir := reviewFixture(t)
		mustWriteFile(t, filepath.Join(dir, ".github/workflows/ci.yml"), "on: push\n")
		out := reviewJSON(t, dir)
		if out.Tier != "deep" || !slices.Equal(codes(out), []string{"trust_path", "unmapped_paths"}) {
			t.Fatalf("%+v", out)
		}
	})
}

func TestReviewNeverHidesMissingAttribution(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "note.txt"), "x\n")
	if out := reviewJSON(t, dir); out.Tier != "focused" || !slices.Equal(codes(out), []string{"incomplete_plan"}) {
		t.Fatalf("%+v", out)
	}
	mustGit(t, dir, "init", "-b", "main")
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-qm", "base")
	if out := reviewJSON(t, dir); out.Tier != "none" {
		t.Fatalf("clean tree: %+v", out)
	}
	command(t, 1, "review", "--dir", dir, "--base", "missing")
	command(t, 1, "review", "--dir", dir, "--format", "xml")
}

func TestReviewFallsBackToPresetInvariants(t *testing.T) {
	dir := t.TempDir()
	mustGit(t, dir, "init", "-b", "main")
	frozenFixture(t, dir, "extends: builtin:base@1.6.0\n")
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-qm", "base")
	mustWriteFile(t, filepath.Join(dir, "stray.go"), "package stray\n")
	out := reviewJSON(t, dir)
	if out.Tier != "deep" || len(out.Invariants) == 0 || !slices.ContainsFunc(out.Invariants, func(r contextRule) bool { return r.ID == "adaptive-review-loop" }) {
		t.Fatalf("%+v", out)
	}
}

func TestReviewByteBounds(t *testing.T) {
	long := strings.Repeat("<", 1024)
	many := slices.Repeat([]string{long}, 100)
	reasons := func() (out []changeplan.ReviewReason) {
		for i := range 9 {
			out = append(out, changeplan.ReviewReason{Code: fmt.Sprint("reason_", i), Items: slices.Clone(many[:12])})
		}
		return out
	}
	r := &ReviewOutput{Tier: "deep", Reasons: reasons(), DirectComponents: many, TransitiveDependents: many, UntestedComponents: many, CoverageGaps: many, Omitted: map[string]int{}}
	for range maxReviewSkills {
		r.Invariants = append(r.Invariants, contextRule{clip(long, 96), clip(long, 220)})
		r.Skills = append(r.Skills, reviewDefinition{ID: clip(long, 64), Description: clip(long, 240)})
	}
	raw, err := r.bound()
	if err != nil || len(raw) > reviewBytes || len(r.Reasons) != 9 || len(r.Reasons[8].Items) == 0 || r.Omitted["direct_components"]+len(r.DirectComponents) != 100 {
		t.Fatalf("%d bytes, %v: %+v", len(raw), err, r.Omitted)
	}

	c := ContextChanged{Omitted: map[string]int{}, Policy: &contextReview{true, reasons()[:3]}, AffectedPaths: slices.Clone(many), CoverageGaps: slices.Clone(many),
		SelectedChecks: slices.Clone(many), ReviewTier: "deep"}
	c.Impact.DirectComponents, c.Impact.TransitiveDependents = slices.Clone(many), slices.Clone(many)
	c.bound()
	raw, err = json.Marshal(c)
	if err != nil || len(raw)+1 > changedContextBytes || c.Policy == nil || len(c.Policy.Reasons) != 3 || c.ReviewTier != "deep" || c.Omitted["review_items"] == 0 {
		t.Fatalf("context dropped review reasons at %d bytes, %v: %+v", len(raw), err, c.Omitted)
	}
	for _, reason := range c.Policy.Reasons {
		if len(reason.Items) == 0 || len(reason.Items)+reason.Omitted != 12 {
			t.Fatalf("reason lost its count: %+v", reason)
		}
	}
}

func TestReviewExpandsProofTestGlobs(t *testing.T) {
	dir := reviewFixture(t)
	frozenFixture(t, dir, strings.NewReplacer("[api/api_test.go]", `["**/api_test.go"]`, "[web/web_test.go]", `["web/*_test.go"]`).Replace(reviewPolicy))
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-qm", "globs")
	invariants := func() (out []string) {
		for _, rule := range reviewJSON(t, dir).Invariants {
			out = append(out, rule.ID)
		}
		return out
	}
	mustWriteFile(t, filepath.Join(dir, "api/api.go"), "package api\n\nvar X = 1\n")
	if got := invariants(); !slices.Equal(got, []string{"api-contract", "no-surprises"}) {
		t.Fatalf("api change: %v", got)
	}
	mustGit(t, dir, "checkout", "-q", "api/api.go")
	mustWriteFile(t, filepath.Join(dir, "web/web.go"), "package web\n\nvar X = 1\n")
	if got := invariants(); !slices.Equal(got, []string{"web-focus", "no-surprises"}) {
		t.Fatalf("a rule proven by a glob elsewhere is left out: %v", got)
	}
	mustGit(t, dir, "checkout", "-q", "web/web.go")
	mustWriteFile(t, filepath.Join(dir, "shared/shared.go"), "package shared\n\nvar X = 1\n")
	if err := os.Remove(filepath.Join(dir, "api/api_test.go")); err != nil {
		t.Fatal(err)
	}
	if got := invariants(); !slices.Equal(got, []string{"api-contract", "web-focus", "no-surprises"}) {
		t.Fatalf("a dependent and a deleted proof test: %v", got)
	}
}

// A project below the Git root owns its paths like any other project.
func TestReviewOfNestedProject(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "apps/shop")
	mustGit(t, root, "init", "-b", "main")
	for _, rel := range []string{"api/api.go", "api/api_test.go", "web/web.go", "web/web_test.go"} {
		mustWriteFile(t, filepath.Join(dir, rel), "package x\n")
	}
	mustWriteFile(t, filepath.Join(root, "outside.go"), "package x\n")
	frozenFixture(t, dir, `components:
  - {id: api, root: api, paths: ["api/**"]}
  - {id: web, root: web, paths: ["web/**"]}
  - {id: notes, root: ., paths: ["*", ".*"]}
rules:
  - {id: api-contract, kind: invariant, summary: Keep responses stable., verified_by: {tests: [api/api_test.go]}}
  - {id: web-focus, kind: invariant, summary: Keep focus visible., verified_by: {tests: [web/web_test.go]}}
`)
	mustGit(t, root, "add", "-A")
	mustGit(t, root, "commit", "-qm", "base")
	mustGit(t, root, "mv", "apps/shop/api/api.go", "apps/shop/api/handler.go")
	mustWriteFile(t, filepath.Join(dir, "api/new.go"), "package x\n\nvar X = 1\n")
	mustWriteFile(t, filepath.Join(root, "outside.go"), "package x\n\nvar X = 1\n")
	out := reviewJSON(t, dir)
	if out.Tier != "focused" || !slices.Equal(codes(out), []string{"untested_components"}) || !slices.Equal(out.DirectComponents, []string{"api"}) ||
		!slices.Equal(out.UntestedComponents, []string{"api"}) || len(out.Invariants) != 1 || out.Invariants[0].ID != "api-contract" {
		t.Fatalf("%+v", out)
	}
	if tier := contextTier(t, dir); tier != "focused" {
		t.Fatalf("context tier %q", tier)
	}
	// Context still predicts what verify runs, so its receipt stays fresh.
	command(t, 0, "verify", "--dir", dir)
	state := changedState(t, dir, "main")
	if state.WorkState == nil || state.WorkState.Verification != "fresh" || !slices.Equal(state.AffectedPaths, []string{"api/api.go", "api/handler.go", "api/new.go"}) {
		t.Fatalf("%+v, paths %v", state.WorkState, state.AffectedPaths)
	}
}
