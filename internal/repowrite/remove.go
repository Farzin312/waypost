package repowrite

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/Farzin312/waypost/internal/repopath"
)

// LinkInside reports whether a relative symlink target stays in the repository.
// It compares names only and never follows a link.
func LinkInside(rel, target string) bool {
	return target != "" && !path.IsAbs(target) && !strings.ContainsAny(target, "\\:\x00") &&
		repopath.Valid(path.Join(path.Dir(rel), target))
}

func (t *Transaction) realParents(rel string) error {
	for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
		info, err := t.root.Lstat(dir)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("%q has an unsafe parent %q", rel, dir)
		}
	}
	return nil
}

// RemoveEmptyDirs removes directories left empty by a committed transaction.
// List children before their parents. It never removes a file or follows a link.
func (t *Transaction) RemoveEmptyDirs(dirs ...string) error {
	for _, dir := range dirs {
		if !repopath.Valid(dir) {
			return fmt.Errorf("invalid directory %q", dir)
		}
		if err := t.realParents(dir); err != nil {
			return err
		}
		info, err := t.root.Lstat(dir)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("%q is no longer a directory", dir)
		}
		if err := t.root.Remove(dir); err != nil {
			return err
		}
		if err := flushDir(filepath.Join(t.repo, filepath.Dir(dir))); err != nil {
			return err
		}
	}
	return nil
}
