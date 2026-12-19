package repowrite

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestRemovalRollsBackFilesAndMirror(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires symlink privilege")
	}
	repo := t.TempDir()
	tx, release, err := Acquire(repo)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	write := func(rel, body string, mode os.FileMode) {
		t.Helper()
		name := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	const target, mirror = "../../.agents/skills/old", ".claude/skills/old"
	write(".agents/skills/old/run.sh", "run", 0o755)
	write(".agents/skills/old/empty.md", "", 0o644)
	write(".waypost.yaml", "before", 0o644)
	write(mirror+"-other/keep", "", 0o644)
	if err := os.Symlink(target, filepath.Join(repo, mirror)); err != nil {
		t.Fatal(err)
	}
	edits := []Mutation{
		{Path: ".agents/skills/old/run.sh", Old: []byte("run")},
		{Path: ".agents/skills/old/empty.md", Old: []byte{}},
		{Path: mirror, Old: []byte(target), SkillMirror: true},
		{Path: ".waypost.yaml", Old: []byte("before"), New: []byte("after")},
	}
	injected := errors.New("injected")
	tx.publishFile = func(string, string) error { return injected }
	if err := tx.Commit(edits...); !errors.Is(err, injected) {
		t.Fatal(err)
	}
	if got, err := os.Readlink(filepath.Join(repo, mirror)); err != nil || got != target {
		t.Fatalf("mirror %q %v", got, err)
	}
	if info, err := os.Stat(filepath.Join(repo, ".agents/skills/old/run.sh")); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("script %v %v", info, err)
	}
	if raw, err := os.ReadFile(filepath.Join(repo, ".agents/skills/old/empty.md")); err != nil || len(raw) != 0 {
		t.Fatalf("empty file %q %v", raw, err)
	}

	tx.publishFile = tx.root.Rename
	if err := tx.Commit(edits...); err != nil {
		t.Fatal(err)
	}
	if err := tx.RemoveEmptyDirs(".agents/skills/old"); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{mirror, ".agents/skills/old"} {
		if _, err := os.Lstat(filepath.Join(repo, rel)); !os.IsNotExist(err) {
			t.Errorf("kept %s: %v", rel, err)
		}
	}
	if err := tx.RemoveEmptyDirs(".claude/skills"); err == nil {
		t.Error("removed a directory with contents")
	}
}

func TestRemovalRejectsUnsafeLinks(t *testing.T) {
	for _, item := range []Mutation{
		{Path: ".claude/skills/old", Old: []byte("../../../outside")},
		{Path: ".claude/skills/old", Old: []byte("/etc")},
		{Path: ".claude/skills/old", Old: []byte("../../.git/hooks")},
		{Path: "src/link", Old: []byte("target")},
		{Path: ".claude/skills/old"},
	} {
		item.SkillMirror = true
		if item.valid() {
			t.Errorf("accepted %s -> %s", item.Path, item.Old)
		}
	}
	for _, rel := range []string{".claude/skills/old", ".claude/agents/old.md"} {
		if !(Mutation{Path: rel, Old: []byte("../../.agents/x"), SkillMirror: true}).valid() {
			t.Errorf("rejected %s", rel)
		}
	}
}
