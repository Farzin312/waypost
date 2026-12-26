// Package agentgov statically inspects repository skills, agents and their governance.
package agentgov

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/repoview"
)

const (
	maxDefinitionBytes = 512 << 10
	maxInventoryBytes  = 16 << 20
	maxDefinitions     = 4096
	maxSkillPages      = 4096
)

type Inventory struct {
	view        *repoview.View
	definitions map[string]definition
	findings    []Finding
	dirs        map[string]bool
	paths       []string
	incomplete  bool
	remaining   int
	stack       *stack
	unmirrored  []Mirror
	pages       []page
	aliases     map[string][]string // instruction loading paths by page
	unread      string              // the first guidance page left out of pages
	skillPages  int                 // supporting pages read so far
	// codexSandbox lists the Codex agent files that set sandbox_mode.
	codexSandbox []string
	// deadLinks and instructions stay apart from findings, which decide whether
	// a repository has an inventory at all.
	deadLinks, instructions []Finding
}

// Mirror is a relative link that exposes a canonical definition to Claude Code.
type Mirror struct {
	Path   string `json:"path"`
	Target string `json:"target"`
}

// MissingMirrors lists valid definitions that Claude Code cannot load. It reads
// .claude and never .agents.
func (i *Inventory) MissingMirrors() []Mirror { return i.unmirrored }

func (i *Inventory) usesClaude() bool {
	return i.dirs[".claude"] || hasFile(i.view, "CLAUDE.md")
}

type definitionRoot struct {
	category, canonical, mirror string
}

var roots = []definitionRoot{
	{"skill", config.CanonicalSkillsDir, ".claude/skills"},
	{"agent", config.CanonicalAgentsDir, ".claude/agents"},
}

func definitionPath(dir, category, id string) string {
	if category == "skill" {
		return path.Join(dir, id, "SKILL.md")
	}
	return path.Join(dir, id+".md")
}

func (i *Inventory) add(code, subject, detail, message string) {
	i.findings = append(i.findings, newFinding(code, subject, detail, message, 1, false))
}

func (i *Inventory) scanError(subject, message string) {
	if !i.incomplete {
		i.add("scan_incomplete", subject, "", message)
	}
	i.incomplete = true
	i.markUnread(subject)
}

func Scan(view *repoview.View) *Inventory {
	i := &Inventory{view: view, definitions: make(map[string]definition), dirs: make(map[string]bool), paths: view.Paths(), remaining: maxInventoryBytes}
	folded := make(map[string]string)
	checked := make(map[string]bool)
	for _, rel := range i.paths {
		fold := foldPath(rel)
		if fold == ".agents" || fold == ".claude" || strings.HasPrefix(fold, ".agents/") || strings.HasPrefix(fold, ".claude/") {
			for prefix := rel; prefix != "." && !checked[prefix]; prefix = path.Dir(prefix) {
				checked[prefix] = true
				key := foldPath(prefix)
				if prior, ok := folded[key]; ok && prior != prefix {
					i.add("case_collision", prefix, prior, fmt.Sprintf("path collides with %q on case-insensitive filesystems", prior))
				} else {
					folded[key] = prefix
				}
			}
		}
		for dir := path.Dir(rel); dir != "." && !i.dirs[dir]; dir = path.Dir(dir) {
			i.dirs[dir] = true
		}
	}
	for _, parent := range []string{".agents", ".claude"} {
		if actual, ok := folded[parent]; ok && actual != parent {
			i.add("invalid_mirror", actual, "", "governance directories must use canonical casing")
		}
		if _, exists := view.Files[parent]; exists {
			i.add("invalid_mirror", parent, "", "governance directories must be real directories")
			if parent == ".agents" {
				i.scanError(parent, "nothing behind this link was read")
			}
		}
	}
	for _, root := range roots {
		i.scanRoot(root, folded)
	}
	i.scanInstructions()
	i.scanHarness()
	i.scanSkillPages()
	i.scanNestedInstructions()
	i.scanLinks()
	return i
}

func (i *Inventory) HasInventory() bool {
	return len(i.definitions) != 0 || len(i.findings) != 0 || len(i.codexSandbox) != 0
}

func (i *Inventory) scanRoot(root definitionRoot, folded map[string]string) {
	for _, dir := range []string{root.canonical, root.mirror} {
		if actual, ok := folded[dir]; ok && actual != dir {
			i.add("invalid_mirror", actual, "", "definition directories must use canonical casing")
		}
	}
	if _, exists := i.view.Files[root.canonical]; exists {
		i.add("invalid_mirror", root.canonical, "", "canonical definition root must be a real directory")
		i.scanError(root.canonical, "nothing behind this link was read")
	}
	if _, exists := i.view.Files[root.mirror]; exists {
		i.validateMirror(root.mirror, root.canonical, i.dirs[root.canonical] && !hasFile(i.view, root.canonical))
	}
	canonical := i.rootEntries(root, root.canonical)
	mirrors := i.rootEntries(root, root.mirror)
	for _, id := range sortedKeys(canonical) {
		candidate := canonical[id]
		i.inspectDefinition(root.category, id, candidate.definition, candidate.entry, root.canonical)
		if _, mirrored := mirrors[id]; !mirrored && !hasFile(i.view, root.mirror) && i.definitions[key(root.category, id)].err == "" {
			name := id
			if root.category == "agent" {
				name += ".md"
			}
			i.unmirrored = append(i.unmirrored, Mirror{path.Join(root.mirror, name), path.Join("../..", root.canonical, name)})
		}
	}
	for _, id := range sortedKeys(mirrors) {
		entry := mirrors[id]
		canonicalDef, exists := canonical[id]
		target := definitionPath(root.canonical, root.category, id)
		canonicalExists := exists && canonicalDef.definition == target && i.view.Files[target].Regular()
		if root.category == "skill" {
			target = path.Dir(target)
		}
		if i.view.Files[entry.entry].Mode == "120000" {
			i.validateMirror(entry.entry, target, canonicalExists && (root.category == "agent" || i.dirs[target] && !hasFile(i.view, target)))
		} else if canonicalExists {
			i.add("mirror_copy", entry.entry, "", "replace the copy with a relative symlink to "+target)
		} else {
			i.add("mirror_orphan", entry.entry, "", "move the definition to "+target+" and use a relative symlink")
		}
		if !exists {
			i.inspectDefinition(root.category, id, entry.definition, entry.entry, root.mirror)
		}
	}
}

type rootEntry struct{ definition, entry string }

func (i *Inventory) rootEntries(root definitionRoot, dir string) map[string]rootEntry {
	entries := make(map[string]rootEntry)
	for _, rel := range i.paths {
		parent, rest, ok := strings.Cut(rel, "/")
		family, tail, nested := strings.Cut(rest, "/")
		actualDir := parent + "/" + family
		if !ok || !nested || !strings.EqualFold(dir, actualDir) {
			continue
		}
		first, _, nested := strings.Cut(tail, "/")
		if root.category == "skill" && !nested && i.view.Files[rel].Regular() {
			if dir == root.mirror {
				i.add("invalid_mirror", rel, "", "skill mirror entries must be directory symlinks")
			}
			continue
		}
		id := first
		if root.category == "agent" {
			if !strings.EqualFold(path.Ext(first), ".md") && (dir == root.mirror || !markdownFile(first)) {
				if dir == root.mirror {
					reason := "agent mirror entries must be .md symlinks"
					if !nested {
						i.add("invalid_mirror", path.Join(actualDir, first), "", reason)
					}
				}
				continue
			}
			id = strings.TrimSuffix(first, path.Ext(first))
			if id == "" {
				// Keep .md in the inventory so it can be diagnosed as an invalid id.
				id = first
			}
		}
		entry := path.Join(actualDir, first)
		expected := definitionPath(actualDir, root.category, id)
		found := expected
		if root.category == "agent" {
			found = entry
		} else if strings.EqualFold(rel, expected) && !hasFile(i.view, expected) {
			found = rel
		}
		candidate, exists := entries[id]
		if !exists || actualDir == dir && !strings.HasPrefix(candidate.entry, dir+"/") ||
			entry == candidate.entry && !hasFile(i.view, candidate.definition) && hasFile(i.view, found) {
			entries[id] = rootEntry{definition: found, entry: entry}
		}
	}
	if root.category == "skill" && dir == root.mirror {
		for id, entry := range entries {
			if !hasFile(i.view, entry.definition) && !hasFile(i.view, entry.entry) {
				delete(entries, id)
			}
		}
	}
	return entries
}

func hasFile(view *repoview.View, rel string) bool {
	_, exists := view.Files[rel]
	return exists
}

func (i *Inventory) inspectDefinition(category, id, rel, entry, dir string) {
	d := definition{Entry: Entry{ID: id, Category: category, Path: rel}}
	name := key(category, id)
	if !config.ValidDefinitionID(id) || rel != definitionPath(dir, category, id) {
		d.err = "definition path must use its canonical spelling and a valid id"
	} else if !i.view.Files[rel].Regular() {
		d.err = "definition must be a regular canonical Markdown file"
		if i.view.Files[entry].Mode == "120000" || i.view.Files[rel].Mode == "120000" {
			i.add("invalid_mirror", entry, "", "symlinks may only mirror canonical definitions from .claude")
		}
	}
	if dir == config.CanonicalSkillsDir || dir == config.CanonicalAgentsDir {
		for _, at := range []string{entry, rel} {
			if file, exists := i.view.Files[at]; exists && !file.Regular() {
				i.scanError(at, "a definition behind a link was not read")
				break
			}
		}
	}
	// A misnamed file is read too. Its name can be old debt, its text cannot.
	if i.view.Files[rel].Regular() {
		limit := min(maxDefinitionBytes, i.remaining)
		if len(i.definitions) >= maxDefinitions || limit <= 0 || i.view.Files[rel].Size > int64(limit) {
			i.scanError(rel, "definition or inventory exceeds the scan limit")
		} else {
			raw, err := i.view.Read(rel, limit)
			if err != nil {
				i.scanError(rel, err.Error())
			} else {
				i.remaining -= len(raw)
				if d.err == "" {
					d.parse(raw, i.view)
				} else {
					d.hidden = appendHidden(d.hidden, rel, string(raw))
				}
				p := page{path: rel, owner: name, text: string(raw)}
				if category == "skill" {
					p.skillDir = path.Dir(rel)
				}
				i.addPage(p)
			}
		}
	}
	if category == "skill" && d.err == "" {
		i.scanReferences(&d)
	}
	i.definitions[name] = d
}

// scanReferences reads the supporting pages because an agent follows them too.
func (i *Inventory) scanReferences(d *definition) {
	prefix := path.Join(path.Dir(d.Path), "references") + "/"
	start, _ := slices.BinarySearch(i.paths, prefix)
	for _, rel := range i.paths[start:] {
		if !strings.HasPrefix(rel, prefix) {
			return
		}
		file := i.view.Files[rel]
		if !markdownFile(rel) || !file.Regular() {
			continue
		}
		if i.skillPages++; i.skillPages > maxSkillPages {
			i.scanError(rel, tooManyPages)
			return
		}
		if file.Size > maxDefinitionBytes || file.Size > int64(i.remaining) {
			i.scanError(rel, "reference or inventory exceeds the scan limit")
			return
		}
		raw, err := i.view.Read(rel, maxDefinitionBytes)
		if err != nil {
			i.scanError(rel, err.Error())
			return
		}
		i.remaining -= len(raw)
		d.hidden = appendHidden(d.hidden, rel, string(raw))
		i.addPage(page{path: rel, owner: key(d.Category, d.ID), text: string(raw), skillDir: path.Dir(d.Path), reference: true})
	}
}

// scanSkillPages reads every other Markdown page in the skill folders, whatever
// its folder or the state of its SKILL.md. A link can lead to any text, and past
// a limit any page can hide, so both leave the scan incomplete. Only a page that
// is too large by itself is let off: earlier releases never read it, so it fails
// a word limit and nothing else.
func (i *Inventory) scanSkillPages() {
	have := make(map[string]bool, len(i.pages))
	for _, p := range i.pages {
		have[p.path] = true
	}
	const root = config.CanonicalSkillsDir + "/"
	start, _ := slices.BinarySearch(i.paths, root)
	for _, rel := range i.paths[start:] {
		inside, ok := strings.CutPrefix(rel, root)
		if !ok {
			return
		}
		file := i.view.Files[rel]
		if !file.Regular() {
			i.scanError(rel, "what is behind this link was not read")
			continue
		}
		id, _, nested := strings.Cut(inside, "/")
		if !nested || have[rel] || !markdownFile(rel) {
			continue
		}
		if i.skillPages++; i.skillPages > maxSkillPages {
			i.scanError(rel, tooManyPages)
			return
		}
		if file.Size > maxDefinitionBytes {
			i.markUnread(rel)
			continue
		}
		if file.Size > int64(i.remaining) {
			i.scanError(rel, "the guidance exceeds the inventory scan limit")
			return
		}
		raw, err := i.view.Read(rel, maxDefinitionBytes)
		if err != nil {
			i.scanError(rel, err.Error())
			continue
		}
		i.remaining -= len(raw)
		name := key("skill", id)
		if d, ok := i.definitions[name]; ok {
			d.hidden = appendHidden(d.hidden, rel, string(raw))
			i.definitions[name] = d
		}
		i.addPage(page{path: rel, owner: name, text: string(raw), skillDir: root + id, reference: true, sample: sampleGuidance(rel)})
	}
}

const tooManyPages = "the skills hold more pages than the scan limit"

func markdownFile(rel string) bool {
	ext := path.Ext(rel)
	return strings.EqualFold(ext, ".md") || strings.EqualFold(ext, ".markdown")
}

func (i *Inventory) validateMirror(rel, expected string, exists bool) {
	if e := i.view.Files[rel]; e.Mode == "120000" && (i.remaining <= 0 || e.Size > int64(i.remaining)) {
		i.scanError(rel, "symlink target exceeds the remaining inventory read limit")
		return
	}
	target, link, err := i.view.ReadLink(rel)
	if len(target) > i.remaining {
		i.scanError(rel, "symlink target exceeds the remaining inventory read limit")
		return
	}
	i.remaining -= len(target)
	if err != nil {
		i.scanError(rel, err.Error())
	}
	if err != nil || !link || !exists || !i.matchesLink(rel, target, expected) {
		i.add("invalid_mirror", rel, expected, "use a single relative symlink to "+expected)
	}
}

func (i *Inventory) matchesLink(rel, target, expected string) bool {
	return i.linkLeadsTo(rel, target, expected) && i.view.Files[expected].Mode != "120000"
}

func (i *Inventory) linkLeadsTo(rel, target, expected string) bool {
	if target == "" || !utf8.ValidString(target) || path.IsAbs(target) || strings.ContainsAny(target, "\\:\x00\r\n") {
		return false
	}
	current := path.Dir(rel)
	segments := strings.Split(target, "/")
	for idx, segment := range segments {
		switch segment {
		case "", ".":
			continue
		case "..":
			if current == "." {
				return false
			}
			current = path.Dir(current)
		default:
			current = path.Join(current, segment)
			if idx < len(segments)-1 && (!i.dirs[current] || hasFile(i.view, current)) {
				return false
			}
		}
	}
	return current == expected
}

func foldPath(p string) string {
	return strings.Map(func(r rune) rune {
		minimum := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			minimum = min(minimum, f)
		}
		return unicode.ToLower(minimum)
	}, p)
}
