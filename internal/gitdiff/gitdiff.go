package gitdiff

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Change describes one git status entry (preserving both old and new paths on renames).
type Change struct {
	Status  string `json:"status"` // A, M, D, R, C, T, U
	Path    string `json:"path"`
	OldPath string `json:"old_path,omitempty"`
}

// Snapshot captures repository git identity and changed paths relative to a base ref.
// TargetSHA is the resolved tip commit of BaseRef (used for base-branch policy authority),
// while BaseSHA is the merge-base commit (used as the diff starting point).
type Snapshot struct {
	IsGitRepo      bool     `json:"is_git_repo"`
	HeadSHA        string   `json:"head_sha"`
	TreeHash       string   `json:"tree_hash"`
	BaseRef        string   `json:"base_ref,omitempty"`
	TargetSHA      string   `json:"target_sha,omitempty"`
	BaseSHA        string   `json:"base_sha,omitempty"`
	Dirty          bool     `json:"dirty"`
	Changes        []Change `json:"changes,omitempty"`
	AffectedPaths  []string `json:"affected_paths,omitempty"` // Sorted unique union of Path and OldPath
	MergeBaseError string   `json:"merge_base_error,omitempty"`
}

// Inspect computes git identity, dirty state, and changed paths against baseRef.
// Uses NUL-delimited (`-z`) git output so non-ASCII and special filenames are never C-quoted.
func Inspect(repoDir, baseRef, mode string) (*Snapshot, error) {
	snap := &Snapshot{BaseRef: baseRef}
	_, _, head, isGit := WorktreeIdentity(repoDir)
	if !isGit {
		return snap, nil
	}
	return InspectWorktree(repoDir, baseRef, mode, head)
}

func InspectWorktree(repoDir, baseRef, mode, head string) (*Snapshot, error) {
	snap := &Snapshot{BaseRef: baseRef, IsGitRepo: true, HeadSHA: head}
	if mode == "ci" {
		if !ValidSHA(head) {
			return snap, errors.New("CI requires a committed HEAD")
		}
		tree, err := runGit(repoDir, "rev-parse", "--verify", head+"^{tree}")
		if err != nil {
			return snap, err
		}
		snap.TreeHash = strings.TrimSpace(tree)
	} else if ValidSHA(head) {
		tree, _ := runGit(repoDir, "rev-parse", "--verify", head+"^{tree}")
		snap.TreeHash = strings.TrimSpace(tree)
	}
	filterArgs, err := inertFilters(repoDir)
	if err != nil {
		return snap, err
	}
	statusOut, err := runGitBytes(repoDir, append(filterArgs, "status", "--porcelain", "-z", "--untracked-files=all", "--ignore-submodules=dirty", "--", ".")...)
	if err != nil {
		return snap, fmt.Errorf("git status: %w", err)
	}
	snap.Dirty = len(statusOut) > 0
	if mode == "ci" {
		flags, err := runGitBytes(repoDir, "ls-files", "-v", "--stage", "-z", "--", ".")
		if err != nil {
			return snap, fmt.Errorf("git index inventory: %w", err)
		}
		for record := range bytes.SplitSeq(flags, []byte{0}) {
			if len(record) <= 2 {
				continue
			}
			meta, name, ok := strings.Cut(string(record[2:]), "\t")
			if !ok {
				return snap, errors.New("malformed Git index entry")
			}
			if record[0] == 'S' || record[0] >= 'a' && record[0] <= 'z' {
				return snap, fmt.Errorf("Git index hides worktree changes for %q", name)
			}
			if strings.HasPrefix(meta, "160000 ") {
				_, dirty, err := SubmoduleState(repoDir, name)
				if err != nil {
					return snap, fmt.Errorf("submodule %q: %w", name, err)
				}
				snap.Dirty = snap.Dirty || dirty
			}
		}
	}

	// Resolve target commit and strict merge-base.
	var diffBase string
	if baseRef != "" {
		target, targetErr := head, error(nil)
		if baseRef != "HEAD" || head == "" {
			target, targetErr = ResolveCommit(repoDir, baseRef)
		}
		if targetErr != nil {
			snap.MergeBaseError = fmt.Sprintf("unable to resolve base ref %q: %v", baseRef, targetErr)
			return snap, nil
		}
		snap.TargetSHA = strings.TrimSpace(target)
		mb, err := head, error(nil)
		if snap.TargetSHA != head {
			mb, err = runGit(repoDir, "merge-base", snap.TargetSHA, head)
		}
		if err != nil {
			snap.MergeBaseError = fmt.Sprintf("unable to compute merge-base between %q and HEAD: %v", baseRef, err)
			return snap, nil
		}
		diffBase = strings.TrimSpace(mb)
		snap.BaseSHA = diffBase
	} else if mode != "ci" {
		for _, candidate := range defaultBases(repoDir, head) {
			if rev, err := ResolveCommit(repoDir, candidate.ref); err == nil {
				targetSHA := strings.TrimSpace(rev)
				mb, mbErr := head, error(nil)
				if targetSHA != head {
					mb, mbErr = runGit(repoDir, "merge-base", targetSHA, head)
				}
				if mbErr == nil {
					snap.BaseRef = candidate.name
					snap.TargetSHA = targetSHA
					diffBase = strings.TrimSpace(mb)
					snap.BaseSHA = diffBase
					break
				}
			}
		}
	}

	pathSet := make(map[string]bool)
	addChange := func(ch Change) {
		snap.Changes = append(snap.Changes, ch)
		if ch.Path != "" {
			pathSet[filepath.ToSlash(ch.Path)] = true
		}
		if ch.OldPath != "" {
			pathSet[filepath.ToSlash(ch.OldPath)] = true
		}
	}

	if diffBase != "" {
		args := []string{"-c", "core.quotepath=false", "diff", "--ignore-submodules=dirty", "--no-ext-diff", "--no-textconv", "-M", "--name-status", "-z"}
		if mode == "ci" {
			args = append(args, diffBase, head)
		} else {
			args = append(args, diffBase)
		}
		out, err := runGitBytes(repoDir, append(filterArgs, append(args, "--", ".")...)...)
		if err != nil {
			return snap, fmt.Errorf("git diff: %w", err)
		}
		for _, ch := range ParseNameStatusZ(out) {
			addChange(ch)
		}
	} else if snap.HeadSHA != "" {
		out, err := runGitBytes(repoDir, append(filterArgs, "-c", "core.quotepath=false", "diff", "--ignore-submodules=dirty", "--no-ext-diff", "--no-textconv", "-M", "--name-status", "-z", "HEAD", "--", ".")...)
		if err != nil {
			return snap, fmt.Errorf("git diff: %w", err)
		}
		{
			for _, ch := range ParseNameStatusZ(out) {
				addChange(ch)
			}
		}
	}

	// Include untracked files in local mode (NUL-delimited).
	if mode != "ci" {
		records := bytes.Split(statusOut, []byte{0})
		for i := 0; i < len(records); i++ {
			record := records[i]
			if len(record) < 4 {
				continue
			}
			code, norm := string(record[:2]), string(record[3:])
			if code == "??" && !pathSet[norm] {
				addChange(Change{Status: "A", Path: norm})
			}
			if strings.ContainsAny(code, "RC") {
				i++
			}
		}
	}

	snap.AffectedPaths = make([]string, 0, len(pathSet))
	for p := range pathSet {
		snap.AffectedPaths = append(snap.AffectedPaths, p)
	}
	sort.Strings(snap.AffectedPaths)
	return snap, nil
}

// baseRef is a ref to compare with. The full name keeps a tag or a nested
// branch from standing in for the branch that name shows.
type baseRef struct{ name, ref string }

// defaultBases orders the refs to compare with when nobody names a base. A
// pushed work branch tracks its own remote copy, which hides everything already
// pushed, so its upstream counts only when that is a shared or a local branch.
// Otherwise the shared branch it left most recently comes first.
func defaultBases(repoDir, head string) []baseRef {
	list := func(args ...string) []string {
		out, _ := runGit(repoDir, args...)
		return strings.Fields(out)
	}
	first := func(args ...string) string { return strings.Join(list(args...), "") }

	const heads, remotes = "refs/heads/", "refs/remotes/"
	shared := []string{"main", "master", "dev", "develop"}
	var defaults, prefixes []string
	for _, remote := range list("remote") {
		prefix := remotes + remote + "/"
		prefixes = append(prefixes, prefix)
		ref := first("symbolic-ref", "--quiet", prefix+"HEAD")
		if name, ok := strings.CutPrefix(ref, prefix); ok {
			defaults = append(defaults, ref)
			if !slices.Contains(shared, name) {
				shared = append(shared, name)
			}
		}
	}
	branch := strings.TrimPrefix(first("symbolic-ref", "--quiet", "HEAD"), heads)
	onShared := slices.Contains(shared, branch)
	tracked := strings.TrimPrefix(first("config", "--get", "branch."+branch+".merge"), heads)

	var bases []baseRef
	if onShared || slices.Contains(shared, tracked) || first("config", "--get", "branch."+branch+".remote") == "." {
		bases = append(bases, baseRef{"@{upstream}", "@{upstream}"})
	}
	var wanted []string
	for _, name := range shared {
		if onShared && name != branch {
			continue
		}
		for _, prefix := range prefixes {
			wanted = append(wanted, prefix+name)
		}
		if !onShared {
			wanted = append(wanted, heads+name)
		}
	}
	type candidate struct {
		baseRef
		rank [4]int
	}
	var found []candidate
	if len(wanted) > 0 {
		for _, ref := range list(append([]string{"for-each-ref", "--format=%(refname)"}, wanted...)...) {
			// Git also lists refs below a wanted name, such as dev/topic for dev.
			order := slices.Index(wanted, ref)
			if order < 0 {
				continue
			}
			ahead, err := strconv.Atoi(first("rev-list", "--count", ref+".."+head))
			if err != nil {
				continue
			}
			c := candidate{baseRef{strings.TrimPrefix(strings.TrimPrefix(ref, remotes), heads), ref}, [4]int{0, ahead, 1, order}}
			if strings.HasPrefix(ref, heads) {
				c.rank[0] = 1 // A stale local copy never outranks a remote branch.
			}
			if slices.Contains(defaults, ref) {
				c.rank[2] = 0
			}
			found = append(found, c)
		}
	}
	slices.SortFunc(found, func(a, b candidate) int { return slices.Compare(a.rank[:], b.rank[:]) })
	for _, c := range found {
		bases = append(bases, c.baseRef)
	}
	return append(bases, baseRef{"origin/main", remotes + "origin/main"}, baseRef{"main", heads + "main"}, baseRef{"master", heads + "master"})
}
