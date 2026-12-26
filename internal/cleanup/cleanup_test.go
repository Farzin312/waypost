package cleanup

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repoview"
)

var today = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

type fixture struct {
	*testing.T
	dir string
}

func (f fixture) git(args ...string) string {
	f.Helper()
	cmd := exec.Command("git", append([]string{"-C", f.dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		f.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f fixture) write(rel, body string) {
	f.Helper()
	full := filepath.Join(f.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		f.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
		f.Fatal(err)
	}
}

func (f fixture) commit(message string) {
	f.Helper()
	f.git("add", "-A")
	f.git("commit", "-qm", message)
}

const lifecycleDue = "{stage: archive, archive_tag: old-v1, review_after: 2026-01-01}"

// policy declares an app and an old component with the given lifecycle.
func policy(lifecycle string) string {
	return `schema_version: "1"
name: demo
components:
  - {id: app, root: app, paths: ["app/**"]}
  - id: old
    root: legacy/old
    paths: ["legacy/old/**"]
    lifecycle: ` + lifecycle + "\n"
}

// Tests here do not call t.Parallel: each one starts many git processes, and on
// macOS a race-detector binary that forks while other tests run can hang in the
// child before it reaches exec.
func newFixture(t *testing.T, lifecycle string) fixture {
	f := fixture{t, t.TempDir()}
	f.git("init", "-q", "-b", "main")
	f.write(".waypost.yaml", policy(lifecycle))
	f.write(".gitignore", ".cache/\n")
	f.write("app/main.ts", "export const a = 1\n")
	f.write("legacy/old/index.ts", "export const old = 1\n")
	f.write("legacy/old/data.json", "{}\n")
	f.commit("first")
	return f
}

func (f fixture) evaluate(opts Options) *Report {
	f.Helper()
	r, err := f.try(opts)
	if err != nil {
		f.Fatal(err)
	}
	return r
}

func (f fixture) try(opts Options) (*Report, error) {
	f.Helper()
	view, err := repoview.Working(f.dir)
	if err != nil {
		f.Fatal(err)
	}
	p, err := project.Load(view, config.LoadOptions{Mode: "ci", Offline: true}, compmap.BuildOptions{})
	if err != nil {
		f.Fatal(err)
	}
	if opts.Now.IsZero() {
		opts.Now = today
	}
	return Evaluate(p, opts)
}

func (f fixture) want(disposition string, codes ...string) Candidate {
	f.Helper()
	r := f.evaluate(Options{ID: "old"})
	if len(r.Candidates) != 1 {
		f.Fatalf("candidates: %+v", r.Candidates)
	}
	c := r.Candidates[0]
	if c.Disposition != disposition || slices.ContainsFunc(codes, func(code string) bool { return !c.has(code) }) {
		f.Fatalf("got %s %+v (recovery %+v), want %s %v", c.Disposition, c.Reasons, c.Recovery, disposition, codes)
	}
	return c
}

func suggests(c Candidate, part string) bool {
	return slices.ContainsFunc(c.Suggested, func(s string) bool { return strings.Contains(s, part) })
}

func TestSafeToPruneNeedsAnIdenticalTag(t *testing.T) {
	f := newFixture(t, lifecycleDue)
	c := f.want(ArchiveToTag, "not_archived")
	if c.Recovery.State != "missing" || !suggests(c, "git tag -a 'old-v1'") || suggests(c, "git --literal-pathspecs rm") {
		t.Fatalf("missing tag: %+v %v", c.Recovery, c.Suggested)
	}

	f.git("tag", "-a", "old-v1", "-m", "Archive")
	before := f.git("status", "--porcelain") + f.git("for-each-ref")
	c = f.want(SafeToPrune, "recoverable")
	if c.Files != 2 || c.Recovery.State != "verified" || c.Recovery.Remote != "no-remote" || !suggests(c, "git --literal-pathspecs rm -r -- 'legacy/old'") {
		t.Fatalf("verified tag: %+v %+v %v", c, c.Recovery, c.Suggested)
	}
	if after := f.git("status", "--porcelain") + f.git("for-each-ref"); after != before {
		t.Fatalf("evaluation changed the repository:\n%s\n%s", before, after)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "legacy/old/index.ts")); err != nil {
		t.Fatal("evaluation deleted a file")
	}

	// Work elsewhere does not touch the archive.
	f.write("app/main.ts", "export const a = 2\n")
	f.commit("app")
	f.want(SafeToPrune)

	f.write("legacy/old/index.ts", "export const old = 2\n")
	f.want(AskOwner, "uncommitted")
	f.commit("late change")
	c = f.want(ArchiveToTag, "not_archived")
	if c.Recovery.State != "behind" || c.Recovery.Changed != 1 || c.Recovery.Commits != 1 || !suggests(c, "git tag -a 'archive/old-2026-12-25'") {
		t.Fatalf("changed blob: %+v %v", c.Recovery, c.Suggested)
	}

	// The same content again still leaves two commits that the tag lacks.
	f.write("legacy/old/index.ts", "export const old = 1\n")
	f.commit("undo")
	if c = f.want(ArchiveToTag); c.Recovery.Changed != 0 || c.Recovery.Commits != 2 {
		t.Fatalf("unarchived commits: %+v", c.Recovery)
	}
}

func TestDeletedAndUntrackedFilesAreNotLost(t *testing.T) {
	f := newFixture(t, lifecycleDue)
	f.git("tag", "old-v1")
	f.write("legacy/old/new.txt", "never committed\n")
	f.want(AskOwner, "uncommitted")
	if err := os.Remove(filepath.Join(f.dir, "legacy/old/new.txt")); err != nil {
		t.Fatal(err)
	}
	f.git("rm", "-q", "legacy/old/data.json")
	f.commit("drop data")
	if c := f.want(ArchiveToTag); c.Recovery.Commits != 1 {
		t.Fatalf("a deletion since the tag is history too: %+v", c.Recovery)
	}
	// A mode change is a change.
	f = newFixture(t, lifecycleDue)
	f.git("tag", "old-v1")
	f.git("update-index", "--chmod=+x", "legacy/old/index.ts")
	if c := f.evaluate(Options{ID: "old"}).Candidates[0]; c.Disposition == SafeToPrune {
		t.Fatalf("staged mode change: %+v", c)
	}
}

func TestRemoteTagState(t *testing.T) {
	f := newFixture(t, lifecycleDue)
	f.git("tag", "-a", "old-v1", "-m", "Archive")
	bare := filepath.Join(t.TempDir(), "remote.git")
	f.git("init", "-q", "--bare", bare)
	f.git("remote", "add", "origin", bare)
	c := f.want(SafeToPrune)
	if c.Recovery.Remote != "local-only" || !strings.Contains(c.Recovery.String(), "only on this machine") || !strings.HasPrefix(c.Suggested[0], "git push origin 'refs/tags/old-v1'") {
		t.Fatalf("local tag: %+v %v", c.Recovery, c.Suggested)
	}
	f.git("push", "-q", "origin", "old-v1")
	if c = f.want(SafeToPrune); c.Recovery.Remote != "pushed" || suggests(c, "git push") {
		t.Fatalf("pushed tag: %+v %v", c.Recovery, c.Suggested)
	}
	f.write("app/main.ts", "export const a = 3\n")
	f.commit("later")
	f.git("tag", "-fam", "moved", "old-v1")
	if c = f.want(AskOwner, "tag_moved"); c.Recovery.State != "moved" {
		t.Fatalf("moved tag: %+v", c.Recovery)
	}
	f.git("remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))
	if c = f.want(SafeToPrune); c.Recovery.Remote != "unknown" || !strings.Contains(c.Recovery.String(), "could not be asked") {
		t.Fatalf("unreachable remote: %+v", c.Recovery)
	}
}

func TestVetoes(t *testing.T) {
	for name, tc := range map[string]struct {
		lifecycle, rel, body string
		want, code           string
	}{
		"active import":         {lifecycleDue, "app/use.ts", "import { old } from '../legacy/old/index'\n", KeepAsEvidence, "active_consumers"},
		"unowned import":        {lifecycleDue, "scripts/use.ts", "import { old } from '../legacy/old/index'\n", KeepAsEvidence, "active_consumers"},
		"test import":           {lifecycleDue, "app/use.test.ts", "import { old } from '../legacy/old/index'\n", AskOwner, "test_consumers"},
		"script":                {lifecycleDue, "deploy.sh", "cp -r ./legacy/old /srv\n", AskOwner, "named_by"},
		"similar name":          {lifecycleDue, "deploy.sh", "cp -r legacy/older my-legacy/old2 /srv\n", SafeToPrune, "recoverable"},
		"decision record":       {lifecycleDue, "legacy/old/docs/decisions/0001-x.md", "---\nid: 0001\nstatus: accepted\ntitle: X\n---\n# X\n", KeepAsEvidence, "decision_records"},
		"code nobody can trace": {lifecycleDue, "legacy/old/Old.cpp", "int main() {}\n", AskOwner, "graph_blind"},
		"Unreal asset":          {lifecycleDue, "legacy/old/Old.uasset", "x\n", AskOwner, "graph_blind"},
		"not due":               {"{stage: archive, archive_tag: old-v1, review_after: 2027-01-01}", "", "", KeepAsEvidence, "kept_on_purpose"},
		"no date":               {"{stage: deprecated, archive_tag: old-v1}", "", "", AskOwner, "no_review_date"},
		"human milestone":       {"{stage: archive, archive_tag: old-v1, review_after: 2026-01-01, delete_when: the creator accepts chapter one}", "", "", AskOwner, "delete_when"},
		"written reason":        {"{stage: archive, archive_tag: old-v1, review_after: 2026-01-01, keep_reason: the museum asks}", "", "", AskOwner, "keep_reason"},
		"evidence with reason":  {"{stage: migration_evidence, keep_reason: compare the ports}", "", "", KeepAsEvidence, "kept_on_purpose"},
		"evidence with a date":  {"{stage: migration_evidence, review_after: 2027-01-01}", "", "", KeepAsEvidence, "kept_on_purpose"},
		"evidence overdue":      {"{stage: migration_evidence, keep_reason: compare, review_after: 2026-01-01}", "", "", AskOwner, "migration_over"},
		"active stage":          {"{stage: active}", "", "", AskOwner, "still_active"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, tc.lifecycle)
			if tc.rel != "" {
				f.write(tc.rel, tc.body)
				f.commit("more")
			}
			f.git("tag", "old-v1")
			c := f.want(tc.want, tc.code)
			if tc.want == KeepAsEvidence && len(c.Suggested) > 0 {
				t.Fatalf("suggests a change to something it keeps: %v", c.Suggested)
			}
		})
	}
}

func TestLegacyAndDeclaredUsers(t *testing.T) {
	f := newFixture(t, lifecycleDue)
	f.write(".waypost.yaml", policy(lifecycleDue)+"  - {id: older, root: legacy/older, paths: [\"legacy/older/**\"], lifecycle: {stage: deprecated}}\n")
	f.write("legacy/older/a.ts", "import { old } from '../old/index'\n")
	f.commit("older")
	f.git("tag", "old-v1")
	f.want(AskOwner, "legacy_consumers")

	f = newFixture(t, lifecycleDue)
	f.write(".waypost.yaml", strings.Replace(policy(lifecycleDue), `paths: ["app/**"]`, `paths: ["app/**"], depends_on: [old]`, 1))
	f.commit("declared")
	f.git("tag", "old-v1")
	f.want(AskOwner, "declared_dependents")
}

func TestPathInheritsTheLifecycle(t *testing.T) {
	f := newFixture(t, lifecycleDue)
	f.git("tag", "old-v1")
	c := f.evaluate(Options{Path: "legacy/old/data.json"}).Candidates[0]
	if c.Kind != "path" || c.Files != 1 || c.Disposition != SafeToPrune || !suggests(c, "rm -r -- 'legacy/old/data.json'") {
		t.Fatalf("%+v", c)
	}
	if c = f.evaluate(Options{Path: "app"}).Candidates[0]; c.Disposition != AskOwner || !c.has("still_active") || len(c.Suggested) > 0 {
		t.Fatalf("active path: %+v", c)
	}
	if c = f.evaluate(Options{Path: ".waypost.yaml"}).Candidates[0]; c.Disposition != KeepAsEvidence || !c.has("policy") {
		t.Fatalf("policy: %+v", c)
	}
}

func TestPathsStayInside(t *testing.T) {
	f := newFixture(t, lifecycleDue)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"escape": outside, "inner": "app", "loop": "."} {
		if err := os.Symlink(target, filepath.Join(f.dir, name)); err != nil {
			t.Skip(err)
		}
	}
	f.write(".cache/a", "1234")
	for _, rel := range []string{"/etc", outside, "..", "../" + filepath.Base(f.dir), "app/../..", "app/../app", "./app", ".", "escape", "escape/secret", "inner", "inner/main.ts", "loop/app", ".git", ".git/objects", ".GIT/objects", "app//main.ts", `app\main.ts`, "missing", "\x00"} {
		if _, err := f.try(Options{Path: rel}); err == nil {
			t.Errorf("--path accepted %q", rel)
		}
		if _, err := f.try(Options{LocalDir: rel}); err == nil {
			t.Errorf("--local-dir accepted %q", rel)
		}
	}
	if _, err := f.try(Options{LocalDir: ""}); err != nil {
		t.Error(err)
	}
	if _, err := f.try(Options{LocalDir: ".cache/a"}); err == nil {
		t.Error("--local-dir accepted a file")
	}
}

func TestLocalDirAlwaysAsks(t *testing.T) {
	f := newFixture(t, lifecycleDue)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "huge"), make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	f.write(".cache/a/one", "1234")
	f.write(".cache/two", "12")
	links := os.Symlink(outside, filepath.Join(f.dir, ".cache/out")) == nil && os.Symlink("..", filepath.Join(f.dir, ".cache/a/up")) == nil
	r := f.evaluate(Options{LocalDir: ".cache/"})
	c := r.Candidates[0]
	if c.Disposition != AskOwner || !c.has("local_cache") || c.Files != 2 || c.Bytes != 6 || c.AtLeast || !suggests(c, "rm -r -- '.cache'") {
		t.Fatalf("ignored cache: %+v", c)
	}
	if links && !c.has("links") {
		t.Fatalf("links were followed or missed: %+v", c.Reasons)
	}
	if len(r.Questions) != 1 || r.Questions[0].Recommended != SafeToPrune || !strings.Contains(r.Questions[0].Recovery, "final") {
		t.Fatalf("question: %+v", r.Questions)
	}
	f.write("notes/draft", "x")
	if c = f.evaluate(Options{LocalDir: "notes"}).Candidates[0]; !c.has("not_ignored") || len(c.Suggested) > 0 || c.recommended != KeepAsEvidence {
		t.Fatalf("unsaved work: %+v", c)
	}
	if c = f.evaluate(Options{LocalDir: "app"}).Candidates[0]; !c.has("tracked_files") || len(c.Suggested) > 0 {
		t.Fatalf("tracked folder: %+v", c)
	}
	f.write(".cache/clone/.git/HEAD", "ref: refs/heads/main\n")
	if c = f.evaluate(Options{LocalDir: ".cache"}).Candidates[0]; !c.has("nested_repository") || len(c.Suggested) > 0 {
		t.Fatalf("nested repository: %+v", c)
	}
}

func TestWalkStopsAtItsLimits(t *testing.T) {
	dir := t.TempDir()
	deep := filepath.Join(dir, "big")
	for range 12 {
		deep = filepath.Join(deep, "d")
	}
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	for n := range 300 {
		if err := os.WriteFile(filepath.Join(dir, "big", fmt.Sprint("f", n)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	u, err := measure(dir, "big", walkLimits{files: 50, depth: 64, time: time.Minute})
	if err != nil || u.stopped == "" || u.files > 50 {
		t.Fatalf("file cap: %+v %v", u, err)
	}
	if u, err = measure(dir, "big", walkLimits{files: 1000, depth: 5, time: time.Minute}); err != nil || u.unread != 1 || u.files != 300 {
		t.Fatalf("depth cap: %+v %v", u, err)
	}
	if u, err = measure(dir, "big", walkLimits{files: 1000, depth: 64}); err != nil || u.stopped == "" {
		t.Fatalf("time cap: %+v %v", u, err)
	}
}

func TestRetirementsAndCrutches(t *testing.T) {
	f := newFixture(t, "{stage: active}")
	f.write(".waypost.yaml", policy("{stage: active}")+`retirements:
  - {id: gone, retired: OldName, match: {literals: [OldName]}, review_after: 2026-01-01}
  - {id: used, retired: UsedName, match: {literals: [UsedName]}, mode: enforce, review_after: 2026-01-01}
  - {id: later, retired: LaterName, match: {literals: [LaterName]}, review_after: 2027-01-01}
rules:
  - {id: patch, kind: crutch, summary: Work around it, reason: a bug, review_after: 2026-01-01, drop_when: the bug is fixed}
`)
	f.write("AGENTS.md", "# Guide\n\nUsedName is here.\n\n<!-- waypost:crutch id=slow review_after=2026-01-01 drop_when=\"the cache lands\" -->\nWait twice.\n")
	f.commit("policy")
	got := map[string]Candidate{}
	for _, c := range f.evaluate(Options{}).Candidates {
		got[c.Kind+":"+c.ID] = c
	}
	for id, want := range map[string]string{"retirement:gone": SafeToPrune, "retirement:used": KeepAsEvidence, "crutch:rule:patch": SafeToPrune, "crutch:slow": SafeToPrune} {
		if got[id].Disposition != want {
			t.Errorf("%s is %q %+v, want %s", id, got[id].Disposition, got[id].Reasons, want)
		}
	}
	if slow := got["crutch:slow"]; len(got) != 4 || !slow.has("drop_when") {
		t.Fatalf("candidates: %+v", got)
	}
	f.write("AGENTS.md", "# Guide\n\n<!-- waypost:crutch id=slow review_after=2026-01-01 drop_when=\"the cache lands\" -->\n")
	for _, c := range f.evaluate(Options{}).Candidates {
		if c.ID == "slow" && c.Disposition != AskOwner {
			t.Fatalf("uncommitted page: %+v", c)
		}
	}
}

func TestQuestionsAreGroupedAndCapped(t *testing.T) {
	var many []Candidate
	for n, ask := range asks[:8] {
		for i := range 3 {
			c := Candidate{Kind: "component", ID: fmt.Sprint(ask.code, i), Disposition: AskOwner, Files: 1, Bytes: int64(n), recommended: KeepAsEvidence}
			c.because(ask.code, "x")
			many = append(many, c)
		}
	}
	out, omitted := questions(append(many, Candidate{Disposition: SafeToPrune}))
	if len(out) != MaxQuestions || omitted != 3 || len(out[0].Scope) != 3 || out[0].Bytes != 21 || out[0].Files != 3 {
		t.Fatalf("%d omitted: %+v", omitted, out)
	}
}

func TestEveryDoubtHasAQuestion(t *testing.T) {
	f := newFixture(t, "{stage: deprecated}")
	f.write("app/old.test.ts", "import '../legacy/old/index'\n")
	f.commit("test")
	r := f.evaluate(Options{})
	if len(r.Questions) != 1 || r.Questions[0].TestOnly != 1 || r.Questions[0].Active != 0 || r.Questions[0].Recommended != ArchiveToTag || len(r.CoverageGaps) == 0 {
		t.Fatalf("%+v %v", r.Questions, r.CoverageGaps)
	}
	if r = f.evaluate(Options{ID: "app"}); len(r.Candidates) != 1 || r.Candidates[0].Disposition == SafeToPrune {
		t.Fatalf("active component: %+v", r.Candidates)
	}
	if _, err := f.try(Options{ID: "nobody"}); err == nil {
		t.Fatal("accepted an unknown component")
	}
}
