package guard

import (
	"bytes"
	"regexp"
	"strings"
)

var (
	sqlLex        = regexp.MustCompile(`(?s)^(?:\s+|--[^\n]*|/\*.*?\*/|'(?:''|[^'])*'|"(?:""|[^"])*"|\x60[^\x60]*\x60|\$(?:[A-Za-z_][A-Za-z_0-9]*)?\$|[A-Za-z_][A-Za-z_0-9$]*|.)`)
	sqlDollar     = regexp.MustCompile(`^\$(?:[A-Za-z_][A-Za-z_0-9]*)?\$`)
	sqlIdentifier = regexp.MustCompile(`^(?:[A-Z_][A-Z_0-9$]*|".+"|\x60.+\x60)$`)
)

type sqlToken struct {
	value string
	line  int
	depth int
}

func (s *scanner) scanSQL(rel, source string) {
	s.scanSQLBody(rel, source, 1)
}

func (s *scanner) scanSQLBody(rel, source string, line int) {
	const allow = "waypost-db:allow-destructive"
	var stmt []sqlToken
	var markers []int
	var pending []sqlToken
	var pendingMarkers []int
	pendingEnd := 0
	started := false
	depth := 0
	for cursor := 0; cursor < len(source); {
		start := cursor
		value := sqlLex.FindString(source[cursor:])
		if len(value) >= 2 && value[0] == '$' && value[len(value)-1] == '$' {
			bodyStart := cursor + len(value)
			if end := strings.Index(source[bodyStart:], value); end >= 0 {
				value = source[cursor : bodyStart+end+len(value)]
			}
		}
		cursor += len(value)
		tokenLine := line
		line += strings.Count(source[start:cursor], "\n")
		switch {
		case strings.TrimSpace(value) == "":
			continue
		case strings.HasPrefix(value, "--"), strings.HasPrefix(value, "/*"):
			if strings.HasPrefix(value, "--") && strings.Contains(value, allow) {
				if !started {
					return // A directive in the file header authorizes the whole file.
				}
				if pending != nil && tokenLine == pendingEnd {
					pendingMarkers = append(pendingMarkers, tokenLine)
				} else {
					markers = append(markers, tokenLine)
				}
			}
			continue
		case value == ";" && depth == 0:
			s.checkStatement(rel, pending, pendingMarkers, pendingEnd)
			pending, pendingMarkers, pendingEnd = stmt, markers, tokenLine
			stmt, markers = nil, nil
			continue
		case value == ")":
			depth = max(0, depth-1)
		}
		if pending != nil {
			s.checkStatement(rel, pending, pendingMarkers, pendingEnd)
			pending = nil
		}
		started = true
		stmt = append(stmt, sqlToken{value: value, line: tokenLine, depth: depth})
		if value == "(" {
			depth++
		}
	}
	s.checkStatement(rel, pending, pendingMarkers, pendingEnd)
	s.checkStatement(rel, stmt, markers, line)
}

func (s *scanner) checkStatement(rel string, stmt []sqlToken, markers []int, endLine int) {
	if len(stmt) == 0 {
		return
	}
	// A file header or preceding/inline statement comment can authorize DDL.
	for _, line := range markers {
		if line >= stmt[0].line-1 && line <= endLine {
			return
		}
	}
	words := make([]string, len(stmt))
	for i, t := range stmt {
		words[i] = strings.ToUpper(t.value)
	}
	alterTable := false
	for i, word := range words {
		prev, next := "", ""
		if i > 0 {
			prev = words[i-1]
		}
		if i+1 < len(words) {
			next = words[i+1]
		}
		if stmt[i].depth == 0 && word == "ALTER" && next == "TABLE" {
			alterTable = true
		}
		var reason string
		switch {
		case word == "DROP":
			switch next {
			case "TABLE", "COLUMN", "SCHEMA", "DATABASE", "VIEW":
				reason = word + " " + next
			case "CONSTRAINT", "CHECK", "DEFAULT", "FOREIGN", "INDEX", "KEY", "NOT", "PARTITION", "PRIMARY":
				// Other ALTER TABLE actions do not remove a column.
			default:
				if alterTable && stmt[i].depth == 0 && sqlIdentifier.MatchString(next) {
					reason = "DROP COLUMN"
				}
			}
		case word == "ALTER" && next == "COLUMN" && i+3 < len(words) &&
			(words[i+3] == "TYPE" || i+5 < len(words) && words[i+3] == "SET" && words[i+4] == "DATA" && words[i+5] == "TYPE"):
			reason = "ALTER COLUMN TYPE"
		case word == "TRUNCATE" && (i == 0 || prev == "BEGIN" || prev == "THEN" || prev == "ELSE"):
			reason = word
		case prev == "EXECUTE" || prev == "DO" || (i == 3 && words[0] == "DO" && words[1] == "LANGUAGE"):
			value := stmt[i].value
			if delimiter := sqlDollar.FindString(value); delimiter != "" && len(value) >= 2*len(delimiter) {
				s.scanSQLBody(rel, value[len(delimiter):len(value)-len(delimiter)], stmt[i].line)
			} else if prev == "EXECUTE" && len(value) >= 2 && value[0] == '\'' && value[len(value)-1] == '\'' {
				s.scanSQLBody(rel, strings.ReplaceAll(value[1:len(value)-1], "''", "'"), stmt[i].line)
			}
		case word == "DELETE" && next == "FROM":
			level := stmt[i].depth
			hasWhere := false
			for j := i + 2; j < len(words) && stmt[j].depth >= level; j++ {
				if words[j] == "WHERE" && stmt[j].depth == level {
					hasWhere = true
					break
				}
			}
			if !hasWhere {
				reason = "DELETE FROM without WHERE"
			}
		}
		if reason != "" {
			s.add(DestructiveDDL, rel, stmt[i].line, reason+":"+strings.Join(words, " "), reason+" in a migration")
		}
	}
}

// splitSQL splits at a separator outside strings and parentheses.
func splitSQL(source, separator string) (parts []string) {
	depth, start, quoted := 0, 0, false
	for i := 0; i < len(source); i++ {
		switch c := source[i]; {
		case c == '\'':
			quoted = !quoted // A doubled quote toggles twice.
		case quoted:
		case c == '(' || c == '[':
			depth++
		case c == ')' || c == ']':
			depth--
		case depth == 0 && strings.HasPrefix(source[i:], separator):
			parts = append(parts, source[start:i])
			start = i + len(separator)
			i = start - 1
		}
	}
	return append(parts, source[start:])
}

type sqlStatement struct {
	code   string // Without comments, strings and dollar-quoted bodies.
	text   string // Without comments.
	offset int
	bodies [][2]int // Dollar-quoted contents within text.
}

// lastingStatements leaves out what a transaction rolls back. It reuses the slice.
func lastingStatements(statements []sqlStatement) []sqlStatement {
	kept := statements[:0]
	marks := make(map[string]int) // By savepoint. The transaction itself has no name.
	for _, st := range statements {
		if m := startSavepoint.FindStringSubmatch(st.code); m != nil {
			name := strings.ToLower(m[1])
			if _, open := marks[name]; !open || name != "" { // A second BEGIN changes nothing.
				marks[name] = len(kept)
			}
		} else if m := rollbackTo.FindStringSubmatch(st.code); m != nil {
			if mark, ok := marks[strings.ToLower(m[1])]; ok {
				kept = kept[:min(mark, len(kept))]
			}
		} else if endTransaction.MatchString(st.code) {
			mark, open := marks[""]
			if word := strings.ToLower(st.code[:3]); open && (word == "rol" || word == "abo") {
				kept = kept[:min(mark, len(kept))]
			} else {
				kept = append(kept, st)
			}
			clear(marks)
		} else {
			kept = append(kept, st)
		}
	}
	return kept
}

// sqlStatements splits source at top-level semicolons. Blanked text keeps its length.
func sqlStatements(source string) []sqlStatement {
	code, text := []byte(source), []byte(source)
	var out []sqlStatement
	var bodies [][2]int
	begin := 0
	finish := func(end int) {
		visible := begin
		for visible < end && (code[visible] == ' ' || code[visible] == '\n' || code[visible] == '\t' || code[visible] == '\r') {
			visible++
		}
		if visible < end {
			for i := range bodies {
				bodies[i][0] -= visible
				bodies[i][1] -= visible
			}
			out = append(out, sqlStatement{string(code[visible:end]), string(text[visible:end]), visible, bodies})
		}
		begin, bodies = end+1, nil
	}
	for cursor := 0; cursor < len(source); {
		value := sqlLex.FindString(source[cursor:])
		if value == "" {
			break
		}
		end := cursor + len(value)
		switch {
		case strings.HasPrefix(value, "--"), strings.HasPrefix(value, "/*"):
			blankBytes(code, cursor, end)
			blankBytes(text, cursor, end)
		case value[0] == '\'' && len(value) > 1:
			blankBytes(code, cursor, end)
		case len(value) > 1 && value[0] == '$' && value[len(value)-1] == '$':
			if length := strings.Index(source[end:], value); length >= 0 {
				bodies = append(bodies, [2]int{end, end + length})
				blankComments(text, end, end+length)
				end += length + len(value)
				blankBytes(code, cursor, end)
			}
		case value == ";":
			finish(cursor)
		}
		cursor = end
	}
	finish(len(source))
	return out
}

// blankComments clears the comments of a dollar-quoted body.
func blankComments(text []byte, start, end int) {
	for start < end {
		value := sqlLex.Find(text[start:end])
		if len(value) == 0 {
			return
		}
		if bytes.HasPrefix(value, []byte("--")) || bytes.HasPrefix(value, []byte("/*")) {
			blankBytes(text, start, start+len(value))
		}
		start += len(value)
	}
}

func blankBytes(out []byte, start, end int) {
	for i := start; i < end; i++ {
		if out[i] != '\n' {
			out[i] = ' '
		}
	}
}
