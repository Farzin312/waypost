package config

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// The rules for finding a retired name live here, because validation has to
// apply them to an entry's own text before the search ever runs.

// JoinWords puts one space between words.
func JoinWords(text string) string { return strings.Join(strings.Fields(text), " ") }

// FoldCase makes text that differs only in case equal. A folded letter can take
// fewer or more bytes than the original, so offsets in the result do not fit
// the source.
func FoldCase(text string) string {
	return strings.Map(func(r rune) rune {
		if r = unicode.ToLower(r); r < utf8.RuneSelf {
			return r
		}
		// Letters such as the two small sigmas share an orbit. Its first member
		// stands for all of them.
		first := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			first = min(first, next)
		}
		if first < utf8.RuneSelf {
			return unicode.ToLower(first)
		}
		return first
	}, strings.ToValidUTF8(text, "?"))
}

// FindWords returns the offsets of needle in text at word boundaries.
func FindWords(text, needle string) []int {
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
		if insideWord(first) && insideWord(before) || insideWord(last) && insideWord(after) {
			_, size := utf8.DecodeRuneInString(text[start:])
			at = start + size
			continue
		}
		out = append(out, start)
		at = end
	}
}

func insideWord(r rune) bool {
	return r != utf8.RuneError && (r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r))
}

// Normal prepares words of the entry, or text to search for them. Literals and
// the replacement follow the same rule.
func (m RetirementMatch) Normal(text string) string {
	if text = JoinWords(text); m.CaseSensitive {
		return text
	}
	return FoldCase(text)
}

func (m RetirementMatch) names(text, words string) bool {
	return len(FindWords(m.Normal(text), m.Normal(words))) > 0
}
