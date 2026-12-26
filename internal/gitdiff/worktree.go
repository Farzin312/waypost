package gitdiff

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// WorktreeIdentity resolves project location and HEAD in one invocation.
func WorktreeIdentity(repo string) (dir, prefix, head string, ok bool) {
	raw, err := Git(repo, "rev-parse", "--path-format=absolute", "--git-dir", "--is-inside-work-tree", "--show-prefix", "--revs-only", "HEAD^{commit}")
	if err != nil {
		return "", "", "", false
	}
	// --show-prefix emits an empty line for the worktree root.
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(lines) < 3 || lines[1] != "true" {
		return "", "", "", false
	}
	if len(lines) > 3 && ValidSHA(lines[len(lines)-1]) {
		head, lines = lines[len(lines)-1], lines[:len(lines)-1]
	}
	return lines[0], strings.Join(lines[2:], "\n"), head, true
}

// WorktreeChanges returns repo-relative paths whose worktree stat or mode differs from the index.
// A cached blob is safe only when the entry also has a normal index stage and flags.
func WorktreeChanges(repo string) (map[string]bool, error) {
	opts, err := inertFilters(repo)
	if err != nil {
		return nil, err
	}
	raw, err := Git(repo, append(opts, "-c", "core.filemode=true", "-c", "core.trustctime=true", "-c", "core.checkStat=default",
		"diff-files", "--relative", "--ignore-submodules=dirty", "--no-ext-diff", "--no-textconv", "--name-only", "-z", "--", ".")...)
	changed := make(map[string]bool)
	for name := range bytes.SplitSeq(raw, []byte{0}) {
		if len(name) > 0 {
			changed[string(name)] = true
		}
	}
	return changed, err
}

// SubmoduleState checks a populated gitlink and the ones inside it. Each uses
// its own inert filter configuration. An uninitialized directory has no worktree state.
func SubmoduleState(repo, rel string) (head string, dirty bool, err error) {
	dir := filepath.Join(repo, filepath.FromSlash(rel))
	if _, err := os.Lstat(filepath.Join(dir, ".git")); errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	} else if err != nil {
		return "", false, err
	}
	head, err = ResolveCommit(dir, "HEAD")
	if err != nil {
		return "", false, err
	}
	opts, err := inertFilters(dir)
	if err != nil {
		return "", false, err
	}
	raw, err := Git(dir, append(opts, "status", "--porcelain", "-z", "--untracked-files=all", "--ignore-submodules=dirty")...)
	if err != nil || len(raw) > 0 {
		return head, len(raw) > 0, err
	}
	// Git would run the filters of a nested submodule, so visit each one here.
	raw, err = Git(dir, "ls-files", "--stage", "-z")
	if err != nil {
		return "", false, err
	}
	for entry := range bytes.SplitSeq(raw, []byte{0}) {
		meta, name, ok := strings.Cut(string(entry), "\t")
		if !ok || !strings.HasPrefix(meta, "160000 ") {
			continue
		}
		if _, dirty, err := SubmoduleState(dir, name); err != nil || dirty {
			return head, dirty, err
		}
	}
	return head, false, nil
}
