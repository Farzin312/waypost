package agentgov

import (
	"path"
	"strings"
	"unicode/utf8"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/repopath"
)

// maxInstructionLinks bounds the links followed from one instruction file.
const maxInstructionLinks = 4

// scanNestedInstructions reads the instruction files that scanInstructions does
// not: those of other harnesses and those in folders. An agent obeys them just
// the same, so text that nobody can see blocks here too. They have a budget of
// their own and are read late, so they take nothing from the older checks.
func (i *Inventory) scanNestedInstructions() {
	i.aliases = make(map[string][]string)
	have := make(map[string]string, len(i.pages))
	for _, p := range i.pages {
		have[p.path] = p.path
	}
	remaining := int64(maxInventoryBytes)
	for _, rel := range i.paths {
		if have[rel] != "" || strings.EqualFold(rel, "AGENTS.md") || strings.EqualFold(rel, "CLAUDE.md") ||
			strings.HasPrefix(rel, config.CanonicalSkillsDir+"/") || !config.IsInstructions(rel) {
			continue
		}
		at, ok := i.followInstructions(rel)
		if !ok {
			i.instructions = append(i.instructions, newFinding("instruction_unread", rel, "",
				"this link leads to no regular file in the repository, so its text was not checked; link to a file here or remove it", 1, true))
			i.scanError(rel, "cannot follow this instruction link to a regular file in the repository")
			continue
		}
		// A target that is itself an instruction gets read under its own
		// name, even if the alias sorts first. Other targets use the first alias.
		if at != rel {
			page := have[at]
			if page == "" && config.IsInstructions(at) && !strings.HasPrefix(at, config.CanonicalSkillsDir+"/") {
				page = at
			}
			if page != "" {
				i.aliases[page] = append(i.aliases[page], rel)
				continue
			}
		}
		file := i.view.Files[at]
		if file.Size > maxDefinitionBytes || file.Size > remaining {
			i.scanError(rel, "instructions exceed the scan limit")
			continue
		}
		raw, err := i.view.Read(at, maxDefinitionBytes)
		if err != nil {
			i.scanError(rel, err.Error())
			continue
		}
		remaining -= int64(len(raw))
		if !utf8.Valid(raw) {
			i.scanError(rel, "must be UTF-8 text")
			continue
		}
		have[at] = rel
		for _, h := range appendHidden(nil, rel, string(raw)) {
			i.instructions = append(i.instructions, h.finding(rel))
		}
		i.addPage(page{path: rel, owner: rel, text: string(raw), extra: true})
	}
}

// followInstructions returns the regular file that a path leads to.
func (i *Inventory) followInstructions(rel string) (string, bool) {
	for range maxInstructionLinks {
		if !repopath.Valid(rel) {
			return "", false
		}
		if i.view.Files[rel].Regular() {
			return rel, true
		}
		target, link, err := i.view.ReadLink(rel)
		next := path.Join(path.Dir(rel), target)
		if err != nil || !link || !i.linkLeadsTo(rel, target, next) {
			return "", false
		}
		rel = next
	}
	return "", false
}

// alwaysInstructions counts the root files and the longest chain of nested ones
// that a single session can load together.
func (i *Inventory) alwaysInstructions() int {
	root, folders := 0, make(map[string]int)
	for _, p := range i.pages {
		if p.owner != p.path {
			continue
		}
		// Each page contributes once per chain, at its shallowest loading
		// path. Aliases in unrelated folders can each start a different chain.
		dirs := make(map[string]bool)
		for _, rel := range append([]string{p.path}, i.aliases[p.path]...) {
			switch config.Instructions(rel) {
			case config.RootInstructions:
				dirs["."] = true
			case config.NestedInstructions:
				dirs[path.Dir(rel)] = true
			}
		}
		if dirs["."] {
			root += p.words
			continue
		}
		for dir := range dirs {
			if !hasAncestor(dirs, dir) {
				folders[dir] += p.words
			}
		}
	}
	longest := 0
	for dir := range folders {
		words := 0
		for at := dir; at != "."; at = path.Dir(at) {
			words += folders[at]
		}
		longest = max(longest, words)
	}
	return root + longest
}

func hasAncestor(dirs map[string]bool, dir string) bool {
	for at := path.Dir(dir); at != "."; at = path.Dir(at) {
		if dirs[at] {
			return true
		}
	}
	return false
}
