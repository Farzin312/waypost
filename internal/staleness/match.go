// Package staleness finds text that still points at something the project
// replaced: retired names and superseded decisions.
package staleness

import (
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/Farzin312/waypost/internal/config"
)

// paragraph is a block of text that is read together. A mention of the
// replacement excuses the old name only inside the same paragraph.
type paragraph struct {
	source, folded passage
	section        string // the nearest Markdown heading above
	lines          []int
}

// passage is one form of the text, with words joined by single spaces. Folding
// case can change the length of a letter, so each form keeps its own offsets.
type passage struct {
	text   string
	starts []int // where each source line begins
}

// line returns the source line of an offset in the given form.
func (p paragraph) line(in passage, offset int) int {
	return p.lines[max(0, sort.SearchInts(in.starts, offset+1)-1)]
}

var (
	quoteMark   = regexp.MustCompile(`^(?:[ \t]*>)+[ \t]?`)
	blockItem   = regexp.MustCompile(`^[ \t]*(?:[-+*]|\d{1,9}[.)])[ \t]+|^[ \t]*\|`)
	headingMark = regexp.MustCompile(`^ {0,3}#{1,6}[ \t]+(.*)$`)
	marker      = regexp.MustCompile(`waypost:retired[ \t]+([a-z0-9-]+(?:[ \t]*,[ \t]*[a-z0-9-]+)*)`)
)

// commentOnly reports a line of complete comments with nothing between them.
func commentOnly(line string) bool {
	line = strings.TrimSpace(line)
	for line != "" {
		rest, opens := strings.CutPrefix(line, "<!--")
		_, after, closes := strings.Cut(rest, "-->")
		if !opens || !closes {
			return false
		}
		line = strings.TrimSpace(after)
	}
	return true
}

func isMarkdown(rel string) bool {
	return slices.Contains([]string{".md", ".mdc", ".mdx", ".markdown"}, strings.ToLower(path.Ext(rel)))
}

// paragraphs splits at blank lines. Markdown is also split at list items, table
// rows and headings, and record formats at each line, because their neighbours
// are about something else.
func paragraphs(rel, text string) []paragraph {
	extension := strings.ToLower(path.Ext(rel))
	markdown := isMarkdown(rel)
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
		alone := markdown && commentOnly(line)
		// Nor does it cover the text that it directly follows.
		if alone && !current.comment && marker.MatchString(line) {
			flush()
		}
		comment := alone && (len(current.lines) == 0 || current.comment)
		current.add(number, line)
		current.comment = comment
	}
	flush()
	return out
}

type builder struct {
	source, folded strings.Builder
	block          paragraph
	lines          []int
	comment        bool // holds nothing but comments so far
}

func (b *builder) add(number int, line string) {
	words := config.JoinWords(line)
	if words == "" {
		return
	}
	if len(b.lines) > 0 {
		b.source.WriteByte(' ')
		b.folded.WriteByte(' ')
	}
	b.block.source.starts = append(b.block.source.starts, b.source.Len())
	b.block.folded.starts = append(b.block.folded.starts, b.folded.Len())
	b.lines = append(b.lines, number)
	b.source.WriteString(words)
	b.folded.WriteString(config.FoldCase(words))
}

func (b *builder) done(section string) paragraph {
	p := b.block
	p.source.text, p.folded.text, p.section, p.lines = b.source.String(), b.folded.String(), section, b.lines
	return p
}

// marked reports an explicit "waypost:retired id" note.
func (p paragraph) marked(id string) bool {
	for _, m := range marker.FindAllStringSubmatch(p.source.text, -1) {
		for name := range strings.SplitSeq(m[1], ",") {
			// The end of a comment can touch the last id.
			if strings.TrimRight(strings.TrimSpace(name), "-") == id {
				return true
			}
		}
	}
	return false
}
