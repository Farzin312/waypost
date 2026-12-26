package cleanup

import (
	"bytes"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/repoview"
)

// Recovery says whether an archive tag could bring the files back.
type Recovery struct {
	Tag    string `json:"tag,omitempty"`
	Commit string `json:"commit,omitempty"`
	// State is verified, behind, missing, none, uncommitted when the files hold
	// work that no commit has, or moved when the remote has the tag on another
	// commit.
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
	case "uncommitted":
		return "the tag " + r.Tag + " cannot hold the uncommitted work"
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
	if t.has("uncommitted") {
		r.State = "uncommitted"
		return
	}
	r.State = "verified"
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

var unsafeTag = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// printable reports whether every word survives being printed and pasted. A
// command with an invisible character in it would name another path.
func printable(words ...string) bool {
	return !slices.ContainsFunc(words, func(word string) bool {
		return !utf8.ValidString(word) || strings.ContainsFunc(word, func(r rune) bool {
			return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == 0x2028 || r == 0x2029
		})
	})
}

// suggest prints what a person could run. Nothing is executed.
func (e *evaluation) suggest(t *target) {
	next := t.Disposition
	if next == AskOwner {
		next = t.recommended
	}
	if !e.git || len(t.files) == 0 || t.Recovery == nil || t.has("uncommitted") {
		return
	}
	if next != ArchiveToTag && next != SafeToPrune {
		return
	}
	if !printable(t.ID, t.Path, t.Recovery.Tag) {
		t.Suggested = append(t.Suggested, fmt.Sprintf("handle %q by hand: its name holds a character that a terminal does not show, so no command is printed", t.ID))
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
