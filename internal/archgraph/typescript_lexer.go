package archgraph

import "strings"

type jsToken struct {
	text string
	kind byte
	line int
}

type jsLexer struct {
	src  string
	pos  int
	line int
	rust bool
}

func (l *jsLexer) take() byte {
	c := l.src[l.pos]
	l.pos++
	if c == '\n' || (c == '\r' && (l.pos == len(l.src) || l.src[l.pos] != '\n')) {
		l.line++
	}
	return c
}

func (l *jsLexer) at(prefix string) bool {
	return strings.HasPrefix(l.src[l.pos:], prefix)
}

func (l *jsLexer) skipComment() bool {
	switch {
	case l.at("//"):
		for l.pos < len(l.src) && l.src[l.pos] != '\r' && l.src[l.pos] != '\n' {
			l.pos++
		}
	case l.at("/*"):
		l.pos += 2
		for depth := 1; l.pos < len(l.src) && depth > 0; {
			switch {
			case l.at("*/"):
				depth--
				l.pos += 2
			case l.rust && l.at("/*"):
				depth++
				l.pos += 2
			default:
				l.take()
			}
		}
	default:
		return false
	}
	return true
}

func (l *jsLexer) quoted(quote byte) (string, bool) {
	l.pos++ // opening delimiter
	start := l.pos
	for l.pos < len(l.src) {
		c := l.take()
		switch {
		case c == quote:
			return l.src[start : l.pos-1], true
		case c == '\\' && l.pos < len(l.src):
			if l.at("\r\n") {
				l.take()
			}
			l.take()
		case (c == '\n' || c == '\r') && !(l.rust && quote == '"'):
			return "", false
		}
	}
	return "", false
}

// skipTemplate skips both template text and interpolation, including nested templates.
func (l *jsLexer) skipTemplate() {
	l.pos++
	depth := []int{0} // zero denotes template text, positive denotes interpolation braces
	for l.pos < len(l.src) && len(depth) > 0 {
		top := &depth[len(depth)-1]
		c := l.src[l.pos]
		if *top == 0 {
			switch {
			case c == '\\':
				l.take()
				if l.pos < len(l.src) {
					l.take()
				}
			case c == 96: // backtick
				l.pos++
				depth = depth[:len(depth)-1]
			case l.at("${"):
				l.pos += 2
				*top = 1
			default:
				l.take()
			}
			continue
		}
		switch {
		case l.skipComment():
		case c == 96:
			l.pos++
			depth = append(depth, 0)
		case c == '\'' || c == '"':
			l.quoted(c)
		default:
			l.take()
			switch c {
			case '{':
				*top++
			case '}':
				*top--
			}
		}
	}
}

func identifierByte(c byte) bool {
	return c == '_' || c == '$' || c >= 128 || c >= 'A' && c <= 'Z' ||
		c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
}

func (l *jsLexer) next() (jsToken, bool) {
	for l.pos < len(l.src) {
		start, line := l.pos, l.line
		c := l.src[start]
		switch {
		case l.skipComment():
			continue
		case c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f':
			l.take()
			continue
		case c == 96 && !l.rust:
			l.skipTemplate()
			return jsToken{kind: c, line: line}, true
		case l.rust && c == 'r' && (l.at("r#") || l.at(`r"`)):
			if end, ok := l.rustRawStringEnd(); ok {
				for l.pos < end {
					l.take()
				}
				return jsToken{kind: 's', line: line}, true
			}
			l.pos++
			return jsToken{text: "r", kind: 'i', line: line}, true
		case c == '\'' && l.rust && l.rustLifetime():
			l.pos++
			for l.pos < len(l.src) && identifierByte(l.src[l.pos]) {
				l.pos++
			}
			return jsToken{text: l.src[start:l.pos], kind: 'i', line: line}, true
		case c == '\'' || c == '"':
			value, ok := l.quoted(c)
			if !ok {
				return jsToken{kind: '?', line: line}, true
			}
			return jsToken{text: value, kind: 's', line: line}, true
		case identifierByte(c):
			l.pos++
			for l.pos < len(l.src) && identifierByte(l.src[l.pos]) {
				l.pos++
			}
			return jsToken{text: l.src[start:l.pos], kind: 'i', line: line}, true
		default:
			l.take()
			return jsToken{kind: c, line: line}, true
		}
	}
	return jsToken{}, false
}

func (l *jsLexer) rustLifetime() bool {
	i := l.pos + 1
	for i < len(l.src) && identifierByte(l.src[i]) {
		i++
	}
	return i > l.pos+1 && (i == len(l.src) || l.src[i] != '\'')
}

func (l *jsLexer) rustRawStringEnd() (int, bool) {
	i := l.pos + 1
	for i < len(l.src) && l.src[i] == '#' {
		i++
	}
	if i == len(l.src) || l.src[i] != '"' {
		return 0, false
	}
	end := l.src[i:i+1] + l.src[l.pos+1:i]
	if offset := strings.Index(l.src[i+1:], end); offset >= 0 {
		return i + 1 + offset + len(end), true
	}
	return len(l.src), true
}

func (t jsToken) isWord(word string) bool { return t.kind == 'i' && t.text == word }
