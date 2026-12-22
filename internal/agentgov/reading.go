package agentgov

import (
	"cmp"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/config"
)

const (
	adviseSkillWords     = 2000
	adviseReferenceWords = 2500
	repeatedWords        = 18
	maxAdvice            = 10 // findings of one kind
	maxNamedPages        = 5
)

// Reading counts the words an agent is asked to read. Lines hide the cost,
// because one line can hold a whole page.
type Reading struct {
	Instructions int `json:"instructions"`
	Descriptions int `json:"descriptions"`
	Skills       int `json:"skills"`
	References   int `json:"references"`
	Agents       int `json:"agents"`
}

// PageGrowth is the change in words of one page of guidance.
type PageGrowth struct {
	Path  string `json:"path"`
	Words int    `json:"words"`
}

// Growth compares the guidance of two trees, largest change first. When either
// tree was not read whole it is incomplete, names the first unread page and
// holds no counts, because a partial count can have the wrong sign.
type Growth struct {
	Words      int          `json:"words"`
	Pages      []PageGrowth `json:"pages"`
	Incomplete bool         `json:"incomplete,omitempty"`
	Unread     string       `json:"unread,omitempty"`
}

type page struct {
	path, owner, text string
	skillDir          string // empty for instructions and agents
	reference         bool
	words             int
}

func (i *Inventory) addPage(p page) {
	p.words = len(strings.Fields(p.text))
	i.pages = append(i.pages, p)
}

func (i *Inventory) markUnread(rel string) {
	if i.unread == "" {
		i.unread = rel
	}
}

// scanInstructions reads the root files that every session loads. A link or an
// import of the other file is not counted twice.
func (i *Inventory) scanInstructions() {
	for _, rel := range []string{"AGENTS.md", "CLAUDE.md"} {
		file := i.view.Files[rel]
		if !file.Regular() {
			continue
		}
		if file.Size > maxDefinitionBytes || file.Size > int64(i.remaining) {
			i.markUnread(rel)
			continue
		}
		raw, err := i.view.Read(rel, maxDefinitionBytes)
		if err != nil {
			i.markUnread(rel)
			continue
		}
		i.remaining -= len(raw)
		i.addPage(page{path: rel, owner: rel, text: string(raw)})
	}
}

// Reading totals the inventory by when it is loaded.
func (i *Inventory) Reading() Reading {
	var r Reading
	for _, p := range i.pages {
		switch {
		case p.owner == p.path:
			r.Instructions += p.words
		case p.reference:
			r.References += p.words
		case strings.HasPrefix(p.owner, "agent:"):
			r.Agents += p.words
		default:
			r.Skills += p.words
		}
	}
	for _, d := range i.definitions {
		r.Descriptions += len(strings.Fields(d.Description))
	}
	return r
}

// GrowthSince lists the pages whose length changed since the base tree.
func (i *Inventory) GrowthSince(base *Inventory) Growth {
	if unread := cmp.Or(i.unread, base.unread); unread != "" {
		return Growth{Pages: []PageGrowth{}, Incomplete: true, Unread: unread}
	}
	change := make(map[string]int)
	for _, p := range i.pages {
		change[p.path] += p.words
	}
	for _, p := range base.pages {
		change[p.path] -= p.words
	}
	g := Growth{Pages: []PageGrowth{}}
	for rel, words := range change {
		if words != 0 {
			g.Words += words
			g.Pages = append(g.Pages, PageGrowth{rel, words})
		}
	}
	slices.SortFunc(g.Pages, func(a, b PageGrowth) int {
		return cmp.Or(cmp.Compare(max(b.Words, -b.Words), max(a.Words, -a.Words)), strings.Compare(a.Path, b.Path))
	})
	return g
}

var (
	labelledLink = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	codeSpan     = regexp.MustCompile("`([^`\n]+)`")
	pageMention  = regexp.MustCompile("([^\\s()<>\\[\\]\"'`|,;:=*]+\\.md)(?:[^A-Za-z0-9]|$)")
	sentenceEnd  = regexp.MustCompile(`[.!?:]\s+|\n`)
)

// readingFindings are advice. A project that wants a hard limit on skills sets
// agents_policy.max_skill_words, which checkDefinition enforces.
func (i *Inventory) readingFindings(r *Report, maxSkillWords *int) {
	counts := make(map[string]int)
	advise := func(code, subject, detail, message string, measure int) {
		if counts[code]++; counts[code] <= maxAdvice {
			r.add(code, subject, detail, message, measure, true)
		}
	}
	seen := make(map[string][]string)
	var order []string
	named := i.namedReferences()
	for _, p := range i.pages {
		switch {
		case p.reference && p.words > adviseReferenceWords:
			advise("reading_size", p.owner, p.path, fmt.Sprintf("%s is %d words; split it by the question it answers, or cut it", p.path, p.words), p.words)
		case !p.reference && p.skillDir != "" && maxSkillWords == nil && p.words > adviseSkillWords:
			advise("reading_size", p.owner, p.path, fmt.Sprintf("%s is %d words, all loaded each time the skill is used; cut it or move detail to references/", p.path, p.words), p.words)
		}
		if p.reference && !named[p.path] {
			advise("unlinked_reference", p.owner, p.path, p.path+" is not named by any skill, agent or AGENTS.md, so no agent will open it; link it or delete it", 1)
		}
		for _, sentence := range sentenceEnd.Split(labelledLink.ReplaceAllString(p.text, "$1"), -1) {
			words := strings.Fields(strings.ToLower(sentence))
			if len(words) < repeatedWords {
				continue
			}
			text := strings.Join(words, " ")
			pages := seen[text]
			if len(pages) == 0 {
				order = append(order, text)
			}
			if len(pages) == 0 || pages[len(pages)-1] != p.path {
				seen[text] = append(pages, p.path)
			}
		}
	}
	for _, text := range order {
		if pages := seen[text]; len(pages) > 1 {
			list := strings.Join(pages[:min(maxNamedPages, len(pages))], ", ")
			if n := len(pages) - maxNamedPages; n > 0 {
				list += fmt.Sprintf(" and %d more", n)
			}
			advise("repeated_text", pages[0], text, fmt.Sprintf("%q is in %d pages (%s); keep it in one and link to it", clipWords(text, 9), len(pages), list), len(pages))
		}
	}
	for _, code := range sortedKeys(counts) {
		if n := counts[code] - maxAdvice; n > 0 {
			r.add(code, "guidance", "omitted", fmt.Sprintf("%d more findings of this kind are not listed", n), n, true)
		}
	}
}

// namedReferences finds the references that another page names, in one pass over
// each page. A link or path is resolved from the page that holds it, then from
// its skill, so the same path in two skills names two files. A bare file name
// counts too, because guidance often names a page without a link: within its
// skill, or from instructions and agents when only one skill has that file.
func (i *Inventory) namedReferences() map[string]bool {
	named := make(map[string]bool)
	references := make(map[string]bool)
	names := make(map[string]string) // empty when two pages share the name
	for _, p := range i.pages {
		if !p.reference {
			continue
		}
		references[p.path] = true
		for _, dir := range []string{"", p.skillDir} {
			name := dir + "/" + path.Base(p.path)
			if _, shared := names[name]; shared {
				names[name] = ""
			} else {
				names[name] = p.path
			}
		}
	}
	if len(references) == 0 {
		return named
	}
	for _, p := range i.pages {
		for _, target := range pageMentions(p.text) {
			found := []string{path.Join(path.Dir(p.path), target)}
			if p.skillDir != "" {
				found = append(found, path.Join(p.skillDir, target), path.Join(p.skillDir, "references", target))
			}
			if !strings.Contains(target, "/") {
				found = append(found, names[p.skillDir+"/"+target])
			} else if skill, rest, ok := strings.Cut(target, "/references/"); ok {
				for _, dir := range []string{config.CanonicalSkillsDir, ".claude/skills"} {
					found = append(found, path.Join(dir, path.Base(skill), "references", rest))
				}
			}
			for _, rel := range found {
				if references[rel] && rel != p.path {
					named[rel] = true
					break
				}
			}
		}
	}
	return named
}

// pageMentions lists the Markdown paths in a text: link targets, code spans,
// which may hold spaces, and plain words.
func pageMentions(text string) []string {
	var out []string
	for _, pattern := range []*regexp.Regexp{inlineLink, referenceLink, codeSpan, pageMention} {
		for _, match := range pattern.FindAllStringSubmatch(text, -1) {
			target, _, _ := strings.Cut(strings.Trim(match[1], "<>"), "#")
			target, _, _ = strings.Cut(target, "?")
			if decoded, err := url.PathUnescape(target); err == nil {
				target = decoded
			}
			if target = strings.TrimSpace(target); target == "" || strings.Contains(target, "://") || strings.HasPrefix(strings.ToLower(target), "mailto:") || strings.HasPrefix(target, "/") {
				continue
			}
			if path.Ext(target) == ".md" {
				out = append(out, target)
			}
		}
	}
	return out
}

func clipWords(text string, limit int) string {
	if words := strings.Fields(text); len(words) > limit {
		return strings.Join(words[:limit], " ") + " ..."
	}
	return text
}
