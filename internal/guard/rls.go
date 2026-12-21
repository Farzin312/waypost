package guard

import (
	"bytes"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/repoview"
)

const (
	sqlPart = `(?:"[^"]+"|[a-z_][a-z0-9_$]*)`
	sqlName = `(` + sqlPart + `(?:\s*\.\s*` + sqlPart + `)?)`
)

var (
	createTable    = regexp.MustCompile(`(?i)\bcreate\s+(?:unlogged\s+)?table\s+(?:if\s+not\s+exists\s+)?` + sqlName)
	alterTable     = regexp.MustCompile(`(?is)\balter\s+table\s+(?:if\s+exists\s+)?(?:only\s+)?` + sqlName + `(?:\s*\*)?\s+(.*)`)
	dropObjects    = regexp.MustCompile(`(?i)\bdrop\s+(table|schema|function|procedure|event\s+trigger)\s+(?:if\s+exists\s+)?(` + sqlName + `(?:\s*,\s*` + sqlName + `)*)`)
	switchRLS      = regexp.MustCompile(`(?i)\b(enable|disable)\s+row\s+level\s+security\b`)
	renameTable    = regexp.MustCompile(`(?i)^rename\s+to\s+` + sqlName)
	moveTable      = regexp.MustCompile(`(?i)^set\s+schema\s+` + sqlName)
	createFunction = regexp.MustCompile(`(?i)\bcreate\s+(?:or\s+replace\s+)?(?:function|procedure)\s+` + sqlName)
	createTrigger  = regexp.MustCompile(`(?is)\bcreate\s+event\s+trigger\s+` + sqlName + `\s.*\bexecute\s+(?:function|procedure)\s+` + sqlName)
	alterTrigger   = regexp.MustCompile(`(?i)\balter\s+event\s+trigger\s+` + sqlName + `\s+(enable|disable)\b`)
	forNewTables   = regexp.MustCompile(`(?i)\breturns\s+event_trigger\b`)
	searchPath     = regexp.MustCompile(`(?is)^(?:set\s+(?:session\s+|local\s+)?search_path\s*(?:=|\bto\b)(.*)|select\s+(?:pg_catalog\s*\.\s*)?set_config\s*\(\s*'search_path'\s*,\s*('[^']*').*)$`)
	resetPath      = regexp.MustCompile(`(?i)^(?:reset\s+(?:search_path|all)|discard\s+all)\b`)
	executeSQL     = regexp.MustCompile(`(?i)\bexecute\b(\s+(?:function|procedure|on)\b)?`)
	literalSQL     = regexp.MustCompile(`(?is)^\s*(?:'((?:''|[^'])*)'|\$\$(.*?)\$\$|\$q\$(.*?)\$q\$)\s*$`)
	sqlString      = regexp.MustCompile(`'((?:''|[^'])*)'`)
	wholeName      = regexp.MustCompile(`(?i)^` + sqlName + `$`)
	sqlCall        = regexp.MustCompile(`(?i)\b([a-z_][a-z0-9_$]*)"?\s*\(`)
	tableCatalog   = regexp.MustCompile(`(?i)\b(?:pg_tables|pg_class|information_schema\s*\.\s*tables|pg_stat_user_tables)\b`)
	ddlStart       = regexp.MustCompile(`(?i)^(?:create|alter|drop|set|reset|discard|select|with|call|do)\b`)
	callStart      = regexp.MustCompile(`(?i)^(?:select|with|call)\b`)
)

type tableName struct{ schema, name string }

type rlsStatus int

const (
	exposed rlsStatus = iota
	protected
	unclear // Dynamic SQL may have changed it.
)

type tableState struct {
	path    string
	line    int
	status  rlsStatus
	allowed bool
}

type functionKind int

const (
	otherFunction   functionKind = iota
	enablesOnCall                // Enables row level security on tables chosen at run time.
	enablesOnCreate              // An event trigger function that covers each new table.
)

type eventTrigger struct {
	function string
	enabled  bool
}

// databaseState is what the migrations of one Supabase project leave behind.
type databaseState struct {
	tables    map[tableName]*tableState
	functions map[string]functionKind
	triggers  map[string]*eventTrigger
	// unclearPath and unclearLine locate the first statement the replay cannot follow.
	unclearPath string
	unclearLine int
}

// parseName leaves the schema empty when the statement does not give one.
func parseName(name string) tableName {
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
	return tableName{"", parts[0]}
}

// scanRLS reports public tables that no Supabase migration protects. Supabase
// serves the public schema to every holder of the publishable key. A finding
// blocks only when the statements settle the answer.
func (s *scanner) scanRLS(view *repoview.View, migration func(string) bool) {
	projects := make(map[string]*databaseState)
	for _, rel := range view.Paths() { // Migration names sort in the order they run.
		dir := path.Dir(rel)
		if path.Base(dir) != "migrations" || path.Base(path.Dir(dir)) != "supabase" || path.Ext(rel) != ".sql" ||
			!view.Files[rel].Regular() || !migration(rel) {
			continue
		}
		raw, err := view.Read(rel, maxFileBytes)
		if err != nil {
			continue // The file scan reports it.
		}
		if projects[dir] == nil {
			projects[dir] = &databaseState{tables: make(map[tableName]*tableState), functions: make(map[string]functionKind), triggers: make(map[string]*eventTrigger)}
		}
		projects[dir].replay(rel, raw)
	}
	for _, db := range projects {
		var unknown []string
		for table, state := range db.tables {
			if table.schema != "public" || state.allowed {
				continue
			}
			switch state.status {
			case exposed:
				s.add(MissingRLS, state.path, state.line, table.name, "table "+table.name+" is in the public schema without row level security; enable it in a new migration")
			case unclear:
				unknown = append(unknown, table.name)
			}
		}
		if len(unknown) > 0 {
			slices.Sort(unknown)
			shown := strings.Join(unknown[:min(5, len(unknown))], ", ")
			s.add(UnclearRLS, db.unclearPath, db.unclearLine, "", fmt.Sprintf("dynamic SQL hides whether %d public table(s) have row level security (%s); check them in the database or enable each one by name", len(unknown), shown))
		}
	}
}

// migrationReplay applies one migration file. Supabase resets the session
// settings between files.
type migrationReplay struct {
	*databaseState
	rel     string
	raw     []byte
	schemas []string
	block   string // The DO block around the current statement.
	line    int
	counted int
	allowed map[int]bool
}

func (db *databaseState) replay(rel string, raw []byte) {
	r := migrationReplay{databaseState: db, rel: rel, raw: raw, schemas: []string{"public"}, line: 1, allowed: make(map[int]bool)}
	for _, st := range sqlStatements(string(raw)) {
		r.run(st, st.offset, false)
	}
}

// at returns the line of offset. Statements run in source order.
func (r *migrationReplay) at(offset int) int {
	r.line += bytes.Count(r.raw[r.counted:offset], []byte{'\n'})
	r.counted = offset
	return r.line
}

func (r *migrationReplay) exempt(offset int) bool {
	line := r.at(offset)
	allowed, known := r.allowed[line]
	if !known {
		allowed = securityAllowed(r.raw, offset)
		r.allowed[line] = allowed
	}
	return allowed
}

// table finds an existing table the way the search path does. A new table goes
// into the first schema.
func (r *migrationReplay) table(name string) tableName {
	table := parseName(name)
	if table.schema != "" {
		return table
	}
	for _, schema := range r.schemas {
		if table.schema = schema; r.tables[table] != nil {
			return table
		}
	}
	return r.newTable(name)
}

func (r *migrationReplay) newTable(name string) tableName {
	table := parseName(name)
	if table.schema == "" {
		table.schema = r.schemas[0]
	}
	return table
}

func (r *migrationReplay) set(table *tableState, status rlsStatus, offset int) {
	if table == nil {
		return
	}
	table.status = status
	if status == exposed {
		table.path, table.line = r.rel, r.at(offset)
		table.allowed = table.allowed || r.exempt(offset)
	}
}

// doubt records dynamic SQL that may have given tables this status.
func (r *migrationReplay) doubt(status rlsStatus, offset int) {
	for _, table := range r.tables {
		if table.status != status {
			table.status = unclear
		}
	}
	if r.unclearPath == "" {
		r.unclearPath, r.unclearLine = r.rel, r.at(offset)
	}
}

// run applies one statement. A statement in a block can follow BEGIN or THEN,
// so its keywords count anywhere. Elsewhere they start the statement.
func (r *migrationReplay) run(st sqlStatement, offset int, block bool) {
	if !block && !ddlStart.MatchString(st.code) {
		return
	}
	find := func(re *regexp.Regexp) []string {
		m := re.FindStringSubmatchIndex(st.code)
		if m == nil || !block && m[0] != 0 {
			return nil
		}
		groups := make([]string, len(m)/2)
		for i := range groups {
			if m[2*i] >= 0 {
				groups[i] = st.code[m[2*i]:m[2*i+1]]
			}
		}
		return groups
	}
	if m := find(createFunction); m != nil {
		kind := otherFunction
		if switchRLS.MatchString(st.text) {
			kind = enablesOnCall
			if forNewTables.MatchString(st.code) {
				kind = enablesOnCreate
			}
		}
		r.functions[parseName(m[1]).name] = kind
	} else if m := find(createTrigger); m != nil {
		r.triggers[parseName(m[1]).name] = &eventTrigger{function: parseName(m[2]).name, enabled: true}
	} else if m := find(alterTrigger); m != nil {
		if trigger := r.triggers[parseName(m[1]).name]; trigger != nil {
			trigger.enabled = strings.EqualFold(m[2], "enable")
		}
	} else if m := find(createTable); m != nil {
		if table := r.newTable(m[1]); r.tables[table] == nil { // IF NOT EXISTS keeps the table that is there.
			state := &tableState{}
			r.tables[table] = state
			r.set(state, exposed, offset)
			if r.coversNewTables() {
				state.status = protected
			}
		}
	} else if m := find(alterTable); m != nil {
		r.alter(r.table(m[1]), m[2], offset)
	} else if m := find(dropObjects); m != nil {
		r.drop(strings.ToLower(strings.Join(strings.Fields(m[1]), " ")), strings.Split(m[2], ","))
	} else if m := executeSQL.FindStringSubmatchIndex(st.code); block && m != nil {
		if m[2] < 0 {
			r.execute(st.text[m[1]:], offset)
		}
	} else if m := searchPath.FindStringSubmatch(st.text); m != nil {
		r.schemas = nil
		for _, schema := range strings.Split(strings.Trim(strings.TrimSpace(m[1]+m[2]), `'`), ",") {
			schema = strings.Trim(strings.TrimSpace(schema), `'`)
			if schema != "" && schema != `"$user"` && schema != "$user" && !strings.EqualFold(schema, "default") {
				r.schemas = append(r.schemas, parseName(schema).name)
			}
		}
		if len(r.schemas) == 0 {
			r.schemas = []string{"public"}
		}
	} else if resetPath.MatchString(st.code) {
		r.schemas = []string{"public"}
	} else if !block && len(st.bodies) > 0 && strings.EqualFold(st.code[:2], "do") {
		for _, body := range st.bodies {
			r.block = st.text[body[0]:body[1]]
			for _, inner := range sqlStatements(r.block) {
				r.run(inner, offset+body[0]+inner.offset, true)
			}
		}
	} else if block || callStart.MatchString(st.code) {
		for _, call := range sqlCall.FindAllStringSubmatch(st.code, -1) {
			if r.functions[strings.ToLower(call[1])] == enablesOnCall {
				r.doubt(protected, offset)
			}
		}
	}
}

func (r *migrationReplay) coversNewTables() bool {
	for _, trigger := range r.triggers {
		if trigger.enabled && r.functions[trigger.function] == enablesOnCreate {
			return true
		}
	}
	return false
}

func (r *migrationReplay) alter(table tableName, actions string, offset int) {
	for _, change := range switchRLS.FindAllStringSubmatch(actions, -1) {
		status := exposed
		if strings.EqualFold(change[1], "enable") {
			status = protected
		}
		r.set(r.tables[table], status, offset)
	}
	target := table
	if to := renameTable.FindStringSubmatch(actions); to != nil {
		target.name = parseName(to[1]).name
	} else if to := moveTable.FindStringSubmatch(actions); to != nil {
		target.schema = parseName(to[1]).name
	}
	if state := r.tables[table]; state != nil && target != table {
		delete(r.tables, table)
		r.tables[target] = state
	}
}

func (r *migrationReplay) drop(kind string, names []string) {
	for _, name := range names {
		switch kind {
		case "table":
			delete(r.tables, r.table(name))
		case "schema":
			for table := range r.tables {
				if table.schema == parseName(name).name {
					delete(r.tables, table)
				}
			}
		case "event trigger":
			delete(r.triggers, parseName(name).name)
		default:
			delete(r.functions, parseName(name).name)
		}
	}
}

// execute follows EXECUTE in a DO block. A complete string runs as written. An
// assembled one covers every table when the block reads the catalog, or the
// tables that the block names.
func (r *migrationReplay) execute(expression string, offset int) {
	if m := literalSQL.FindStringSubmatch(expression); m != nil {
		for _, st := range sqlStatements(strings.ReplaceAll(m[1], "''", "'") + m[2] + m[3]) {
			r.run(st, offset, false)
		}
		return
	}
	change := switchRLS.FindStringSubmatch(expression)
	if change == nil {
		return
	}
	status := exposed
	if strings.EqualFold(change[1], "enable") {
		status = protected
	}
	var named []*tableState
	for _, m := range sqlString.FindAllStringSubmatch(r.block, -1) {
		if wholeName.MatchString(m[1]) {
			if table := r.tables[r.table(m[1])]; table != nil {
				named = append(named, table)
			}
		}
	}
	catalog := tableCatalog.MatchString(r.block)
	switch {
	case catalog && len(named) == 0:
		for _, table := range r.tables {
			r.set(table, status, offset)
		}
	case !catalog && len(named) > 0:
		for _, table := range named {
			r.set(table, status, offset)
		}
	default:
		r.doubt(status, offset)
	}
}

type sqlStatement struct {
	code   string // Without comments, strings and dollar-quoted bodies.
	text   string // Without comments.
	offset int
	bodies [][2]int // Dollar-quoted contents within text.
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
