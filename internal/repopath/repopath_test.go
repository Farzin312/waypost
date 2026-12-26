package repopath

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestLinkedFolderIsNotAMissingFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires symlink privilege")
	}
	repo := t.TempDir()
	for _, dir := range []string{".git", "real"} {
		if err := os.Mkdir(filepath.Join(repo, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(".git", filepath.Join(repo, "docs")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for rel, missing := range map[string]bool{
		"docs/x.yaml": false, "docs/decisions/x.yaml": false, "docs/a/b/c.yaml": false, "file/a/b": false,
		"real/x.yaml": true, "real/a/b.yaml": true, "none/a/b.yaml": true,
	} {
		_, err := Read(repo, rel, 10)
		if err == nil || errors.Is(err, fs.ErrNotExist) != missing {
			t.Errorf("Read(%s) = %v", rel, err)
		}
		if err = CheckRegular(repo, rel); err == nil || errors.Is(err, fs.ErrNotExist) != missing {
			t.Errorf("CheckRegular(%s) = %v", rel, err)
		}
	}
}
