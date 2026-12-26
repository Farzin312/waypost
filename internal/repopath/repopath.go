// Package repopath validates and reads bounded repository-relative inputs.
package repopath

import (
	"cmp"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const MaxPolicyBytes = 4 << 20

func Valid(rel string) bool {
	return fs.ValidPath(rel) && rel != "." && filepath.IsLocal(rel) &&
		!strings.ContainsAny(rel, "\\:\x00") && !strings.EqualFold(strings.Split(rel, "/")[0], ".git")
}

// Read rejects symlinks in every path component and bounds dynamic file sizes.
func Read(repo, rel string, limit int) ([]byte, error) {
	if !Valid(rel) {
		return nil, fmt.Errorf("invalid repository path %q", rel)
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return ReadRoot(root, rel, limit)
}

// ReadRoot reads a bounded regular file from an already opened directory.
func ReadRoot(root *os.Root, rel string, limit int) ([]byte, error) {
	file, err := OpenRegular(root, rel)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || info.Size() > int64(limit) {
		return nil, cmp.Or(err, fmt.Errorf("%q exceeds %d bytes", rel, limit))
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if len(data) > limit {
		return nil, fmt.Errorf("%q exceeds %d bytes", rel, limit)
	}
	return data, err
}

// CheckParents requires every folder above rel to be a real directory. It walks
// down from the root, so a symlink is reported even when what it should lead to
// does not exist. fs.ErrNotExist means that the folders above the first missing
// one are real.
func CheckParents(root *os.Root, rel string) error {
	for n := range len(rel) {
		if rel[n] != '/' {
			continue
		}
		info, err := root.Lstat(filepath.FromSlash(rel[:n]))
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%q has an unsafe parent %q", rel, rel[:n])
		}
	}
	return nil
}

// OpenRegular opens a regular file below root. A symlink in any component is an
// error, even one that stays inside.
func OpenRegular(root *os.Root, rel string) (*os.File, error) {
	if !Valid(rel) {
		return nil, fmt.Errorf("invalid repository path %q", rel)
	}
	if err := CheckParents(root, rel); err != nil {
		return nil, err
	}
	name := filepath.FromSlash(rel)
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%q is not a regular file", rel)
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	opened, err := file.Stat()
	if err == nil && !os.SameFile(info, opened) {
		err = fmt.Errorf("%q changed while opening", rel)
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func ValidateGlob(pattern string) error {
	clean := strings.TrimPrefix(pattern, "./")
	if !Valid(clean) {
		return fmt.Errorf("invalid repository glob %q", pattern)
	}
	for _, segment := range strings.Split(clean, "/") {
		if _, err := path.Match(segment, ""); err != nil {
			return fmt.Errorf("invalid repository glob %q: %w", pattern, err)
		}
	}
	return nil
}

// CheckRegular rejects symlinks in a path or its parents without reading contents.
func CheckRegular(repo, rel string) error {
	if !Valid(rel) {
		return fmt.Errorf("invalid repository path %q", rel)
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := CheckParents(root, rel); err != nil {
		return err
	}
	info, err := root.Lstat(filepath.FromSlash(rel))
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("%q is not a regular repository file", rel)
	}
	return err
}
