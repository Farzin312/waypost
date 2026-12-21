package guard

import (
	"bytes"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/repoview"
)

var (
	sqlName      = `((?:"[^"]+"|[a-z_][a-z0-9_$]*)(?:\s*\.\s*(?:"[^"]+"|[a-z_][a-z0-9_$]*))?)`
	createTable  = regexp.MustCompile(`(?i)\bcreate\s+(?:unlogged\s+)?table\s+(?:if\s+not\s+exists\s+)?` + sqlName)
	alterTable   = regexp.MustCompile(`(?i)\balter\s+table\s+(?:if\s+exists\s+)?(?:only\s+)?` + sqlName + `(?:\s*\*)?\s+([^;]*)`)
	dropTables   = regexp.MustCompile(`(?i)\bdrop\s+table\s+(?:if\s+exists\s+)?(` + sqlName + `(?:\s*,\s*` + sqlName + `)*)`)
	switchRLS    = regexp.MustCompile(`(?i)\b(enable|disable)\s+row\s+level\s+security\b`)
	renameTable  = regexp.MustCompile(`(?i)^rename\s+to\s+` + sqlName)
	moveTable    = regexp.MustCompile(`(?i)^set\s+schema\s+` + sqlName)
	executeRLS   = regexp.MustCompile(`(?i)\bexecute\b[^;]*?\benable\s+row\s+level\s+security\b`)
	eventTrigger = regexp.MustCompile(`(?i)\b(create|drop)\s+event\s+trigger\b`)
	sqlBlock     = regexp.MustCompile(`(?i)\bcreate\s+(?:or\s+replace\s+)?(?:function|procedure)\b|\bdo\s+(?:language\s+\w+\s+)?\$`)
	forNewTables = regexp.MustCompile(`(?i)\breturns\s+event_trigger\b`)
)

type tableName struct{ schema, name string }

type tableState struct {
	path      string
	line      int
	protected bool
	allowed   bool
}

// databaseState replays the migrations of one Supabase project in order.
type databaseState struct {
	tables map[tableName]*tableState
	// autoFunction is a trigger function that enables row level security on new
	// tables. It has no effect until an event trigger calls it.
	autoFunction bool
	auto         bool
}

func parseTable(name string) tableName {
	parts := strings.Split(name, ".")
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(part, `"`) {
			parts[i] = strings.Trim(part, `"`)
		} else {
			parts[i] = strings.ToLower(part)
		}
	}
	if len(parts) == 2 {
		return tableName{parts[0], parts[1]}
	}
	return tableName{"public", parts[0]}
}

// scanRLS reports public tables that no Supabase migration protects. Supabase
// serves the public schema to every holder of the publishable key.
func (s *scanner) scanRLS(view *repoview.View, ignored func(string) bool) {
	projects := make(map[string]*databaseState)
	for _, rel := range view.Paths() { // Migration names sort in the order they run.
		dir := path.Dir(rel)
		if path.Base(dir) != "migrations" || path.Base(path.Dir(dir)) != "supabase" || path.Ext(rel) != ".sql" ||
			!view.Files[rel].Regular() || ignored(rel) || testFile(rel) {
			continue
		}
		raw, err := view.Read(rel, maxFileBytes)
		if err != nil {
			continue // The file scan reports it.
		}
		if projects[dir] == nil {
			projects[dir] = &databaseState{tables: make(map[tableName]*tableState)}
		}
		projects[dir].replay(rel, raw)
	}
	for _, db := range projects {
		for table, state := range db.tables {
			if table.schema == "public" && !state.protected && !state.allowed {
				s.add(MissingRLS, state.path, state.line, table.name, "table "+table.name+" is in the public schema without row level security; enable it in a new migration")
			}
		}
	}
}

func (db *databaseState) replay(rel string, raw []byte) {
	text, code := sqlCode(raw)
	type event struct {
		offset int
		apply  func(line int)
	}
	var events []event
	on := func(offset int, apply func(int)) { events = append(events, event{offset, apply}) }
	protect := func(table tableName, enable bool, offset int) {
		on(offset, func(line int) {
			state := db.tables[table]
			if state == nil {
				return
			}
			state.protected = enable
			if !enable {
				state.path, state.line = rel, line
				state.allowed = state.allowed || securityAllowed(raw, offset)
			}
		})
	}
	for _, m := range createTable.FindAllStringSubmatchIndex(code, -1) {
		table := parseTable(code[m[2]:m[3]])
		on(m[0], func(line int) {
			if db.tables[table] == nil { // IF NOT EXISTS keeps the table that is there.
				db.tables[table] = &tableState{path: rel, line: line, protected: db.auto, allowed: securityAllowed(raw, m[0])}
			}
		})
	}
	for _, m := range alterTable.FindAllStringSubmatchIndex(code, -1) {
		table, actions := parseTable(code[m[2]:m[3]]), code[m[4]:m[5]]
		for _, change := range switchRLS.FindAllStringSubmatch(actions, -1) {
			protect(table, strings.EqualFold(change[1], "enable"), m[0])
		}
		target := table
		if to := renameTable.FindStringSubmatch(actions); to != nil {
			target.name = parseTable(to[1]).name
		} else if to := moveTable.FindStringSubmatch(actions); to != nil {
			target.schema = parseTable(to[1]).name
		}
		if target != table {
			on(m[0], func(int) {
				if state := db.tables[table]; state != nil {
					delete(db.tables, table)
					db.tables[target] = state
				}
			})
		}
	}
	for _, m := range dropTables.FindAllStringSubmatchIndex(code, -1) {
		names := strings.Split(code[m[2]:m[3]], ",")
		on(m[0], func(int) {
			for _, name := range names {
				delete(db.tables, parseTable(name))
			}
		})
	}
	blocks := sqlBlock.FindAllStringIndex(code, -1)
	for _, m := range executeRLS.FindAllStringIndex(text, -1) {
		if code[m[0]:m[0]+len("execute")] != text[m[0]:m[0]+len("execute")] {
			continue // The word is inside a string.
		}
		if named := alterTable.FindStringSubmatch(text[m[0]:m[1]]); named != nil {
			protect(parseTable(named[1]), true, m[0])
			continue
		}
		start := 0
		for _, block := range blocks {
			if block[0] < m[0] {
				start = block[0]
			}
		}
		if forNewTables.MatchString(code[start:m[0]]) {
			on(m[0], func(int) { db.autoFunction = true })
			continue
		}
		// A loop over pg_tables protects the tables that exist when it runs.
		on(m[0], func(int) {
			for _, state := range db.tables {
				state.protected = true
			}
		})
	}
	for _, m := range eventTrigger.FindAllStringSubmatchIndex(code, -1) {
		create := strings.EqualFold(code[m[2]:m[3]], "create")
		on(m[0], func(int) { db.auto = create && db.autoFunction })
	}
	slices.SortStableFunc(events, func(a, b event) int { return a.offset - b.offset })
	line, last := 1, 0
	for _, e := range events {
		line += bytes.Count(raw[last:e.offset], []byte{'\n'})
		last = e.offset
		e.apply(line)
	}
}

// sqlCode blanks comments in text, and comments and string literals in code.
// Both keep the byte offsets of the source.
func sqlCode(raw []byte) (text, code string) {
	withStrings, plain := bytes.Clone(raw), bytes.Clone(raw)
	source := string(raw)
	blank := func(out []byte, start, end int) {
		for i := start; i < end; i++ {
			if out[i] != '\n' {
				out[i] = ' '
			}
		}
	}
	for cursor := 0; cursor < len(source); {
		value := sqlLex.FindString(source[cursor:])
		if value == "" {
			break
		}
		end := cursor + len(value)
		switch {
		case strings.HasPrefix(value, "--"), strings.HasPrefix(value, "/*"):
			blank(withStrings, cursor, end)
			blank(plain, cursor, end)
		case value[0] == '\'' && len(value) > 1:
			blank(plain, cursor, end)
		}
		cursor = end
	}
	return string(withStrings), string(plain)
}
