package archgraph

import (
	"strconv"
	"strings"
)

func extractTSImports(src []byte) []parsedRef {
	lexer := jsLexer{src: string(src), line: 1}
	var tokens []jsToken
	for tok, ok := lexer.next(); ok; tok, ok = lexer.next() {
		tokens = append(tokens, tok)
	}
	var refs []parsedRef
	for i, tok := range tokens {
		if tok.kind != 'i' || (i > 0 && tokens[i-1].kind == '.') {
			continue
		}
		switch tok.text {
		case "import", "export", "require":
			if spec := tsImportSpecifier(tok.text, tokens[i+1:]); spec != "" {
				refs = append(refs, parsedRef{line: tok.line, spec: spec})
			}
		}
	}
	return refs
}

func tsTokenAt(tokens []jsToken, i int) jsToken {
	if i >= len(tokens) {
		return jsToken{}
	}
	return tokens[i]
}

func tsImportSpecifier(keyword string, tokens []jsToken) string {
	first := tsTokenAt(tokens, 0)
	switch {
	case keyword != "export" && first.kind == '(':
		arg, end := tsTokenAt(tokens, 1), tsTokenAt(tokens, 2)
		if arg.kind == 's' && (end.kind == ')' || (keyword == "import" && end.kind == ',')) {
			return decodeJSString(arg.text)
		}
		return ""
	case keyword == "require":
		return ""
	case keyword == "import" && first.kind == 's':
		return decodeJSString(first.text)
	}
	i := 0
	if first.isWord("type") && !tsTokenAt(tokens, 1).isWord("from") && tsTokenAt(tokens, 1).kind != ',' {
		i++
	}
	if keyword == "import" && tsTokenAt(tokens, i).kind == 'i' {
		i++ // default binding
		if tsTokenAt(tokens, i).kind == ',' {
			i++
		}
	}
	switch tsTokenAt(tokens, i).kind {
	case '{':
		i++
		// Named bindings have no nested braces.
		for i < len(tokens) && tokens[i].kind != '}' {
			if tokens[i].kind == '{' || tokens[i].kind == ';' {
				return ""
			}
			i++
		}
		i++
	case '*':
		i++
		if tsTokenAt(tokens, i).isWord("as") && tsTokenAt(tokens, i+1).kind == 'i' {
			i += 2
		}
	default:
		if keyword == "export" || i == 0 {
			return ""
		}
	}
	if tsTokenAt(tokens, i).isWord("from") && tsTokenAt(tokens, i+1).kind == 's' {
		return decodeJSString(tokens[i+1].text)
	}
	return ""
}

func decodeJSString(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var out strings.Builder
	for len(s) > 0 {
		if s[0] != '\\' {
			out.WriteByte(s[0])
			s = s[1:]
			continue
		}
		if len(s) < 2 {
			break
		}
		escaped := s[1:]
		switch escaped[0] {
		case '\r', '\n': // line continuation
			s = strings.TrimPrefix(escaped, "\r")
			s = strings.TrimPrefix(s, "\n")
		case '\'', '"':
			out.WriteByte(escaped[0])
			s = escaped[1:]
		default:
			if c, multibyte, rest, err := strconv.UnquoteChar(s, 0); err == nil {
				if multibyte {
					out.WriteRune(c)
				} else {
					out.WriteByte(byte(c))
				}
				s = rest
			} else if strings.HasPrefix(escaped, "u{") {
				code, rest, closed := strings.Cut(escaped[2:], "}")
				value, err := strconv.ParseUint(code, 16, 32)
				if closed && err == nil {
					out.WriteRune(rune(value))
					s = rest
				} else {
					return ""
				}
			} else {
				out.WriteByte(escaped[0])
				s = escaped[1:]
			}
		}
	}
	return out.String()
}
