package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/cleanup"
)

// Somebody who runs every command that cleanup prints must not lose an edit.
func TestCleanupCommandsKeepEditedSkillPages(t *testing.T) {
	dir := t.TempDir()
	mustGit(t, dir, "init", "-b", "main")
	frozenFixture(t, dir, "skills: [{id: mine, source: repo, kind: crutch, review_after: '2020-01-01'}]\n")
	const page = ".agents/skills/mine/references/a.md"
	mustWriteFile(t, filepath.Join(dir, ".agents/skills/mine/SKILL.md"), "---\nname: mine\ndescription: D.\n---\nBody.\n")
	mustWriteFile(t, filepath.Join(dir, page), "A\n")
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-qm", "base")
	run := func() (n int) {
		for _, c := range decodeJSON[cleanup.Report](t, command(t, 0, "cleanup", "--offline", "--dir", dir, "--format", "json")).Candidates {
			for _, suggested := range c.Suggested {
				if args, ok := strings.CutPrefix(suggested, "waypost skills "); ok {
					command(t, 0, append(append([]string{"skills"}, strings.Fields(args)...), "--offline", "--dir", dir)...)
					n++
				}
			}
		}
		return n
	}
	mustWriteFile(t, filepath.Join(dir, page), "Edited and in no commit.\n")
	run()
	if got := readTestFile(t, dir, page); got != "Edited and in no commit.\n" {
		t.Fatalf("the edit was lost: %q", got)
	}
	mustGit(t, dir, "checkout", "--", ".")
	if n := run(); n != 1 || readTestFile(t, dir, page) != "A\n" {
		t.Fatalf("%d commands, and a preview must remove nothing", n)
	}
}

func TestLongComponentIDsKeepTheirTag(t *testing.T) {
	long := strings.Repeat("a-long-name-", 10)
	ids := []string{long + "old", long + "new", "short"}
	check := func(what string, shown []string, tags map[string]string) {
		t.Helper()
		if len(shown) != 3 || shown[0] == shown[1] || len(shown[0]) > 96 || len(tags) != 2 || tags[shown[0]] != "archive" || tags[shown[1]] != "" || tags["short"] != "archive" {
			t.Errorf("%s: %q %v", what, shown, tags)
		}
		if tagged := tagLegacy(shown, tags); tagged[0] == shown[0] || tagged[1] != shown[1] {
			t.Errorf("%s: %q", what, tagged)
		}
	}
	stages := func() map[string]string { return map[string]string{ids[0]: "archive", ids[2]: "archive"} }
	r := &ReviewOutput{Tier: "deep", Contract: reviewContract(false), Omitted: map[string]int{}, LegacyComponents: stages(), DirectComponents: ids}
	if _, err := r.bound(); err != nil {
		t.Fatal(err)
	}
	check("review", r.DirectComponents, r.LegacyComponents)
	c := ContextChanged{Omitted: map[string]int{}, LegacyComponents: stages()}
	c.Impact.TransitiveDependents = append([]string{}, ids...)
	c.bound()
	check("context", c.Impact.TransitiveDependents, c.LegacyComponents)
	if ids[0] != long+"old" {
		t.Error("the caller's list was changed")
	}
}

func TestFirstBaselineCannotExcuseNewWords(t *testing.T) {
	dir := t.TempDir()
	policy := func(agents string) string { return "schema_version: \"1\"\nagents_policy: " + agents + "\n" }
	mustGit(t, dir, "init", "-b", "main")
	mustWriteFile(t, filepath.Join(dir, ".waypost.yaml"), policy("{mode: warn}"))
	mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), strings.Repeat("word ", 5))
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-qm", "base")
	mustWriteFile(t, filepath.Join(dir, ".waypost.yaml"), policy("{mode: ratchet, max_always_words: 4}"))
	write := func(words, code int) {
		mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), strings.Repeat("word ", words))
		command(t, code, "skills", "baseline", "--write", "--offline", "--dir", dir)
	}
	write(500, 1)
	write(5, 0)
	if text := readTestFile(t, dir, ".waypost.agents-baseline.json"); !strings.Contains(text, `"measure": 5`) {
		t.Error(text)
	}
}
