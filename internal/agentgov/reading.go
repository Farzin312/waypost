package agentgov

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Reading counts the words an agent is asked to read. Lines hide the cost,
// because one line can hold a whole page.
type Reading struct {
	Instructions int `json:"instructions"`
	// Scoped is the part of Instructions that a session loads only for other
	// files: the rules of one path, and every nested folder but the longest chain.
	Scoped       int `json:"scoped_instructions,omitempty"`
	Descriptions int `json:"descriptions"`
	Skills       int `json:"skills"`
	References   int `json:"references"`
	Agents       int `json:"agents"`
}

// Always counts what one session can load before it has a task. In a monorepo
// that is the root files and the folders above one package, not all packages.
func (r Reading) Always() int { return r.Instructions - r.Scoped + r.Descriptions }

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

type page struct {
	path, owner, text string
	skillDir          string // empty for instructions and agents
	reference         bool
	sample            bool // copied elsewhere, so nobody opens it as guidance
	extra             bool // a nested or harness file: scanned and counted, not judged for style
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
	r.Scoped = r.Instructions - i.alwaysInstructions()
	return r
}
