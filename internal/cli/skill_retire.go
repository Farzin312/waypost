package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/lockfile"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repowrite"
	"github.com/Farzin312/waypost/internal/syncer"
)

// Keep the previous contents within the transaction journal's size limit.
const maxRetiredBytes = 24 << 20

// The effects describe the plan for DRY-RUN and the published change for RETIRED.
type retireReport struct {
	Status        string   `json:"status"`
	Category      string   `json:"category"`
	ID            string   `json:"id"`
	RemovedPaths  []string `json:"removed_paths"`
	Unregistered  bool     `json:"unregistered"`
	LockRefreshed bool     `json:"lock_refreshed"`
	Warnings      []string `json:"warnings,omitempty"`
	Error         string   `json:"error,omitempty"`
}

type retirement struct {
	retireReport
	repo  string
	root  *os.Root
	edits []repowrite.Mutation
	dirs  []string // parents first
	bytes int
}

func runSkillRetire(args []string, w io.Writer) (int, error) {
	f := flag.NewFlagSet("skills retire", flag.ContinueOnError)
	dir := f.String("dir", ".", "repository root directory")
	agent := f.Bool("agent", false, "retire an agent instead of a skill")
	apply := f.Bool("apply", false, "remove the definition (default is a preview)")
	offline := f.Bool("offline", false, "restrict remote presets to verified cache")
	format := f.String("format", "text", "text or json")
	if err := parseCommandFlags(f, args, w); err != nil {
		return 2, err
	}
	// Accept flags before and after the id.
	id := f.Arg(0)
	if f.NArg() > 0 {
		if err := parseCommandFlags(f, f.Args()[1:], w); err != nil {
			return 2, err
		}
	}
	if id == "" || f.NArg() != 0 || *format != "text" && *format != "json" {
		return 2, errors.New("expected one definition id and --format text or json")
	}
	if !config.ValidDefinitionID(id) {
		return 2, errors.New("definition id must be a lowercase hyphenated slug")
	}
	r := retirement{retireReport: retireReport{Status: "DRY-RUN", Category: "skill", ID: id, RemovedPaths: []string{}}}
	if *agent {
		r.Category = "agent"
	}
	if err := r.run(*dir, *apply, *offline); err != nil {
		if *format != "json" {
			return 1, err
		}
		failed := retireReport{Status: "FAIL", Category: r.Category, ID: r.ID, RemovedPaths: []string{}, Warnings: r.Warnings, Error: clip(err.Error(), 512)}
		return 1, writeJSON(w, failed)
	}
	if *format == "json" {
		return 0, writeJSON(w, r.retireReport)
	}
	r.render(w)
	return 0, nil
}

func (r *retirement) render(w io.Writer) {
	fmt.Fprintf(w, "%s %s %s\n", r.Status, r.Category, r.ID)
	for _, rel := range r.RemovedPaths {
		fmt.Fprintln(w, "  remove", safeText(rel, true))
	}
	if r.Unregistered {
		fmt.Fprintln(w, "  unregister from", config.ConfigFileName)
	}
	if r.LockRefreshed {
		fmt.Fprintln(w, "  refresh", lockfile.LockFileName)
	}
	for _, warning := range r.Warnings {
		fmt.Fprintln(w, "WARN", safeText(warning, true))
	}
	if r.Status == "DRY-RUN" {
		fmt.Fprintln(w, "Preview only. Add --apply to retire it.")
	}
}

func (r *retirement) run(dir string, apply, offline bool) error {
	var tx *repowrite.Transaction
	if apply {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return err
		}
		var release func()
		tx, release, err = repowrite.Acquire(abs)
		if err != nil {
			return err
		}
		defer release()
	}
	p, err := preflightSnapshot(dir, offline)
	if err != nil {
		return err
	}
	r.repo = p.View.Repo
	r.root, err = os.OpenRoot(r.repo)
	if err != nil {
		return err
	}
	defer r.root.Close()
	if err := r.plan(p, offline); err != nil || !apply {
		return err
	}
	if err := tx.Commit(r.edits...); err != nil {
		return err
	}
	r.Status = "RETIRED"
	slices.Reverse(r.dirs)
	if err := tx.RemoveEmptyDirs(r.dirs...); err != nil {
		r.Warnings = append(r.Warnings, "left a directory in place: "+err.Error())
	}
	return nil
}

func (r *retirement) plan(p *project.Snapshot, offline bool) error {
	find := r.findSkill
	if r.Category == "agent" {
		find = r.findAgent
	}
	if err := find(); err != nil {
		return err
	}
	if err := r.findMirror(); err != nil {
		return err
	}
	untracked := 0
	for _, edit := range r.edits {
		r.RemovedPaths = append(r.RemovedPaths, edit.Path)
		if !edit.SkillMirror && !p.View.Files[edit.Path].Tracked {
			untracked++
		}
	}
	if untracked > 0 && p.View.GitDir != "" {
		r.Warnings = append(r.Warnings, fmt.Sprintf("Git does not track %d of these files and cannot restore them", untracked))
	}
	if p.Policy != nil {
		policy, effective, err := editPolicy(p, offline, "retiring a definition", func(raw []byte) ([]byte, bool, error) {
			return syncer.UnregisterDefinition(raw, r.Category, r.ID)
		})
		if err != nil {
			return err
		}
		if r.registered(effective) {
			return fmt.Errorf("%s %q is also registered through extends or a YAML merge; remove it there first", r.Category, r.ID)
		}
		r.edits = append(r.edits, policy...)
		r.Unregistered = len(policy) > 0
		r.LockRefreshed = slices.ContainsFunc(policy, func(m repowrite.Mutation) bool { return m.Path == lockfile.LockFileName })
	}
	if len(r.edits) == 0 {
		message := fmt.Sprintf("nothing to retire: no canonical files, removable mirror or registration for %s %q", r.Category, r.ID)
		return errors.New(strings.Join(append([]string{message}, r.Warnings...), "; "))
	}
	if len(r.edits) > repowrite.MaxMutations || r.bytes > maxRetiredBytes {
		return fmt.Errorf("%s %q is too large to retire in one transaction; move unrelated files out first", r.Category, r.ID)
	}
	return nil
}

func (r *retirement) registered(cfg *config.Config) bool {
	if r.Category == "agent" {
		return slices.ContainsFunc(cfg.Agents, func(a config.RepoAgent) bool { return a.ID == r.ID })
	}
	return slices.ContainsFunc(cfg.Skills, func(s config.SkillRef) bool { return s.ID == r.ID })
}

func (r *retirement) remove(rel string) error {
	old, err := repowrite.Read(r.repo, rel)
	if err != nil {
		return err
	}
	if old == nil {
		return fmt.Errorf("%s changed while planning", rel)
	}
	r.bytes += len(old)
	if len(r.edits) >= repowrite.MaxMutations || r.bytes > maxRetiredBytes {
		return fmt.Errorf("%s %q is too large to retire in one transaction; move unrelated files out first", r.Category, r.ID)
	}
	r.edits = append(r.edits, repowrite.Mutation{Path: rel, Old: old})
	return nil
}

// entry inspects a path from the top down. It stops at the first link, so the
// final entry is never reached through one. Missing paths return no info.
func (r *retirement) entry(rel string) (info fs.FileInfo, link string, err error) {
	segments := strings.Split(rel, "/")
	for i := range segments {
		current := path.Join(segments[:i+1]...)
		info, err = r.root.Lstat(current)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", nil
		}
		if err != nil {
			return nil, "", err
		}
		if current == rel {
			return info, "", nil
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, current, nil
		}
		if !info.IsDir() {
			return nil, "", fmt.Errorf("%q is not a directory", current)
		}
	}
	return info, "", nil
}

func (r *retirement) canonical(rel string) (fs.FileInfo, error) {
	info, link, err := r.entry(rel)
	if err == nil && link != "" {
		err = fmt.Errorf("refusing to follow the symlink %q", link)
	}
	return info, err
}

func (r *retirement) findAgent() error {
	rel := path.Join(config.CanonicalAgentsDir, r.ID+".md")
	info, err := r.canonical(rel)
	if err != nil || info == nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to remove %q because it is not a regular file", rel)
	}
	return r.remove(rel)
}

// Walk the disk instead of the Git inventory so ignored files stay visible in
// the plan and don't strand the directory.
func (r *retirement) findSkill() error {
	base := path.Join(config.CanonicalSkillsDir, r.ID)
	info, err := r.canonical(base)
	if err != nil || info == nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("refusing to remove %q because it is not a real directory", base)
	}
	return fs.WalkDir(r.root.FS(), base, func(rel string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case strings.EqualFold(d.Name(), ".git"):
			return fmt.Errorf("refusing to remove the nested Git checkout at %q", path.Dir(rel))
		case d.IsDir():
			r.dirs = append(r.dirs, rel)
			return nil
		case !d.Type().IsRegular():
			return fmt.Errorf("refusing to remove %q because it is not a regular file", rel)
		}
		return r.remove(rel)
	})
}

func (r *retirement) findMirror() error {
	dir, canonicalDir, name := ".claude/skills", config.CanonicalSkillsDir, r.ID
	if r.Category == "agent" {
		dir, canonicalDir, name = ".claude/agents", config.CanonicalAgentsDir, r.ID+".md"
	}
	rel := path.Join(dir, name)
	info, link, err := r.entry(rel)
	if err != nil {
		return err
	}
	if link != "" {
		// A linked mirror root shows the canonical files and has no entry of its own.
		target, err := r.root.Readlink(link)
		if err != nil {
			return err
		}
		if link != dir || path.Join(path.Dir(link), filepath.ToSlash(target)) != canonicalDir {
			r.Warnings = append(r.Warnings, fmt.Sprintf("did not inspect %s because %s is a symlink", rel, link))
		}
		return nil
	}
	switch {
	case info == nil:
		return nil
	case info.Mode()&os.ModeSymlink != 0:
		target, err := r.root.Readlink(rel)
		if err != nil {
			return err
		}
		target = filepath.ToSlash(target)
		if !repowrite.LinkInside(rel, target) {
			return fmt.Errorf("refusing to remove %q because its target is absolute or leaves the repository; review the symlink first", rel)
		}
		r.edits = append(r.edits, repowrite.Mutation{Path: rel, Old: []byte(target), SkillMirror: true})
		return nil
	case info.Mode().IsRegular():
		return r.remove(rel)
	case info.IsDir():
		r.Warnings = append(r.Warnings, fmt.Sprintf("left %s in place because it is a directory, not a mirror symlink; review and remove it separately", rel))
		return nil
	}
	return fmt.Errorf("refusing to remove %q because it is not a regular file or symlink", rel)
}
