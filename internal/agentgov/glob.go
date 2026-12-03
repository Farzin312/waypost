package agentgov

import (
	"path"
	"strings"
	"unicode/utf8"
)

type position struct{ left, right int }

// globOverlap compares the languages of two valid repository globs. At the
// path level ** may skip a segment or consume one segment of the other glob.
func globOverlap(a, b string, work *int) bool {
	x := strings.Split(strings.TrimPrefix(a, "./"), "/")
	y := strings.Split(strings.TrimPrefix(b, "./"), "/")
	todo := []position{{}}
	seen := make(map[position]bool)
	for len(todo) > 0 {
		*work--
		if *work < 0 {
			return false
		}
		p := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if seen[p] {
			continue
		}
		seen[p] = true
		i, j := p.left, p.right
		if i == len(x) && j == len(y) {
			return true
		}
		switch {
		case i < len(x) && x[i] == "**":
			todo = append(todo, position{i + 1, j})
			if j < len(y) {
				todo = append(todo, position{i, j + 1})
			}
		case j < len(y) && y[j] == "**":
			todo = append(todo, position{i, j + 1})
			if i < len(x) {
				todo = append(todo, position{i + 1, j})
			}
		case i < len(x) && j < len(y) && segmentOverlap(x[i], y[j], work):
			todo = append(todo, position{i + 1, j + 1})
		}
	}
	return false
}

type span struct{ first, last rune }

type globToken struct {
	ranges []span
	invert bool
	star   bool
}

func segmentOverlap(a, b string, work *int) bool {
	if !strings.ContainsAny(a, "*?[") {
		ok, _ := path.Match(b, a)
		return ok
	}
	if !strings.ContainsAny(b, "*?[") {
		ok, _ := path.Match(a, b)
		return ok
	}
	x, y := segmentTokens(a), segmentTokens(b)
	todo := []position{{}}
	seen := make(map[position]bool)
	for len(todo) > 0 {
		*work--
		if *work < 0 {
			return false
		}
		p := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if seen[p] {
			continue
		}
		seen[p] = true
		i, j := p.left, p.right
		if i == len(x) && j == len(y) {
			return true
		}
		if i < len(x) && x[i].star {
			todo = append(todo, position{i + 1, j})
		}
		if j < len(y) && y[j].star {
			todo = append(todo, position{i, j + 1})
		}
		if i == len(x) || j == len(y) {
			continue
		}
		if setsOverlap(x[i], y[j], work) {
			if !x[i].star {
				i++
			}
			if !y[j].star {
				j++
			}
			todo = append(todo, position{i, j})
		}
	}
	return false
}

func segmentTokens(s string) []globToken {
	var tokens []globToken
	for chars := []rune(s); len(chars) > 0; {
		c := chars[0]
		chars = chars[1:]
		t := globToken{}
		switch c {
		case '?', '*':
			t.invert, t.star = true, c == '*'
		case '[':
			if len(chars) > 0 && chars[0] == '^' {
				t.invert, chars = true, chars[1:]
			}
			for len(chars) > 0 && chars[0] != ']' {
				interval := span{chars[0], chars[0]}
				chars = chars[1:]
				if len(chars) >= 2 && chars[0] == '-' {
					interval.last, chars = chars[1], chars[2:]
				}
				t.ranges = append(t.ranges, interval)
			}
			if len(chars) > 0 {
				chars = chars[1:]
			}
		default:
			t.ranges = []span{{c, c}}
		}
		tokens = append(tokens, t)
	}
	return tokens
}

func (t globToken) matches(c rune) bool {
	for _, r := range t.ranges {
		if r.first <= c && c <= r.last {
			return !t.invert
		}
	}
	return t.invert
}

// Membership only changes at interval endpoints. Test those points plus the
// first valid rune following a disallowed separator or Unicode surrogate.
func setsOverlap(a, b globToken, work *int) bool {
	matches := func(c rune) bool {
		*work -= 1 + len(a.ranges) + len(b.ranges)
		return *work >= 0 && c > 0 && c != '/' && utf8.ValidRune(c) && a.matches(c) && b.matches(c)
	}
	for _, c := range []rune{1, '/' + 1, 0xe000} {
		if matches(c) {
			return true
		}
	}
	for _, token := range []globToken{a, b} {
		for _, r := range token.ranges {
			if matches(r.first) || matches(r.last+1) {
				return true
			}
			if *work < 0 {
				return false
			}
		}
	}
	return false
}
