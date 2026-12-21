package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSkillsMirrorLinksOnlyWhatIsMissing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	dir := t.TempDir()
	mustGit(t, dir, "init")
	frozenFixture(t, dir, "")
	mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), preparationPointer)
	const body = "\n---\n# Work\n"
	mustWriteFile(t, filepath.Join(dir, ".agents/skills/teach/SKILL.md"), "---\nname: teach\ndescription: Use when writing a lesson."+body)
	mustWriteFile(t, filepath.Join(dir, ".agents/skills/broken/SKILL.md"), "no frontmatter\n")
	mustWriteFile(t, filepath.Join(dir, ".agents/skills/copied/SKILL.md"), "---\nname: copied\ndescription: Use when testing a copy."+body)
	mustWriteFile(t, filepath.Join(dir, ".agents/agents/critic.md"), "---\nname: critic\ndescription: Reviews finished work."+body)
	if out := string(command(t, 0, "skills", "--dir", dir)); strings.Contains(out, "missing_mirror") {
		t.Fatalf("a repository without Claude Code needs no links: %s", out)
	}
	copied := filepath.Join(dir, ".claude/skills/copied/SKILL.md")
	mustWriteFile(t, copied, "local copy\n")
	if out := string(command(t, 0, "skills", "--dir", dir)); !strings.Contains(out, "cannot load teach, critic.md, run waypost skills mirror") {
		t.Fatalf("missing advisory: %s", out)
	}
	link := filepath.Join(dir, ".claude/skills/teach")
	if out := string(command(t, 0, "skills", "mirror", "--dir", dir)); !strings.Contains(out, "Preview only") {
		t.Fatalf("preview: %s", out)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatalf("preview wrote a link: %v", err)
	}
	command(t, 0, "skills", "mirror", "--dir", dir, "--apply")
	for rel, want := range map[string]string{".claude/skills/teach": "../../.agents/skills/teach", ".claude/agents/critic.md": "../../.agents/agents/critic.md"} {
		if got, err := os.Readlink(filepath.Join(dir, rel)); err != nil || got != want {
			t.Fatalf("%s -> %q, %v", rel, got, err)
		}
	}
	if raw, err := os.ReadFile(filepath.Join(link, "SKILL.md")); err != nil || !strings.Contains(string(raw), "name: teach") {
		t.Fatalf("link does not resolve: %s, %v", raw, err)
	}
	if raw, err := os.ReadFile(copied); err != nil || string(raw) != "local copy\n" {
		t.Fatalf("existing copy changed: %s, %v", raw, err)
	}
	if out := string(command(t, 0, "skills", "mirror", "--dir", dir, "--apply")); !strings.Contains(out, "Every valid skill") {
		t.Fatalf("second run: %s", out)
	}
}
