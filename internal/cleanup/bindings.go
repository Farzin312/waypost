package cleanup

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/staleness"
)

// owners records what the policy says about the components that hold the files:
// who depends on them and which files belong to another component as well.
func (e *evaluation) owners(t *target, ids map[string]bool) {
	t.owned = ids
	for _, other := range e.p.Map.Components {
		if !ids[other.ID] && e.stages[other.ID] == "" && slices.ContainsFunc(other.DependsOn, func(id string) bool { return ids[id] }) {
			t.dependents = append(t.dependents, other.ID)
		}
	}
	for _, rel := range t.files {
		primary := e.p.Map.PrimaryOwner(rel)
		if slices.ContainsFunc(e.p.Map.OwnersOf(rel), func(id string) bool { return id != primary && e.stages[id] == "" && !e.contains(id, primary) }) {
			t.shared++
		}
	}
}

// contains reports that one component is a folder around the other, which owns
// everything below it without using it.
func (e *evaluation) contains(outer, inner string) bool {
	root := func(id string) string {
		for _, c := range e.p.Map.Components {
			if c.ID == id {
				return path.Clean(c.Root)
			}
		}
		return ""
	}
	a, b := root(outer), root(inner)
	return a != b && (a == "." || strings.HasPrefix(b, a+"/"))
}

// bindings lists the policy entries that would break or go silent without these
// files. The first list holds rules that would lose their proof. A pattern binds
// only when every file it matches is in the target, so a broad one binds nothing.
func (e *evaluation) bindings(t *target) (proofs, others []string) {
	cfg := e.p.Config()
	if cfg == nil {
		return nil, nil
	}
	only := func(pattern string) bool {
		files := e.matches(pattern)
		return len(files) > 0 && !slices.ContainsFunc(files, func(rel string) bool { return !t.inside(rel) })
	}
	for _, rule := range cfg.Rules {
		if rule.VerifiedBy == nil {
			continue
		}
		for _, pattern := range rule.VerifiedBy.Tests {
			if only(pattern) {
				proofs = append(proofs, fmt.Sprintf("rule %s has verified_by.tests %q", rule.ID, pattern))
			}
		}
	}
	bind := func(format string, args ...any) { others = append(others, fmt.Sprintf(format, args...)) }
	root := path.Clean(t.Path)
	mentions := make(map[string]*regexp.Regexp)
	// names looks for the target as a command would write it, from the root of the
	// repository and from the folder that the command runs in.
	names := func(workdir string, texts ...string) bool {
		if root == "." {
			return false
		}
		words := []string{root}
		if workdir = path.Clean(workdir); workdir != "." && !within(root, workdir) {
			if rel, err := filepath.Rel(filepath.FromSlash(workdir), filepath.FromSlash(root)); err == nil {
				words = append(words, filepath.ToSlash(rel))
			}
		}
		return slices.ContainsFunc(words, func(word string) bool {
			if mentions[word] == nil {
				mentions[word] = regexp.MustCompile(folderPattern(word) + "|" + wordPattern(word))
			}
			return slices.ContainsFunc(texts, mentions[word].MatchString)
		})
	}
	for _, check := range cfg.Checks {
		for _, id := range check.Components {
			if t.owned[id] {
				bind("check %s has component %s", check.ID, id)
			}
		}
		for _, pattern := range check.Paths {
			if only(pattern) {
				bind("check %s has path %q", check.ID, pattern)
			}
		}
		if dir := path.Clean(check.Workdir); check.Workdir != "" && root != "." && within(root, dir) {
			bind("check %s runs in %s", check.ID, dir)
		}
		if names(check.Workdir, check.Command, check.LocalCommand) {
			bind("check %s runs a command that names %s", check.ID, root)
		}
	}
	for _, pin := range cfg.Pins {
		if t.owned[pin.ConsumerComponent] && pin.ConsumerComponent != "" {
			bind("pin %s has consumer_component %s", pin.ID, pin.ConsumerComponent)
		}
		for _, pattern := range pin.Paths {
			if only(pattern) {
				bind("pin %s has path %q", pin.ID, pattern)
			}
		}
		if pin.Source != nil && t.inside(path.Clean(pin.Source.Manifest)) {
			bind("pin %s reads %s", pin.ID, pin.Source.Manifest)
		}
		if names("", pin.Artifact) {
			bind("pin %s has artifact %q", pin.ID, pin.Artifact)
		}
	}
	if !cfg.Boundaries.IsEnabled() {
		return proofs, others
	}
	for _, rule := range cfg.Boundaries.Rules {
		ids := append([]string{rule.From, rule.Target}, rule.DenyDependsOn...)
		if rule.AllowDependsOn != nil {
			ids = append(ids, *rule.AllowDependsOn...)
		}
		for _, id := range ids {
			if id != "" && t.owned[id] {
				bind("boundary rule %s names component %s", rule.ID, id)
				break
			}
		}
		for _, pattern := range rule.PublicEntrypoints {
			if only(pattern) {
				bind("boundary rule %s has public entrypoint %q", rule.ID, pattern)
			}
		}
	}
	return proofs, others
}

// keepLastProofs looks at everything the report would remove as one change. Each
// candidate alone can leave a rule another test, and all of them together none.
func (e *evaluation) keepLastProofs(candidates []Candidate) {
	cfg := e.p.Config()
	if cfg == nil {
		return
	}
	var proposed []*Candidate
	for i := range candidates {
		c := &candidates[i]
		if c.removes != nil && (c.Disposition == SafeToPrune || c.Disposition == AskOwner && c.recommended == SafeToPrune) {
			proposed = append(proposed, c)
		}
	}
	// All patterns are read against the same set, so the order of the rules says
	// nothing about which candidates stay.
	lost := make(map[*Candidate][]string)
	for _, rule := range cfg.Rules {
		if rule.VerifiedBy == nil {
			continue
		}
		for _, pattern := range rule.VerifiedBy.Tests {
			var holders []*Candidate
			survives := false
			for _, rel := range e.matches(pattern) {
				if !e.p.View.Files[rel].Regular() {
					continue
				}
				gone := false
				for _, c := range proposed {
					if c.removes(rel) {
						gone = true
						if !slices.Contains(holders, c) {
							holders = append(holders, c)
						}
					}
				}
				survives = survives || !gone
			}
			for _, c := range holders {
				if !survives {
					lost[c] = append(lost[c], fmt.Sprintf("rule %s has verified_by.tests %q", rule.ID, pattern))
				}
			}
		}
	}
	for _, c := range proposed {
		if rules := lost[c]; len(rules) > 0 {
			c.Disposition, c.recommended, c.Suggested = AskOwner, KeepAsEvidence, nil
			c.because("last_proof", "removing everything this report proposes would drop the last proof: %s", strings.Join(rules[:min(len(rules), maxListed)], "; "))
		}
	}
}

// matches lists the tracked files of one policy pattern, once for all targets.
func (e *evaluation) matches(pattern string) []string {
	files, known := e.globs[pattern]
	if !known {
		globs := compmap.CompileGlobs([]string{pattern})
		for _, rel := range e.p.View.Paths() {
			if e.p.View.Files[rel].Tracked && compmap.MatchCompiled(globs, rel) {
				files = append(files, rel)
			}
		}
		e.globs[pattern] = files
	}
	return files
}

// ended reports whether the work in this tree supersedes a decision that the
// last commit still held to, which is what CI asks of a change that removes a
// blocking retirement.
func (e *evaluation) ended(decision string) bool {
	if !e.git || e.p.View.SHA == "" || decision == "" {
		return false
	}
	store := repoview.NewStore(e.p.View.Repo)
	defer store.Close()
	before, err := store.Tree(e.p.View.SHA)
	return err == nil && staleness.DecisionEnded(before, e.p.View, decision)
}

func retirementExit(r config.Retirement) string {
	if r.Decision == "" {
		return "it fully supersedes the decision behind it; this one names no decision, so a first change has to add one that is in force"
	}
	return "it also fully supersedes decision " + r.Decision + " with a record that is in force"
}
