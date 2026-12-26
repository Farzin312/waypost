package compmap

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const MaxStaticDiscoveryBytes = 512 * 1024 // 512 KiB per static manifest/skill file

func insideRepo(absRepo, targetPath string) error {
	repo, err := filepath.EvalSymlinks(absRepo)
	if err != nil {
		return err
	}
	target, err := filepath.EvalSymlinks(targetPath)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(repo, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("path %q resolves outside repository", targetPath)
	}
	return nil
}

// ReadBoundedRegularFile reads a regular file inside the repository up to maxBytes.
func ReadBoundedRegularFile(absRepo, targetPath string, maxBytes int) ([]byte, error) {
	info, err := os.Lstat(targetPath)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%q is not a regular file", targetPath)
	}
	if err := insideRepo(absRepo, targetPath); err != nil {
		return nil, err
	}
	if info.Size() > int64(maxBytes) {
		return nil, fmt.Errorf("%q exceeds %d bytes", targetPath, maxBytes)
	}
	rel, err := filepath.Rel(absRepo, targetPath)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenInRoot(absRepo, rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, fmt.Errorf("%q changed while opening", targetPath)
	}
	raw, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxBytes {
		return nil, fmt.Errorf("%q exceeds %d bytes", targetPath, maxBytes)
	}
	return raw, nil
}

// ReadSameRepoRegularFile follows symlinks for explicit legacy migration.
func ReadSameRepoRegularFile(repo, filename string, maxBytes int) ([]byte, error) {
	resolvedRepo, err := filepath.EvalSymlinks(repo)
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(filename); err != nil {
		return nil, err
	}
	resolved, err := filepath.EvalSymlinks(filename)
	if err != nil {
		return nil, fmt.Errorf("cannot resolve legacy file %q: %v", filename, err)
	}
	if err := insideRepo(resolvedRepo, resolved); err != nil {
		return nil, err
	}
	if resolved == resolvedRepo {
		return nil, fmt.Errorf("%q resolves to the repository directory", filename)
	}
	return ReadBoundedRegularFile(resolvedRepo, resolved, maxBytes)
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}
