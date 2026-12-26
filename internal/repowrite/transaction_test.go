package repowrite

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestTransactionRollsBackEveryPublishFailure(t *testing.T) {
	for _, failed := range []int{1, 2, 3} {
		t.Run(fmt.Sprint(failed), func(t *testing.T) {
			dir := t.TempDir()
			tx, close, err := Acquire(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer close()
			for _, rel := range []string{".waypost.yaml", ".waypost.lock", ".waypost.baseline.json"} {
				if err := os.WriteFile(filepath.Join(dir, rel), []byte("before"), 0o644); err != nil {
					t.Fatal(err)
				}
				tx.mutations = append(tx.mutations, Mutation{Path: rel, Old: []byte("before"), New: []byte("after")})
			}
			n := 0
			injected := errors.New("injected publication failure")
			tx.publishFile = func(src, dst string) error {
				n++
				if n == failed {
					return injected
				}
				return tx.root.Rename(src, dst)
			}
			if err := tx.commit(); !errors.Is(err, injected) {
				t.Fatalf("expected injected failure: %v", err)
			}
			for _, m := range tx.mutations {
				raw, err := os.ReadFile(filepath.Join(dir, m.Path))
				if err != nil || string(raw) != "before" {
					t.Fatalf("partial publication of %s: %q %v", m.Path, raw, err)
				}
			}
			if _, err := os.Stat(filepath.Join(tx.meta, journalName)); !os.IsNotExist(err) {
				t.Fatalf("journal was not recovered %v", err)
			}
		})
	}
}

func TestSkillTransactionRollsBackReferencesAndMirror(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires symlink privilege")
	}
	repo := t.TempDir()
	tx, close, err := Acquire(repo)
	if err != nil {
		t.Fatal(err)
	}
	defer close()
	mirror := Mutation{Path: ".claude/skills/example", New: []byte("../../.agents/skills/example"), SkillMirror: true}
	bad := mirror
	bad.New = []byte("../../other")
	if err := tx.Commit(bad); err == nil {
		t.Fatal("accepted unrelated symlink")
	}
	edits := []Mutation{{Path: ".agents/skills/example/SKILL.md", New: []byte("skill")}}
	for n := 0; n < 7; n++ {
		edits = append(edits, Mutation{Path: fmt.Sprintf(".agents/skills/example/references/%d.md", n), New: []byte("reference")})
	}
	edits = append(edits, mirror, Mutation{Path: ".waypost.yaml", New: []byte("policy")}, Mutation{Path: ".waypost.lock", New: []byte("lock")})
	injected := errors.New("lock publication failed")
	tx.publishFile = func(src, dest string) error {
		if dest == ".waypost.lock" {
			return injected
		}
		return tx.root.Rename(src, dest)
	}
	if err := tx.Commit(edits...); !errors.Is(err, injected) {
		t.Fatalf("failed before last publication: %v", err)
	}
	for _, item := range edits {
		if _, err := tx.root.Lstat(item.Path); !os.IsNotExist(err) {
			t.Errorf("left %s behind: %v", item.Path, err)
		}
	}
}

// A folder that links into .git must stop the write before the journal exists,
// because recovery cannot read through it afterwards.
func TestLinkedFolderStopsTheWriteBeforeTheJournal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires symlink privilege")
	}
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, "target"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target", filepath.Join(repo, "docs")); err != nil {
		t.Fatal(err)
	}
	tx, close, err := Acquire(repo)
	if err != nil {
		t.Fatal(err)
	}
	err = tx.Commit(Mutation{Path: "docs/decisions/outcomes.yaml", New: []byte("outcomes: []\n")})
	close()
	if err == nil {
		t.Fatal("the write followed a linked folder")
	}
	if _, err := os.Lstat(filepath.Join(tx.meta, journalName)); !os.IsNotExist(err) {
		t.Fatalf("a journal was left behind: %v", err)
	}
	if left, err := os.ReadDir(filepath.Join(repo, "target")); err != nil || len(left) != 0 {
		t.Fatalf("written through the link: %v %v", left, err)
	}
	if _, close, err = Acquire(repo); err != nil {
		t.Fatalf("the next write is blocked: %v", err)
	}
	close()
}
