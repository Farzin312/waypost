package agentgov

import (
	"cmp"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

const (
	adviseSkillWords     = 2000
	adviseReferenceWords = 2500
	repeatedWords        = 18
	maxRepeats           = 10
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

// Growth compares the guidance of two trees, largest change first.
type Growth struct {
	Words int          `json:"words"`
	Pages []PageGrowth `json:"pages"`
}

type page struct {
	path, owner, text string
	words             int
}

func (i *Inventory) addPage(rel, owner, text string) {
	i.pages = append(i.pages, page{rel, owner, text, len(strings.Fields(text))})
}

// scanInstructions reads the root files that every session loads. A link or an
// import of the other file is not counted twice.
func (i *Inventory) scanInstructions() {
	for _, rel := range []string{"AGENTS.md", "CLAUDE.md"} {
		file := i.view.Files[rel]
		if !file.Regular() || file.Size > maxDefinitionBytes || file.Size > int64(i.remaining) {
			continue
		}
		raw, err := i.view.Read(rel, maxDefinitionBytes)
		if err != nil {
			continue
		}
		i.remaining -= len(raw)
		i.addPage(rel, rel, string(raw))
	}
}

func isReference(rel string) bool {
	return path.Base(path.Dir(rel)) == "references" || strings.Contains(rel, "/references/")
}

// Reading totals the inventory by when it is loaded.
func (i *Inventory) Reading() Reading {
	var r Reading
	for _, p := range i.pages {
		switch {
		case p.owner == p.path:
			r.Instructions += p.words
		case isReference(p.path):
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
	linkTarget  = regexp.MustCompile(`\]\([^)]*\)`)
	sentenceEnd = regexp.MustCompile(`[.!?:]\s+|\n`)
)

// readingFindings are advice. A project that wants a hard limit on skills sets
// agents_policy.max_skill_words.
func (i *Inventory) readingFindings(r *Report, maxSkillWords *int) {
	seen := make(map[string][]string)
	var order []string
	for _, p := range i.pages {
		reference := isReference(p.path)
		switch {
		case p.owner == p.path:
		case reference && p.words > adviseReferenceWords:
			r.add("reading_size", p.owner, p.path, fmt.Sprintf("%s is %d words; split it by the question it answers, or cut it", p.path, p.words), p.words, true)
		case !reference && strings.HasPrefix(p.owner, "skill:"):
			if maxSkillWords != nil && p.words > *maxSkillWords {
				r.add("definition_size", p.owner, "words", fmt.Sprintf("%s is %d words (limit %d)", p.path, p.words, *maxSkillWords), p.words, false)
			} else if maxSkillWords == nil && p.words > adviseSkillWords {
				r.add("reading_size", p.owner, p.path, fmt.Sprintf("%s is %d words, all loaded each time the skill is used; cut it or move detail to references/", p.path, p.words), p.words, true)
			}
		}
		if reference && !i.linked(p) {
			r.add("unlinked_reference", p.owner, p.path, p.path+" is not named by any skill, agent or AGENTS.md, so no agent will open it; link it or delete it", 1, true)
		}
		for _, sentence := range sentenceEnd.Split(linkTarget.ReplaceAllString(p.text, "]"), -1) {
			words := strings.Fields(strings.ToLower(sentence))
			if len(words) < repeatedWords {
				continue
			}
			text := strings.Join(words, " ")
			if len(seen[text]) == 0 {
				order = append(order, text)
			}
			if !slices.Contains(seen[text], p.path) {
				seen[text] = append(seen[text], p.path)
			}
		}
	}
	repeats := 0
	for _, text := range order {
		if pages := seen[text]; len(pages) > 1 && repeats < maxRepeats {
			repeats++
			r.add("repeated_text", pages[0], text, fmt.Sprintf("%q is in %d pages (%s); keep it in one and link to it", clipWords(text, 9), len(pages), strings.Join(pages, ", ")), len(pages), true)
		}
	}
}

// linked reports whether another page names this one. A bare file name counts,
// because guidance often names a page without a link.
func (i *Inventory) linked(p page) bool {
	name := path.Base(p.path)
	return slices.ContainsFunc(i.pages, func(other page) bool { return other.path != p.path && strings.Contains(other.text, name) })
}

func clipWords(text string, limit int) string {
	if words := strings.Fields(text); len(words) > limit {
		return strings.Join(words[:limit], " ") + " ..."
	}
	return text
}
