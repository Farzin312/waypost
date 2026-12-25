// Package staleness finds text that still points at something the project
// replaced: retired names and superseded decisions.
package staleness

import (
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// paragraph is a block of text that is read together. A mention of the
// replacement excuses the old name only inside the same paragraph.
type paragraph struct {
	text    string // words joined by single spaces
	lower   string
	section string // the nearest Markdown heading above
	offsets []int  // where each source line starts in text
	lines   []int
}

func (p paragraph) line(offset int) int {
	n := sort.SearchInts(p.offsets, offset+1) - 1
	return p.lines[max(0, n)]
}

var (
	quoteMark   = regexp.MustCompile(`^(?:[ \t]*>)+[ \t]?`)
	blockItem   = regexp.MustCompile(`^[ \t]*(?:[-+*]|\d{1,9}[.)])[ \t]+|^[ \t]*\|`)
	headingMark = regexp.MustCompile(`^ {0,3}#{1,6}[ \t]+(.*)$`)
	commentOnly = regexp.MustCompile(`^\s*<!--.*-->\s*$`)
	marker      = regexp.MustCompile(`waypost:retired[ \t]+([a-z0-9-]+(?:[ \t]*,[ \t]*[a-z0-9-]+)*)`)
)

// paragraphs splits at blank lines. Markdown is also split at list items, table
// rows and headings, and record formats at each line, because their neighbours
// are about something else.
func paragraphs(rel, text string) []paragraph {
	extension := strings.ToLower(path.Ext(rel))
	markdown := slices.Contains([]string{".md", ".mdc", ".mdx", ".markdown"}, extension)
	records := slices.Contains([]string{".json", ".jsonl", ".csv", ".tsv"}, extension)
	var out []paragraph
	var current builder
	section, fence := "", ""
	flush := func() {
		if len(current.lines) > 0 {
			out = append(out, current.done(section))
		}
		current = builder{}
	}
	number := 0
	for line := range strings.SplitSeq(text, "\n") {
		number++
		if records {
			current.add(number, line)
			flush()
			continue
		}
		if markdown {
			line = quoteMark.ReplaceAllString(line, "")
			trimmed := strings.TrimSpace(line)
			switch {
			case fence != "":
				if strings.HasPrefix(trimmed, fence) {
					fence = ""
				}
			case strings.HasPrefix(trimmed, "```"), strings.HasPrefix(trimmed, "~~~"):
				fence = trimmed[:3]
			case headingMark.MatchString(line):
				if !current.comment {
					flush()
				}
				section = headingMark.FindStringSubmatch(line)[1]
				current.add(number, line)
				flush()
				continue
			case blockItem.MatchString(line) && !current.comment:
				flush()
			}
		}
		if strings.TrimSpace(line) == "" {
			// A marker on its own applies to the paragraph below it.
			if !current.comment {
				flush()
			}
			continue
		}
		comment := markdown && commentOnly.MatchString(line) && (len(current.lines) == 0 || current.comment)
		current.add(number, line)
		current.comment = comment
	}
	flush()
	return out
}

type builder struct {
	text    strings.Builder
	offsets []int
	lines   []int
	comment bool // holds nothing but comments so far
}

func (b *builder) add(number int, line string) {
	words := strings.Join(strings.Fields(line), " ")
	if words == "" {
		return
	}
	if b.text.Len() > 0 {
		b.text.WriteByte(' ')
	}
	b.offsets = append(b.offsets, b.text.Len())
	b.lines = append(b.lines, number)
	b.text.WriteString(words)
}

func (b *builder) done(section string) paragraph {
	text := b.text.String()
	return paragraph{text: text, lower: fold(text), section: section, offsets: b.offsets, lines: b.lines}
}

// fold lowers case and keeps every byte offset, so a hit in the result can be
// located in the source.
func fold(text string) string {
	return strings.Map(func(r rune) rune {
		if lower := unicode.ToLower(r); utf8.RuneLen(lower) == utf8.RuneLen(r) {
			return lower
		}
		return r
	}, strings.ToValidUTF8(text, "?"))
}

func squeeze(text string) string { return strings.Join(strings.Fields(text), " ") }

// find returns the offsets of needle in text at word boundaries.
func find(text, needle string) []int {
	if needle == "" {
		return nil
	}
	first, _ := utf8.DecodeRuneInString(needle)
	last, _ := utf8.DecodeLastRuneInString(needle)
	var out []int
	for at := 0; ; {
		next := strings.Index(text[at:], needle)
		if next < 0 {
			return out
		}
		start, end := at+next, at+next+len(needle)
		before, _ := utf8.DecodeLastRuneInString(text[:start])
		after, _ := utf8.DecodeRuneInString(text[end:])
		if wordRune(first) && wordRune(before) || wordRune(last) && wordRune(after) {
			_, size := utf8.DecodeRuneInString(text[start:])
			at = start + size
			continue
		}
		out = append(out, start)
		at = end
	}
}

func wordRune(r rune) bool {
	return r != utf8.RuneError && (r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r))
}

// marked reports an explicit "waypost:retired id" note.
func (p paragraph) marked(id string) bool {
	for _, m := range marker.FindAllStringSubmatch(p.text, -1) {
		for name := range strings.SplitSeq(m[1], ",") {
			// The end of a comment can touch the last id.
			if strings.TrimRight(strings.TrimSpace(name), "-") == id {
				return true
			}
		}
	}
	return false
}
