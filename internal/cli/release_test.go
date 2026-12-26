package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/cleanup"
	"github.com/Farzin312/waypost/internal/decisions"
)

func TestReviewTagsOnlyWhatItLists(t *testing.T) {
	t.Parallel()
	r := &ReviewOutput{Tier: "deep", Contract: reviewContract(true), Omitted: map[string]int{}, LegacyComponents: map[string]string{}}
	for n := range 240 {
		id := fmt.Sprintf("a-rather-long-legacy-component-name-for-a-repository-%03d", n)
		r.DirectComponents = append(r.DirectComponents, id)
		r.LegacyComponents[id] = "migration_evidence"
	}
	raw, err := r.bound()
	if err != nil || len(raw) > reviewBytes {
		t.Fatalf("%d bytes, %v", len(raw), err)
	}
	if n := len(r.LegacyComponents); n == 0 || n != len(r.DirectComponents) || r.Omitted["direct_components"] != 240-n {
		t.Fatalf("%d tags for %d components, omitted %v", n, len(r.DirectComponents), r.Omitted)
	}
}

func TestCleanupPrintsWholeCommands(t *testing.T) {
	t.Parallel()
	command := "git --literal-pathspecs rm -r -- '" + strings.Repeat("a long folder/", 60) + "'"
	var out bytes.Buffer
	renderCleanup(&out, &cleanup.Report{Candidates: []cleanup.Candidate{{Kind: "path", ID: "x", Suggested: []string{command}}}})
	if !strings.Contains(out.String(), "You could: "+command+"\n") {
		t.Fatalf("the command was changed:\n%s", out.String())
	}
}

func TestCleanupOffline(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	mustGit(t, dir, "init", "-b", "main")
	frozenFixture(t, dir, "components:\n  - {id: old, root: old, lifecycle: {stage: archive, archive_tag: old-v1, review_after: '2020-01-01'}}\n")
	mustWriteFile(t, filepath.Join(dir, "old/x.ts"), "export const x = 1\n")
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-qm", "base")
	mustGit(t, dir, "tag", "old-v1")
	bare := filepath.Join(t.TempDir(), "r.git")
	mustGit(t, dir, "init", "-q", "--bare", bare)
	mustGit(t, dir, "remote", "add", "origin", bare)
	for state, args := range map[string][]string{"local-only": {"cleanup"}, "unknown": {"cleanup", "--offline"}} {
		r := decodeJSON[cleanup.Report](t, command(t, 0, append(args, "--id", "old", "--dir", dir, "--format", "json")...))
		if r.Candidates[0].Recovery.Remote != state {
			t.Errorf("%v: %+v", args, r.Candidates[0].Recovery)
		}
	}
}

func TestCloseMakesAMechanizedOutcomeCount(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	var dirs []string
	for _, name := range []string{"a", "b", "c"} {
		dir := filepath.Join(root, name)
		mustWriteFile(t, filepath.Join(dir, decisions.OutcomesFile), outcomesHead+outcomeText(name+"1", "held", "none", "open"))
		dirs = append(dirs, dir)
	}
	across := func() AcrossOutput {
		return decodeJSON[AcrossOutput](t, command(t, 0, append(append([]string{"outcomes", "across"}, dirs...), "--format", "json")...))
	}
	if got := across(); len(got.Patterns) != 1 || got.Patterns[0].Mechanical {
		t.Fatalf("before: %+v", got.Patterns)
	}
	command(t, 0, "outcomes", "close", "a1", "--status", "mechanized", "--remedy-ref", "cache-check", "--dir", dirs[0])
	if text := readTestFile(t, dirs[0], decisions.OutcomesFile); !strings.Contains(text, "remedy_kind: check") {
		t.Fatalf("close kept the old remedy:\n%s", text)
	}
	if got := across(); !got.Patterns[0].Mechanical || got.Patterns[0].Suggestion != suggestCore {
		t.Fatalf("after: %+v", got.Patterns)
	}
	command(t, 1, "outcomes", "close", "b1", "--status", "mechanized", "--remedy-kind", "trial", "--dir", dirs[1])
	command(t, 0, "outcomes", "close", "b1", "--status", "mechanized", "--remedy-kind", "boundary", "--dir", dirs[1])
	// The status alone is enough: somebody wrote it by hand.
	mustWriteFile(t, filepath.Join(dirs[0], decisions.OutcomesFile), outcomesHead+outcomeText("a1", "held", "none", "mechanized"))
	mustWriteFile(t, filepath.Join(dirs[1], decisions.OutcomesFile), outcomesHead+outcomeText("b1", "held", "none", "open"))
	if got := across(); !got.Patterns[0].Mechanical {
		t.Fatalf("status mechanized: %+v", got.Patterns)
	}
}

// Outside Git nothing lists the files, so a walk would visit every one. A folder
// that cannot be opened shows whether there was a walk.
func TestOutcomesDoNotWalkAFolderOutsideGit(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder that cannot be opened")
	}
	root := t.TempDir()
	var dirs []string
	for _, name := range []string{"a", "b"} {
		dir := filepath.Join(root, name)
		mustWriteFile(t, filepath.Join(dir, decisions.OutcomesFile), outcomesHead+outcomeText(name+"1", "held", "none", "open"))
		closed := filepath.Join(dir, "closed")
		if err := os.Mkdir(closed, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })
		dirs = append(dirs, dir)
	}
	if out := string(command(t, 0, "outcomes", "across", dirs[0], dirs[1])); !strings.Contains(out, "held in a, b") {
		t.Fatal(out)
	}
	if out := string(command(t, 0, "outcomes", "list", "--dir", dirs[0])); !strings.Contains(out, "a1") {
		t.Fatal(out)
	}
	command(t, 0, "outcomes", "close", "a1", "--status", "retired", "--dir", dirs[0])
}

// `docs` linking to .git must not be written through, or leave a journal that
// stops every later write.
func TestOutcomesThroughALinkIntoGit(t *testing.T) {
	t.Parallel()
	dir := decisionFixture(t, nil)
	if err := os.Symlink(".git", filepath.Join(dir, "docs")); err != nil {
		t.Skip(err)
	}
	add := []string{"outcomes", "add", "--kind", "win", "--pattern", "a", "--scope", "api", "--summary", "S", "--dir", dir}
	command(t, 1, add...)
	if _, err := os.Lstat(filepath.Join(dir, ".git/decisions")); err == nil {
		t.Fatal("wrote inside .git")
	}
	if err := os.Remove(filepath.Join(dir, "docs")); err != nil {
		t.Fatal(err)
	}
	command(t, 0, add...)
}

func TestBaselineRefusesWhatItCannotCount(t *testing.T) {
	t.Parallel()
	const policy = "agents_policy: {mode: ratchet%s}\n"
	fixture := func(t *testing.T, agents string) string {
		dir := t.TempDir()
		mustGit(t, dir, "init", "-b", "main")
		mustWriteFile(t, filepath.Join(dir, ".waypost.yaml"), "schema_version: \"1\"\n"+strings.Replace(policy, "%s", "", 1))
		mustWriteFile(t, filepath.Join(dir, ".waypost.agents-baseline.json"), "{\"schema_version\":\"1\",\"entries\":[]}\n")
		mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), agents)
		mustGit(t, dir, "add", "-A")
		mustGit(t, dir, "commit", "-qm", "base")
		mustWriteFile(t, filepath.Join(dir, ".waypost.yaml"), "schema_version: \"1\"\n"+strings.Replace(policy, "%s", ", max_always_words: 50", 1))
		return dir
	}
	write := []string{"skills", "baseline", "--write", "--offline", "--dir"}
	dir := fixture(t, strings.Repeat("word ", 100))
	command(t, 0, append(write, dir)...)

	dir = fixture(t, strings.Repeat("word ", 100))
	mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), strings.Repeat("word ", 101))
	command(t, 1, append(write, dir)...)

	dir = fixture(t, strings.Repeat("word ", 100))
	mustWriteFile(t, filepath.Join(dir, "rules.md"), strings.Repeat("word ", 5000))
	if err := os.Remove(filepath.Join(dir, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("rules.md", filepath.Join(dir, "AGENTS.md")); err != nil {
		t.Skip(err)
	}
	command(t, 1, append(write, dir)...)
	command(t, 1, "skills", "--check", "--offline", "--dir", dir)
}
