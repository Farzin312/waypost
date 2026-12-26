// Package repoview describes working and committed repository inputs without executing code.
package repoview

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/repopath"
)

type File struct {
	Path      string
	Mode      string
	Blob      string
	Size      int64
	Tracked   bool
	Clean     bool
	Submodule string
}

func (f File) Regular() bool { return f.Mode == "100644" || f.Mode == "100755" }

type Identity struct {
	Kind string `json:"kind"`
	SHA  string `json:"sha,omitempty"`
}

type View struct {
	Repo string
	Identity
	Files  map[string]File
	Index  []byte
	GitDir string
	Prefix string
	store  *Store
}

func Working(repo string) (*View, error) {
	view := &View{Repo: repo, Identity: Identity{Kind: "worktree"}, Files: make(map[string]File)}
	add := func(rel string, tracked bool, info fs.FileInfo) {
		entry := File{Path: rel, Tracked: tracked, Size: info.Size()}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			entry.Mode = "120000"
		case info.Mode().IsRegular():
			entry.Mode = "100644"
			if info.Mode()&0o111 != 0 {
				entry.Mode = "100755"
			}
		}
		view.Files[rel] = entry
	}
	dir, prefix, head, isGit := gitdiff.WorktreeIdentity(repo)
	if !isGit {
		err := filepath.WalkDir(repo, func(full string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				switch d.Name() {
				case ".git", "node_modules", ".venv":
					return filepath.SkipDir
				}
				return nil
			}
			rel, err := filepath.Rel(repo, full)
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			add(filepath.ToSlash(rel), false, info)
			return nil
		})
		return view, err
	}
	view.GitDir, view.Prefix, view.SHA = dir, prefix, head
	raw, err := gitdiff.Git(repo, "ls-files", "-v", "--stage", "--cached", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for record := range bytes.SplitSeq(raw, []byte{0}) {
		if len(record) == 0 {
			continue
		}
		if len(record) < 3 || record[1] != ' ' {
			return nil, fmt.Errorf("invalid Git index entry %q", record)
		}
		rel := string(record[2:])
		tracked := record[0] != '?'
		var fields []string
		if tracked {
			meta, name, ok := strings.Cut(rel, "\t")
			fields = strings.Fields(meta)
			if !ok || len(fields) != 3 || !gitdiff.ValidSHA(fields[1]) {
				return nil, fmt.Errorf("invalid Git index entry %q", record)
			}
			rel = name
			view.Index = append(view.Index, record...)
			view.Index = append(view.Index, 0)
		}
		if !validName(rel) {
			return nil, fmt.Errorf("invalid Git inventory path %q", rel)
		}
		if _, duplicate := view.Files[rel]; duplicate {
			continue
		}
		info, err := root.Lstat(filepath.FromSlash(rel))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("inspect %q: %w", rel, err)
		}
		add(rel, tracked, info)
		if tracked {
			entry := view.Files[rel]
			if fields[0] == "160000" && info.IsDir() {
				entry.Mode = fields[0]
			}
			entry.Blob = fields[1]
			entry.Clean = record[0] == 'H' && fields[2] == "0" && entry.Mode == fields[0]
			view.Files[rel] = entry
		}
	}
	return view, nil
}

func validName(name string) bool {
	return name != "." && !strings.HasPrefix(name, "/") && filepath.ToSlash(filepath.Clean(name)) == name &&
		name != ".." && !strings.HasPrefix(name, "../")
}

func (v *View) Paths() []string {
	out := make([]string, 0, len(v.Files))
	for name := range v.Files {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// Inventory retains non-regular entries so their use can be diagnosed.
func (v *View) Inventory() map[string]bool {
	out := make(map[string]bool, len(v.Files))
	for name := range v.Files {
		out[name] = true
	}
	return out
}

func (v *View) Lookup(rel string, limit int) ([]byte, bool, error) {
	entry, ok := v.Files[rel]
	if !ok {
		return nil, false, nil
	}
	if !entry.Regular() {
		return nil, true, fmt.Errorf("%q must be a regular file", rel)
	}
	if entry.Size > int64(limit) {
		return nil, true, fmt.Errorf("%q exceeds %d bytes", rel, limit)
	}
	var raw []byte
	var err error
	if v.store == nil {
		raw, err = repopath.Read(v.Repo, rel, limit)
	} else {
		raw, err = v.store.object(entry.Blob, "blob", entry.Size, limit)
	}
	return raw, true, err
}

func (v *View) Read(rel string, limit int) ([]byte, error) {
	raw, ok, err := v.Lookup(rel, limit)
	if !ok {
		return nil, fmt.Errorf("%s: %w", rel, fs.ErrNotExist)
	}
	return raw, err
}

// CachedParse reuses immutable, path-independent parses for a blob and grammar.
func (v *View) CachedParse(rel, grammar string, dst any) bool {
	e := v.Files[rel]
	if v.store == nil || e.Blob == "" {
		return false
	}
	value, ok := v.store.parsed[[2]string{e.Blob, grammar}]
	if ok {
		reflect.ValueOf(dst).Elem().Set(reflect.ValueOf(value))
	}
	return ok
}

func (v *View) CacheParse(rel, grammar string, value any) {
	e := v.Files[rel]
	if v.store == nil || e.Blob == "" || len(v.store.parsed) >= 32768 {
		return
	}
	if v.store.parsed == nil {
		v.store.parsed = make(map[[2]string]any)
	}
	v.store.parsed[[2]string{e.Blob, grammar}] = value
}

// GitDir returns the metadata directory of this worktree without resolving
// a linked worktree to its common Git directory.
func GitDir(repo string) (string, error) {
	raw, err := gitdiff.Git(repo, "rev-parse", "--path-format=absolute", "--git-dir")
	if err != nil {
		return "", err
	}
	dir := strings.TrimSuffix(string(raw), "\n")
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("Git directory is not absolute")
	}
	return dir, nil
}

// GitPrefix is the project directory's path relative to the Git worktree root.
func GitPrefix(repo string) (string, error) {
	raw, err := gitdiff.Git(repo, "rev-parse", "--show-prefix")
	return strings.TrimSuffix(string(raw), "\n"), err
}

// MaxLinkBytes bounds symlink targets in both repository views.
const MaxLinkBytes = 4096

// ReadLink returns the literal target without resolving any symlink.
func (v *View) ReadLink(rel string) (string, bool, error) {
	if !repopath.Valid(rel) {
		return "", false, fmt.Errorf("invalid repository path %q", rel)
	}
	entry, ok := v.Files[rel]
	if !ok || entry.Mode != "120000" {
		return "", false, nil
	}
	if entry.Size > MaxLinkBytes {
		return "", true, fmt.Errorf("%q exceeds %d link bytes", rel, MaxLinkBytes)
	}
	if v.store != nil {
		raw, err := v.store.object(entry.Blob, "blob", entry.Size, MaxLinkBytes)
		return string(raw), true, err
	}
	root, err := os.OpenRoot(v.Repo)
	if err != nil {
		return "", true, err
	}
	defer root.Close()
	for parent := path.Dir(rel); parent != "."; parent = path.Dir(parent) {
		if _, exists := v.Files[parent]; exists {
			return "", true, fmt.Errorf("%q has an unsafe parent %q", rel, parent)
		}
		info, err := root.Lstat(filepath.FromSlash(parent))
		if err != nil {
			return "", true, err
		}
		if !info.IsDir() {
			return "", true, fmt.Errorf("%q has an unsafe parent %q", rel, parent)
		}
	}
	name := filepath.FromSlash(rel)
	info, err := root.Lstat(name)
	if err != nil {
		return "", true, err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return "", true, fmt.Errorf("%q is no longer a symlink", rel)
	}
	target, err := root.Readlink(name)
	if len(target) > MaxLinkBytes {
		return "", true, fmt.Errorf("%q exceeds %d link bytes", rel, MaxLinkBytes)
	}
	return target, true, err
}
