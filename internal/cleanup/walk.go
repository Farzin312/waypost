package cleanup

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/repopath"
)

// The walk stops at the first limit it meets, so no folder can hold it up.
type walkLimits struct {
	files, depth int
	time         time.Duration
}

var localLimits = walkLimits{files: 200_000, depth: 64, time: 10 * time.Second}

// realPath accepts a path inside the repository whose every part is a real file
// or folder. A link could lead anywhere, and deleting through one would too.
func realPath(repo, name, rel string) error {
	if rel != filepath.ToSlash(rel) || strings.Contains(rel, `\`) || filepath.IsAbs(rel) || filepath.VolumeName(rel) != "" || !repopath.Valid(rel) || path.Clean(rel) == "." {
		return fmt.Errorf("%s %q %w", name, rel, errOutside)
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		return err
	}
	defer root.Close()
	part := ""
	for segment := range strings.SplitSeq(rel, "/") {
		if strings.EqualFold(segment, ".git") {
			return fmt.Errorf("%s %q is inside Git's own folder", name, rel)
		}
		part = path.Join(part, segment)
		info, err := root.Lstat(filepath.FromSlash(part))
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s %q does not exist", name, rel)
		}
		if err != nil {
			return fmt.Errorf("%s %q: %w", name, rel, err)
		}
		if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return fmt.Errorf("%s %q goes through the link %s, give the real path", name, rel, part)
		}
	}
	return nil
}

// usage is what a walk learns from names and sizes. It opens no file.
type usage struct {
	files, links int
	bytes        int64
	newest       time.Time
	nested       string // another Git repository
	stopped      string // why the walk ended early
	unread       int
}

func measure(repo, rel string, limits walkLimits) (usage, error) {
	var u usage
	root, err := os.OpenRoot(repo)
	if err != nil {
		return u, err
	}
	defer root.Close()
	deadline := time.Now().Add(limits.time)
	type dir struct {
		rel   string
		depth int
	}
	seen := 0
	for queue := []dir{{rel, 0}}; len(queue) > 0; {
		at := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		// Between listing a folder and opening it, a link could take its place.
		if info, err := root.Lstat(filepath.FromSlash(at.rel)); err != nil || !info.IsDir() {
			u.unread++
			continue
		}
		here, err := root.OpenRoot(filepath.FromSlash(at.rel))
		if err != nil {
			u.unread++
			continue
		}
		f, err := here.Open(".")
		if err != nil {
			_ = here.Close()
			u.unread++
			continue
		}
		for {
			names, err := f.Readdirnames(256)
			for _, name := range names {
				if seen++; seen > limits.files {
					u.stopped = fmt.Sprintf("the walk stopped after %d entries", limits.files)
				} else if time.Now().After(deadline) {
					u.stopped = fmt.Sprintf("the walk stopped after %s", limits.time)
				}
				if u.stopped != "" {
					_, _ = f.Close(), here.Close()
					return u, nil
				}
				child := path.Join(at.rel, name)
				info, err := here.Lstat(name)
				switch {
				case err != nil:
					u.unread++
				case info.Mode()&os.ModeSymlink != 0:
					u.links++
				case info.IsDir() && at.depth+1 >= limits.depth:
					u.unread++
				case info.IsDir():
					queue = append(queue, dir{child, at.depth + 1})
				default:
					u.files++
					u.bytes += info.Size()
				}
				if err == nil {
					if strings.EqualFold(name, ".git") && u.nested == "" {
						u.nested = at.rel
					}
					if info.ModTime().After(u.newest) && !info.IsDir() {
						u.newest = info.ModTime()
					}
				}
			}
			if err != nil {
				if err != io.EOF {
					u.unread++
				}
				break
			}
		}
		_, _ = f.Close(), here.Close()
	}
	return u, nil
}

// localDir always asks. What Git does not hold cannot be brought back, and only
// a person knows whether a cache is one.
func (e *evaluation) localDir(rel string) (*Candidate, error) {
	rel = strings.TrimSuffix(rel, "/")
	if err := realPath(e.p.View.Repo, "--local-dir", rel); err != nil {
		return nil, err
	}
	u, err := measure(e.p.View.Repo, rel, localLimits)
	if err != nil {
		return nil, err
	}
	if info, err := os.Lstat(filepath.Join(e.p.View.Repo, filepath.FromSlash(rel))); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("--local-dir %q is not a folder", rel)
	}
	c := &Candidate{Kind: "local_dir", ID: rel, Path: rel, Disposition: AskOwner, Files: u.files, Bytes: u.bytes, AtLeast: u.stopped != "" || u.unread > 0, recommended: SafeToPrune}
	tracked, same := 0, sameFolder(e.p.View.Repo, rel)
	for name, file := range e.p.View.Files {
		if file.Tracked && (holds(rel, name) || same(name)) {
			tracked++
		}
	}
	ignored := e.git && ignoredByGit(e.p.View.Repo, rel)
	switch {
	case tracked > 0:
		c.because("tracked_files", "Git tracks %d file(s) in it", tracked)
	case !ignored:
		c.because("not_ignored", "Git does not ignore it, so it may hold work that nobody committed")
	default:
		c.because("local_cache", "Git ignores it, so no commit or tag can bring it back")
	}
	if u.nested != "" {
		c.because("nested_repository", "%s is another Git repository", u.nested)
	}
	if !u.newest.IsZero() {
		c.because("last_written", "last written on %s", u.newest.UTC().Format(time.DateOnly))
	}
	if u.links > 0 {
		c.because("links", "%d link(s) in it were not followed", u.links)
	}
	incomplete := u.stopped != "" || u.unread > 0
	if incomplete {
		c.because("walk_incomplete", "part of it was not looked at, so what it holds is not known")
	}
	if u.stopped != "" {
		c.CoverageGaps = append(c.CoverageGaps, u.stopped)
	}
	if u.unread > 0 {
		c.CoverageGaps = append(c.CoverageGaps, fmt.Sprintf("%d folder(s) could not be read or were too deep", u.unread))
	}
	c.CoverageGaps = append(c.CoverageGaps, "whether a running program uses it is not checked")
	switch {
	case tracked > 0 || !ignored || u.nested != "" || incomplete:
		c.recommended = KeepAsEvidence
	case !printable(rel):
		c.Suggested = []string{fmt.Sprintf("remove %q by hand: its name holds a character that a terminal does not show, so no command is printed", rel)}
	default:
		c.Suggested = []string{"rm -r -- " + quote(rel)}
	}
	return c, nil
}

// holds reports whether a file lies in a folder. It ignores case, because most
// macOS and Windows disks do: there .Cache and .cache are the same folder.
func holds(dir, name string) bool {
	parts, depth := strings.Split(name, "/"), strings.Count(dir, "/")+1
	return len(parts) > depth && strings.EqualFold(strings.Join(parts[:depth], "/"), dir)
}

// sameFolder asks the disk whether a file lies in a folder. Git can record a name
// with composed letters that this disk also finds with decomposed ones.
func sameFolder(repo, dir string) func(name string) bool {
	want, err := os.Lstat(filepath.Join(repo, filepath.FromSlash(dir)))
	depth, known := strings.Count(dir, "/")+1, make(map[string]bool)
	return func(name string) bool {
		parts := strings.Split(name, "/")
		if err != nil || len(parts) <= depth {
			return false
		}
		parent := strings.Join(parts[:depth], "/")
		same, seen := known[parent]
		if !seen {
			info, err := os.Lstat(filepath.Join(repo, filepath.FromSlash(parent)))
			same = err == nil && os.SameFile(want, info)
			known[parent] = same
		}
		return same
	}
}

func ignoredByGit(repo, rel string) bool {
	_, err := gitdiff.Git(repo, "check-ignore", "-q", "--", rel+"/")
	return err == nil
}

// quote makes one shell word.
func quote(word string) string {
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}
