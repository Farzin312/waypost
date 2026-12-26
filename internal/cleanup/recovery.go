package cleanup

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/repoview"
)

const remoteTimeout = 8 * time.Second

// Recovery says whether an archive tag could bring the files back.
type Recovery struct {
	Tag    string `json:"tag,omitempty"`
	Commit string `json:"commit,omitempty"`
	// State is verified, behind, missing, none, or moved when the remote has the
	// tag on another commit.
	State string `json:"state"`
	// Remote is pushed, local-only, moved, no-remote or unknown.
	Remote  string `json:"remote,omitempty"`
	Changed int    `json:"changed_files,omitempty"` // files that differ from the tag
	Commits int    `json:"commits_since,omitempty"` // commits to these files since the tag
}

func (r Recovery) held() bool { return r.State == "verified" }

func (r Recovery) String() string {
	switch r.State {
	case "none":
		return "no archive tag"
	case "missing":
		return "the tag " + r.Tag + " does not exist here"
	case "behind":
		return fmt.Sprintf("the tag %s is behind (%d changed file(s), %d later commit(s))", r.Tag, r.Changed, r.Commits)
	}
	text := "the tag " + r.Tag + " holds every file"
	switch r.Remote {
	case "pushed":
		return text + " and is pushed"
	case "local-only":
		return text + ", but only on this machine"
	case "no-remote":
		return text + ", but this repository has no remote"
	case "moved":
		return text + ", but the remote has that tag on another commit"
	}
	return text + "; the remote could not be asked whether it has it"
}

// archive is what one tag holds, read once.
type archive struct {
	commit  string
	files   map[string]repoview.File
	touched map[string][]string // file to the commits after the tag
	remote  string
	err     error
}

func (e *evaluation) recovery(t *target) {
	t.Recovery = &Recovery{State: "none"}
	if t.lifecycle == nil || t.lifecycle.ArchiveTag == "" || !e.git {
		if e.git && len(t.files) > 0 {
			t.because("not_archived", "no archive_tag says where to find it afterwards")
		}
		return
	}
	r := t.Recovery
	r.Tag = t.lifecycle.ArchiveTag
	a := e.archive(r.Tag)
	if a.err != nil {
		r.State = "missing"
		t.because("not_archived", "the tag %s could not be read: %v", r.Tag, a.err)
		return
	}
	r.Commit = a.commit
	for _, rel := range t.files {
		now, then := e.p.View.Files[rel], a.files[rel]
		if now.Blob == "" || now.Blob != then.Blob || now.Mode != then.Mode {
			r.Changed++
		}
	}
	commits := make(map[string]bool)
	for rel, list := range a.touched {
		if t.inside(rel) {
			for _, sha := range list {
				commits[sha] = true
			}
		}
	}
	r.Commits = len(commits)
	if r.Changed > 0 || r.Commits > 0 {
		r.State = "behind"
		t.because("not_archived", "%s", r)
		return
	}
	r.State = "verified"
	if a.remote == "" {
		a.remote = remoteTag(e.p.View.Repo, r.Tag, a.commit)
	}
	if r.Remote = a.remote; r.Remote == "moved" {
		r.State = "moved"
		t.because("tag_moved", "%s", r)
	}
}

func (e *evaluation) archive(tag string) *archive {
	if a := e.tags[tag]; a != nil {
		return a
	}
	a := &archive{touched: make(map[string][]string)}
	e.tags[tag] = a
	repo := e.p.View.Repo
	if a.commit, a.err = gitdiff.ResolveCommit(repo, "refs/tags/"+tag); a.err != nil {
		return a
	}
	store := repoview.NewStore(repo)
	defer store.Close()
	view, err := store.Tree(a.commit)
	if err != nil {
		a.err = err
		return a
	}
	a.files = view.Files
	raw, err := gitdiff.Git(repo, "log", "-z", "--no-show-signature", "--no-notes", "--no-color", "--relative", "--no-renames", "--no-ext-diff", "--no-textconv",
		"--diff-merges=off", "--name-only", "--format=%x01%H", a.commit+"..HEAD", "--", ".")
	if err != nil {
		a.err = err
		return a
	}
	sha := ""
	for field := range bytes.SplitSeq(raw, []byte{0}) {
		name := strings.TrimPrefix(string(field), "\n")
		if next, ok := strings.CutPrefix(name, "\x01"); ok {
			sha = strings.TrimSpace(next)
		} else if name != "" {
			a.touched[name] = append(a.touched[name], sha)
		}
	}
	return a
}

// remoteTag asks the remote for one tag. It never waits for a password, and an
// answer that does not come is reported as unknown.
func remoteTag(repo, tag, commit string) string {
	raw, err := gitdiff.Git(repo, "remote")
	remotes := strings.Fields(string(raw))
	if err != nil {
		return "unknown"
	}
	if len(remotes) == 0 {
		return "no-remote"
	}
	remote := remotes[0]
	if slices.Contains(remotes, "origin") {
		remote = "origin"
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteTimeout)
	defer cancel()
	ref := "refs/tags/" + tag
	cmd := exec.CommandContext(ctx, "git", "-c", "core.hooksPath=/dev/null", "-C", repo, "ls-remote", "--tags", "--", remote, ref, ref+"^{}")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=true", "SSH_ASKPASS=true", "GIT_OPTIONAL_LOCKS=0",
		"GIT_ALLOW_PROTOCOL=file:git:http:https:ssh", "GIT_SSH_COMMAND=ssh -oBatchMode=yes -oConnectTimeout=5")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return "unknown"
	}
	found, peeled := "", ""
	for line := range strings.SplitSeq(string(out), "\n") {
		sha, name, _ := strings.Cut(strings.TrimSpace(line), "\t")
		switch name {
		case ref:
			found = sha
		case ref + "^{}":
			peeled = sha
		}
	}
	switch {
	case found == "":
		return "local-only"
	case found == commit || peeled == commit:
		return "pushed"
	}
	return "moved"
}

func worktreeChanges(repo string) (map[string]bool, error) {
	changed, err := gitdiff.WorktreeChanges(repo)
	if err != nil {
		return nil, fmt.Errorf("list changed files: %w", err)
	}
	return changed, nil
}

// named looks for the folder in scripts, workflows and settings, which use it
// without an import. Prose that mentions it is only reported.
func (e *evaluation) named(t *target) {
	root := path.Clean(t.Path)
	if !e.git || root == "." || root == "" || len(t.files) == 0 {
		return
	}
	// A bare word such as web is everywhere, so it counts as a path only before
	// a slash or between quotes.
	end := `(/|[^A-Za-z0-9_-]|$)`
	pattern := `(^|[^A-Za-z0-9_./-])(\.{0,2}/)*` + regexp.QuoteMeta(root)
	if !strings.Contains(root, "/") {
		pattern = `(` + pattern + `/|["'](\./)?` + regexp.QuoteMeta(root) + `["'])`
	} else {
		pattern += end
	}
	raw, err := gitdiff.Git(e.p.View.Repo, "grep", "-l", "-z", "-I", "-E", "--no-color", "--no-textconv", "-e", pattern, "--", ".")
	if err != nil {
		if err.Error() != "exit status 1" { // 1 means that nothing matched
			t.because("named_by", "the files that may name it could not be searched: %v", err)
		}
		return
	}
	var users, pages []string
	for field := range bytes.SplitSeq(raw, []byte{0}) {
		rel := string(field)
		switch base := path.Base(rel); {
		case rel == "" || t.inside(rel) || strings.HasPrefix(rel, ".waypost") || base == ".gitignore" || base == ".gitattributes" || base == "CODEOWNERS":
		case slices.Contains([]string{".md", ".mdx", ".txt", ".rst"}, strings.ToLower(path.Ext(rel))):
			pages = append(pages, rel)
		case e.stages[e.p.Map.PrimaryOwner(rel)] == "":
			users = append(users, rel)
		}
	}
	if n := len(users); n > 0 {
		t.because("named_by", "%d active file(s) name it without importing it: %s", n, strings.Join(users[:min(n, maxListed)], ", "))
	}
	if n := len(pages); n > 0 {
		t.CoverageGaps = append(t.CoverageGaps, fmt.Sprintf("%d page(s) mention it and would need an edit: %s", n, strings.Join(pages[:min(n, maxListed)], ", ")))
	}
}

var unsafeTag = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// suggest prints what a person could run. Nothing is executed.
func (e *evaluation) suggest(t *target) {
	next := t.Disposition
	if next == AskOwner {
		next = t.recommended
	}
	if !e.git || len(t.files) == 0 || t.Recovery == nil {
		return
	}
	switch next {
	case ArchiveToTag:
		tag := t.Recovery.Tag
		if tag == "" || t.Recovery.State != "missing" {
			tag = "archive/" + strings.Trim(unsafeTag.ReplaceAllString(t.ID, "-"), "-") + "-" + e.now.Format(time.DateOnly)
		}
		t.Suggested = append(t.Suggested, fmt.Sprintf("git tag -a %s -m %s HEAD", quote(tag), quote("Archive "+t.ID)), "git push origin "+quote("refs/tags/"+tag),
			"set lifecycle.archive_tag to "+tag+", then run waypost cleanup again")
	case SafeToPrune:
		if t.Recovery.Remote == "local-only" {
			t.Suggested = append(t.Suggested, "git push origin "+quote("refs/tags/"+t.Recovery.Tag))
		}
		if t.whole {
			t.Suggested = append(t.Suggested, "git --literal-pathspecs rm -r -- "+quote(path.Clean(t.Path)))
		} else {
			t.Suggested = append(t.Suggested, fmt.Sprintf("remove the %d files of %s by hand, because %s holds others too", len(t.files), t.ID, t.Path))
		}
		if t.Kind == "component" {
			t.Suggested = append(t.Suggested, "remove component "+t.ID+" from .waypost.yaml, then run waypost sync --apply")
		}
	}
}
