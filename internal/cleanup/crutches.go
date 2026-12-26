package cleanup

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/repopath"
)

func (e *evaluation) crutches() []Candidate {
	today := e.now.Format(time.DateOnly)
	var out []Candidate
	// unsaved names a file that the removal would touch and no commit holds.
	add := func(id, rel, due, exit, how, unsaved string) *Candidate {
		c := Candidate{Kind: "crutch", ID: id, Path: rel, Disposition: SafeToPrune, Suggested: []string{how}}
		c.because("review_passed", "it was due for review on %s", due)
		if exit != "" {
			c.because("drop_when", "confirm first: %s", exit)
		}
		if unsaved != "" {
			c.Disposition, c.recommended, c.Suggested = AskOwner, KeepAsEvidence, nil
			c.because("uncommitted", "%s holds work that no commit has", unsaved)
		}
		out = append(out, c)
		return &out[len(out)-1]
	}
	for _, c := range agentgov.Scan(e.p.View).InlineCrutches() {
		if c.Expired(today) {
			add(c.ID, fmt.Sprintf("%s:%d", c.Path, c.Line), c.ReviewAfter, c.DropWhen, "remove the marker and the lines it covers in "+c.Path, e.unsavedFile(c.Path))
		}
	}
	// Only what this repository declares can be removed here.
	raw, ok, err := e.p.View.Lookup(config.ConfigFileName, repopath.MaxPolicyBytes)
	if !ok || err != nil {
		return out
	}
	cfg, err := config.ParseBytes(raw, config.ConfigFileName)
	if err != nil {
		return out
	}
	due := func(kind, date string) bool { return kind == "crutch" && date != "" && today > date }
	policy := e.unsavedFile(config.ConfigFileName)
	for _, r := range cfg.Rules {
		if due(r.Kind, r.ReviewAfter) {
			add("rule:"+r.ID, config.ConfigFileName, r.ReviewAfter, r.DropWhen, "remove rule "+r.ID+" from "+config.ConfigFileName, policy)
		}
	}
	retire := func(category, id, review, exit, rel, canonical, mirror string) {
		subject := category + ":" + id
		command := agentgov.RetireCommand(subject)
		if command == "" { // an unusual id names no file that could be looked up
			add(subject, rel, review, exit, fmt.Sprintf("remove %q from %s by hand", subject, config.ConfigFileName), policy)
			return
		}
		c := add(subject, rel, review, exit, command, cmp.Or(policy, e.unsavedDefinition(canonical, mirror)))
		c.removes = func(rel string) bool { return within(canonical, rel) || rel == mirror }
	}
	for _, s := range cfg.Skills {
		switch dir := config.CanonicalSkillsDir + "/" + s.ID; {
		case !due(s.Kind, s.ReviewAfter):
		case s.Source == "repo":
			retire("skill", s.ID, s.ReviewAfter, s.DropWhen, dir+"/SKILL.md", dir, ".claude/skills/"+s.ID)
		default:
			// Only the registration is in this repository.
			add("skill:"+s.ID, config.ConfigFileName, s.ReviewAfter, s.DropWhen, fmt.Sprintf("remove skill %q from %s", s.ID, config.ConfigFileName), policy)
		}
	}
	for _, a := range cfg.Agents {
		if due(a.Kind, a.ReviewAfter) {
			rel := config.CanonicalAgentsDir + "/" + a.ID + ".md"
			retire("agent", a.ID, a.ReviewAfter, a.DropWhen, rel, rel, ".claude/agents/"+a.ID+".md")
		}
	}
	return out
}

func within(root, rel string) bool { return rel == root || strings.HasPrefix(rel, root+"/") }

// differs loads the changed files once. Outside Git, or when Git gives no
// answer, nothing counts as committed.
func (e *evaluation) differs() map[string]bool {
	if e.changed == nil && e.git {
		e.changed, _ = uncommittedPaths(e.p.View.Repo)
	}
	return e.changed
}

func (e *evaluation) unsavedFile(rel string) string {
	changed, file := e.differs(), e.p.View.Files[rel]
	if changed != nil && file.Tracked && file.Clean && !changed[rel] {
		return ""
	}
	return rel
}

// unsavedDefinition looks at everything that waypost skills retire would delete:
// the whole folder or file, with what Git ignores, and the Claude mirror. It
// returns the first file that no commit holds.
func (e *evaluation) unsavedDefinition(canonical, mirror string) string {
	changed, first := e.differs(), ""
	if changed == nil {
		return canonical
	}
	for rel := range changed { // with those that only the last commit still has
		if (within(canonical, rel) || rel == mirror) && (first == "" || rel < first) {
			first = rel
		}
	}
	if first != "" {
		return first
	}
	root, err := os.OpenRoot(e.p.View.Repo)
	if err != nil {
		return canonical
	}
	defer root.Close()
	for _, base := range []string{canonical, mirror} {
		err := repopath.CheckParents(root, base)
		if err == nil {
			var info fs.FileInfo
			info, err = root.Lstat(base)
			switch {
			case err != nil:
			case !info.IsDir():
				if e.unsavedFile(base) != "" {
					return base
				}
				continue
			case base == mirror:
				continue // retire leaves a real folder there alone
			default:
				err = fs.WalkDir(root.FS(), base, func(rel string, d fs.DirEntry, err error) error {
					if err != nil || !d.IsDir() && e.unsavedFile(rel) != "" {
						first = rel
						return fs.SkipAll
					}
					return nil
				})
			}
		} else if base == mirror {
			continue // it is reached through a link, which shows the files above
		}
		if first != "" {
			return first
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return path.Clean(base)
		}
	}
	return ""
}
