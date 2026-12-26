package agentgov

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Farzin312/waypost/internal/config"
)

const (
	adviseSkillWords     = 2000
	adviseReferenceWords = 2500
	adviseAlwaysWords    = 2000
	adviseGuidanceWords  = 20000
	adviseAgentWords     = 1200
	adviseNetGrowth      = 250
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

// Always counts what every session loads before it has a task.
func (r Reading) Always() int { return r.Instructions + r.Descriptions }

// Total counts each page once. Descriptions are part of the skill and agent
// pages, so they are not added again.
func (r Reading) Total() int { return r.Instructions + r.Skills + r.References + r.Agents }

func (r Reading) MarshalJSON() ([]byte, error) {
	type plain Reading
	return json.Marshal(struct {
		plain
		Always int `json:"always_words"`
		Total  int `json:"guidance_words"`
	}{plain(r), r.Always(), r.Total()})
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
	Words int `json:"words"`
	// Always and Guidance are counted apart: text that moves from a reference
	// into AGENTS.md leaves the total alone and costs every session more.
	Always     int          `json:"always_words"`
	Guidance   int          `json:"guidance_words"`
	Removed    int          `json:"removed_lines"`
	Pages      []PageGrowth `json:"pages"`
	Incomplete bool         `json:"incomplete,omitempty"`
	Unread     string       `json:"unread,omitempty"`
	// Advice names growth that nothing paid for.
	Advice string `json:"advice,omitempty"`
}

type page struct {
	path, owner, text string
	skillDir          string // empty for instructions and agents
	reference         bool
	sample            bool // copied elsewhere, so nobody opens it as guidance
	words             int
}

func (i *Inventory) addPage(p page) {
	p.words = countWords(p.text)
	i.pages = append(i.pages, p)
}

func (i *Inventory) markUnread(rel string) {
	if i.unread == "" {
		i.unread = rel
	}
}

// countWords counts what a model reads as separate words. An invisible character
// or a broken byte between two words separates them, or a whole page could count
// as one.
func countWords(text string) int {
	n, inside := 0, false
	var before rune
	for at, c := range text {
		var gap bool
		switch {
		case c < utf8.RuneSelf:
			gap = c <= ' ' || c == 0x7F
		case c == 0x200C || c == 0x200D:
			next, _ := utf8.DecodeRuneInString(text[at+utf8.RuneLen(c):])
			gap = !joins(before) || !joins(next)
		default:
			gap = unicode.IsSpace(c) || unicode.IsControl(c) || unicode.Is(unicode.Cf, c) || c == utf8.RuneError || blankRune(c)
		}
		if !gap && !inside {
			n++
		}
		inside, before = !gap, c
	}
	return n
}

// blankRune reports letters, symbols and marks that are drawn as nothing.
func blankRune(c rune) bool {
	switch {
	case c == 0x034F, c == 0x115F, c == 0x1160, c == 0x17B4, c == 0x17B5, c >= 0x180B && c <= 0x180F, c == 0x2800, c == 0x3164, c == 0xFFA0:
		return true
	}
	return c >= 0xFE00 && c <= 0xFE0F || c >= 0xE0100 && c <= 0xE01EF
}

// joinedScripts are written with zero-width joiners inside a word. In any other
// script one can only hide where a word ends.
var joinedScripts = []*unicode.RangeTable{
	unicode.Arabic, unicode.Syriac, unicode.Nko, unicode.Mongolian, unicode.Devanagari, unicode.Bengali, unicode.Gurmukhi, unicode.Gujarati,
	unicode.Oriya, unicode.Tamil, unicode.Telugu, unicode.Kannada, unicode.Malayalam, unicode.Sinhala, unicode.Khmer, unicode.Myanmar,
	unicode.Tibetan, unicode.Balinese, unicode.Javanese,
}

// joins reports whether a joiner beside c can be part of one word or one emoji.
func joins(c rune) bool {
	switch {
	case c < utf8.RuneSelf || blankRune(c):
		return false
	case c >= 0x2190 && unicode.In(c, unicode.So, unicode.Sk, unicode.Sm):
		return true // emoji, with their skin tones and arrows
	case c >= 0x064B && c <= 0x0655:
		return true // vowel marks, which Unicode gives to no single script
	}
	return unicode.In(c, unicode.L, unicode.M) && unicode.In(c, joinedScripts...)
}

// scanInstructions reads the root files that every session loads, however their
// names are written: many disks open agents.md as AGENTS.md. Only a link to the
// other file is skipped, because its words are already counted.
func (i *Inventory) scanInstructions() {
	names := []string{"AGENTS.md", "CLAUDE.md"}
	for _, rel := range i.paths {
		n := slices.IndexFunc(names, func(name string) bool { return strings.EqualFold(name, rel) })
		if n < 0 {
			continue
		}
		if name := names[n]; name != rel {
			if hasFile(i.view, name) {
				i.add("case_collision", rel, name, fmt.Sprintf("path collides with %q on case-insensitive filesystems", name))
			} else {
				i.add("invalid_mirror", rel, "", "instructions must use canonical casing, rename it to "+name)
			}
		}
		file := i.view.Files[rel]
		if !file.Regular() {
			sibling := names[1-n]
			target, link, err := i.view.ReadLink(rel)
			if err != nil || !link || rel != names[n] || !i.view.Files[sibling].Regular() || !i.matchesLink(rel, target, sibling) {
				i.scanError(rel, "this link was not followed; only AGENTS.md and CLAUDE.md may link to each other")
			}
			continue
		}
		if file.Size > maxDefinitionBytes || file.Size > int64(i.remaining) {
			i.scanError(rel, "instructions or inventory exceed the scan limit")
			continue
		}
		raw, err := i.view.Read(rel, maxDefinitionBytes)
		if err != nil {
			i.scanError(rel, err.Error())
			continue
		}
		i.remaining -= len(raw)
		if !utf8.Valid(raw) {
			i.scanError(rel, "must be UTF-8 text")
		}
		for _, h := range appendHidden(nil, rel, string(raw)) {
			i.instructions = append(i.instructions, h.finding(rel))
		}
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
		r.Descriptions += countWords(d.Description)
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
	g.Guidance = g.Words
	g.Always = i.Reading().Always() - base.Reading().Always()
	g.Removed = removedLines(base.pages, i.pages)
	slices.SortFunc(g.Pages, func(a, b PageGrowth) int {
		return cmp.Or(cmp.Compare(max(b.Words, -b.Words), max(a.Words, -a.Words)), strings.Compare(a.Path, b.Path))
	})
	if g.Guidance > adviseNetGrowth && g.Removed == 0 {
		g.Advice = fmt.Sprintf("net_guidance_growth: %d words were added and no line was removed; cut what the new text replaces, or let a check own it", g.Guidance)
	}
	return g
}

// removedLines counts the lines of the old pages that no new page holds. A line
// that moved to another page was not removed.
func removedLines(old, next []page) int {
	lines := make(map[string]int)
	count := func(pages []page, step int) {
		for _, p := range pages {
			for line := range strings.SplitSeq(p.text, "\n") {
				if line = strings.TrimSpace(line); line != "" {
					lines[line] += step
				}
			}
		}
	}
	count(old, 1)
	count(next, -1)
	n := 0
	for _, left := range lines {
		n += max(0, left)
	}
	return n
}

// budgetFindings compares the totals with the project's limits. Without a limit
// they are advice, at a level that few projects reach.
func (i *Inventory) budgetFindings(r *Report, limits config.AgentsPolicyConfig) {
	check := func(subject, detail, what, field string, words, advise int, limit *int, hint string) {
		switch {
		case limit != nil && words > *limit:
			r.add(budgetCode, subject, detail, fmt.Sprintf("%s: %d words (limit %d); %s", what, words, *limit, hint), words, false)
		case limit == nil && words > advise:
			r.add(budgetCode, subject, detail, fmt.Sprintf("%s: %d words (advice %d, or set agents_policy.%s); %s", what, words, advise, field, hint), words, true)
		}
	}
	check(alwaysSubject, "", "AGENTS.md, CLAUDE.md and all descriptions, which every session loads", "max_always_words",
		r.Reading.Always(), adviseAlwaysWords, limits.MaxAlwaysWords, "move detail into a skill that is read when needed")
	check(guidanceSubject, "", "all guidance", "max_guidance_words",
		r.Reading.Total(), adviseGuidanceWords, limits.MaxGuidanceWords, "remove what a check now owns and merge pages that overlap")
	for _, p := range i.pages {
		if strings.HasPrefix(p.owner, "agent:") {
			check(p.owner, "words", p.path, "max_agent_words", p.words, adviseAgentWords, limits.MaxAgentWords, "keep the job, its evidence and its limits")
		}
	}
	// A page that was not read could hold any number of words.
	agent := limits.MaxAgentWords != nil && strings.HasPrefix(i.unread, config.CanonicalAgentsDir)
	if i.unread != "" && (agent || limits.MaxAlwaysWords != nil || limits.MaxGuidanceWords != nil) {
		if !i.incomplete {
			r.add("scan_incomplete", i.unread, "words", "this page could not be read whole, so the word limits are unproven", 1, false)
		}
		r.Incomplete = true
	}
}

// budgetWords measures every subject a word limit can name, by the fingerprint
// of its finding. It is nil when a page was not read, because then no count is
// proven.
func (i *Inventory) budgetWords() map[string]int {
	if i == nil || i.unread != "" {
		return nil
	}
	reading, words := i.Reading(), make(map[string]int)
	record := func(subject, detail string, n int) {
		words[newFinding(budgetCode, subject, detail, "", n, false).Fingerprint] = n
	}
	record(alwaysSubject, "", reading.Always())
	record(guidanceSubject, "", reading.Total())
	for _, p := range i.pages {
		if strings.HasPrefix(p.owner, "agent:") {
			record(p.owner, "words", p.words)
		}
	}
	return words
}

const (
	budgetCode      = "reading_budget"
	alwaysSubject   = "always_words"
	guidanceSubject = "guidance_words"
)

var (
	labelledLink = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	codeSpan     = regexp.MustCompile("`([^`\n]+)`")
	pageMention  = regexp.MustCompile("([^\\s()<>\\[\\]\"'`|,;:=*]+\\.(?i:md|markdown))(?:[^A-Za-z0-9]|$)")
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
		if p.reference && !p.sample && !named[p.path] {
			advise("unlinked_reference", p.owner, p.path, p.path+" is not named by any skill, agent or AGENTS.md, so no agent will open it; link it or delete it", 1)
		}
		if p.reference {
			if n := prohibitions(p.text); n >= adviseProhibitions && !r.grounded(p.text) {
				if counts[prohibitionCode]++; counts[prohibitionCode] <= maxAdvice {
					r.addProhibitions(p.owner, p.path, n)
				}
			}
		}
		if p.sample {
			continue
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
			// Guidance also names pages from the repository root or the skills folder.
			found := []string{path.Join(path.Dir(p.path), target), path.Clean(target), path.Join(config.CanonicalSkillsDir, target)}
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
			if markdownFile(target) {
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
