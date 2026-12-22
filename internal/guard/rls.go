package guard

import (
	"bytes"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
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
	createSchema   = regexp.MustCompile(`(?i)\bcreate\s+schema\s+(?:if\s+not\s+exists\s+)?` + sqlName)
	searchPath     = regexp.MustCompile(`(?is)^(?:set\s+(?:session\s+|(local)\s+)?search_path\s*(?:=|\bto\b)(.*)|select\s+(?:pg_catalog\s*\.\s*)?set_config\s*\(\s*'search_path'\s*,\s*'([^']*)'\s*,\s*(true)?.*)$`)
	endTransaction = regexp.MustCompile(`(?i)^(?:commit|rollback|end|abort)\b`)
	resetPath      = regexp.MustCompile(`(?i)^(?:reset\s+(?:search_path|all)|discard\s+all)\b`)
	executeSQL     = regexp.MustCompile(`(?i)\bexecute\b(\s+(?:function|procedure|on)\b)?`)
	literalSQL     = regexp.MustCompile(`(?is)^\s*(?:'((?:''|[^'])*)'|\$\$(.*?)\$\$|\$q\$(.*?)\$q\$)\s*$`)
	sqlString      = regexp.MustCompile(`'((?:''|[^'])*)'`)
	formatSQL      = regexp.MustCompile(`(?is)^\s*format\s*\((.*)\)\s*$`)
	formatArgument = regexp.MustCompile(`%(?:([0-9]+)\$)?[-0-9]*([ILs%])`)
	quotedValue    = regexp.MustCompile(`(?is)^\s*(?:(?:quote_ident|quote_literal)\s*\(\s*)?(?:'((?:''|[^'])*)'|"?([a-z_][a-z0-9_$]*)"?(?:\s*\.\s*"?[a-z0-9_$]+"?)?)\s*(?:::\s*\w+\s*)?\)?\s*$`)
	arrayLoop      = regexp.MustCompile(`(?is)\b(?:foreach\s+([a-z_]\w*)\s+in\s+array|for\s+([a-z_]\w*)\s+in\s+select\s+unnest\s*\()\s*\(?\s*array\s*\[([^\]]*)\]`)
	wholeName      = regexp.MustCompile(`(?i)^` + sqlName + `$`)
	sqlCall        = regexp.MustCompile(`(?i)` + sqlName + `\s*\(`)
	tableCatalog   = regexp.MustCompile(`(?i)\b(?:pg_tables|pg_class|information_schema\s*\.\s*tables|pg_stat_user_tables)\b`)
	ddlStart       = regexp.MustCompile(`(?i)^(?:create|alter|drop|set|reset|discard|select|with|call|do|commit|rollback|end|abort)\b`)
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
	changesOnCall                // Changes row level security on tables chosen at run time.
	enablesOnCreate              // An event trigger function that covers each new table.
)

type eventTrigger struct {
	function tableName
	enabled  bool
}

// databaseState is what the migrations of one Supabase project leave behind.
type databaseState struct {
	tables    map[tableName]*tableState
	schemas   map[string]bool // Created here. Others may exist too.
	functions map[tableName]functionKind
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
			projects[dir] = &databaseState{tables: make(map[tableName]*tableState), schemas: map[string]bool{"public": true},
				functions: make(map[tableName]functionKind), triggers: make(map[string]*eventTrigger)}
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
	path    []string // The search path.
	session []string // The path that a transaction restores.
	block   sqlBlock // The DO block around the current statement.
	line    int
	counted int
	allowed map[int]bool
	// swept is the last status given to every table, until one changes again.
	swept     bool
	sweptTo   rlsStatus
	sweptSure bool
}

// sqlBlock is what the body of a DO block says about its dynamic SQL.
type sqlBlock struct {
	values  map[string][]string // Loop variables over a literal array.
	catalog bool                // It reads the table catalog
	named   bool                // and names a table, so it may filter the list.
}

func (db *databaseState) replay(rel string, raw []byte) {
	r := migrationReplay{databaseState: db, rel: rel, raw: raw, path: []string{"public"}, line: 1, allowed: make(map[int]bool)}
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
	for _, schema := range r.path {
		if table.schema = schema; r.tables[table] != nil {
			return table
		}
	}
	return r.create(name)
}

// create resolves the name of a new object. PostgreSQL skips a schema that does
// not exist.
func (r *migrationReplay) create(name string) tableName {
	table := parseName(name)
	if table.schema == "" {
		table.schema = r.path[0]
		if i := slices.IndexFunc(r.path, func(schema string) bool { return r.schemas[schema] }); i >= 0 {
			table.schema = r.path[i]
		}
	}
	return table
}

func (r *migrationReplay) set(table *tableState, status rlsStatus, offset int) {
	if table == nil {
		return
	}
	r.swept = false
	table.status = status
	if status == exposed {
		table.path, table.line = r.rel, r.at(offset)
		table.allowed = table.allowed || r.exempt(offset)
	}
}

// sweep gives every table a status, or records that dynamic SQL may have.
func (r *migrationReplay) sweep(status rlsStatus, sure bool, offset int) {
	if r.swept && r.sweptTo == status && r.sweptSure == sure {
		return
	}
	for _, table := range r.tables {
		if sure {
			r.set(table, status, offset)
		} else if table.status != status {
			table.status = unclear
		}
	}
	if !sure {
		r.doubt(offset)
	}
	r.swept, r.sweptTo, r.sweptSure = true, status, sure
}

func (r *migrationReplay) doubt(offset int) {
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
		kind, enables, disables := otherFunction, false, false
		for _, change := range switchRLS.FindAllStringSubmatch(st.text, -1) {
			enables = enables || strings.EqualFold(change[1], "enable")
			disables = disables || strings.EqualFold(change[1], "disable")
		}
		if forNewTables.MatchString(st.code) {
			if enables && !disables {
				kind = enablesOnCreate
			}
		} else if enables || disables {
			kind = changesOnCall
		}
		r.functions[r.create(m[1])] = kind
	} else if m := find(createTrigger); m != nil {
		r.triggers[parseName(m[1]).name] = &eventTrigger{function: r.create(m[2]), enabled: true}
	} else if m := find(alterTrigger); m != nil {
		if trigger := r.triggers[parseName(m[1]).name]; trigger != nil {
			trigger.enabled = strings.EqualFold(m[2], "enable")
		}
	} else if m := find(createTable); m != nil {
		if table := r.create(m[1]); r.tables[table] == nil { // IF NOT EXISTS keeps the table that is there.
			state := &tableState{}
			r.tables[table] = state
			r.set(state, exposed, offset)
			if r.coversNewTables() {
				state.status = protected
			} else if parseName(m[1]).schema == "" && table.schema != r.path[0] {
				state.status = unclear // An earlier schema in the path may exist outside the migrations.
				r.doubt(offset)
			}
		}
	} else if m := find(createSchema); m != nil {
		r.schemas[parseName(m[1]).name] = true
	} else if m := find(alterTable); m != nil {
		r.alter(r.table(m[1]), m[2], offset)
	} else if m := find(dropObjects); m != nil {
		r.drop(strings.ToLower(strings.Join(strings.Fields(m[1]), " ")), strings.Split(m[2], ","))
	} else if m := executeSQL.FindStringSubmatchIndex(st.code); block && m != nil {
		if m[2] < 0 {
			r.execute(st.text[m[1]:], offset)
		}
	} else if m := searchPath.FindStringSubmatch(st.text); m != nil {
		if local := m[1] != "" || m[4] != ""; local && r.session == nil {
			r.session = r.path
		} else if !local {
			r.session = nil
		}
		r.path = nil
		for _, schema := range strings.Split(m[2]+m[3], ",") {
			schema = strings.Trim(strings.TrimSpace(schema), `'`)
			if schema != "" && schema != `"$user"` && schema != "$user" && !strings.EqualFold(schema, "default") {
				r.path = append(r.path, parseName(schema).name)
			}
		}
		if len(r.path) == 0 {
			r.path = []string{"public"}
		}
	} else if !block && endTransaction.MatchString(st.code) {
		if r.session != nil {
			r.path, r.session = r.session, nil
		}
	} else if resetPath.MatchString(st.code) {
		r.path, r.session = []string{"public"}, nil
	} else if !block && len(st.bodies) > 0 && strings.EqualFold(st.code[:2], "do") {
		for _, body := range st.bodies {
			source := st.text[body[0]:body[1]]
			r.block = r.readBlock(source)
			for _, inner := range sqlStatements(source) {
				r.run(inner, offset+body[0]+inner.offset, true)
			}
		}
	} else if block || callStart.MatchString(st.code) {
		for _, call := range sqlCall.FindAllStringSubmatch(st.code, -1) {
			if r.functions[r.create(call[1])] == changesOnCall {
				r.sweep(protected, false, offset)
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
			delete(r.schemas, parseName(name).name)
		case "event trigger":
			delete(r.triggers, parseName(name).name)
		default:
			delete(r.functions, r.create(name))
		}
	}
}

func (r *migrationReplay) readBlock(source string) sqlBlock {
	block := sqlBlock{values: make(map[string][]string), catalog: tableCatalog.MatchString(source)}
	for _, m := range arrayLoop.FindAllStringSubmatch(source, -1) {
		var values []string
		for _, value := range sqlString.FindAllStringSubmatch(m[3], -1) {
			values = append(values, value[1])
		}
		block.values[strings.ToLower(m[1]+m[2])] = values
	}
	if block.catalog {
		for _, m := range sqlString.FindAllStringSubmatch(source, -1) {
			if wholeName.MatchString(m[1]) && r.tables[r.table(m[1])] != nil {
				block.named = true
				break
			}
		}
	}
	return block
}

// unknownName stands for a value that only the running database knows.
const unknownName = "waypost_unknown"

// execute follows EXECUTE in a DO block. It runs every statement that the block
// spells out. The rest matters only when it changes row level security.
func (r *migrationReplay) execute(expression string, offset int) {
	if m := literalSQL.FindStringSubmatch(expression); m != nil {
		r.replayText(strings.ReplaceAll(m[1], "''", "'")+m[2]+m[3], offset)
		return
	}
	pieces, variable := assembleSQL(expression)
	if values, ok := r.block.values[variable]; ok {
		for _, value := range values {
			r.replayText(strings.Join(pieces, value), offset)
		}
		return
	}
	source := strings.Join(pieces, unknownName)
	if target := alterTable.FindStringSubmatch(source); target != nil && !strings.Contains(target[1], unknownName) {
		r.replayText(source, offset)
		return
	}
	if change := switchRLS.FindStringSubmatch(expression); change != nil {
		status := exposed
		if strings.EqualFold(change[1], "enable") {
			status = protected
		}
		r.sweep(status, r.block.catalog && !r.block.named, offset)
	}
}

func (r *migrationReplay) replayText(source string, offset int) {
	for _, st := range sqlStatements(source) {
		r.run(st, offset, false)
	}
}

// assembleSQL joins the literal parts of format() or a || expression. The text
// is split where the one variable goes. A second variable leaves its marker.
func assembleSQL(expression string) (pieces []string, variable string) {
	var text strings.Builder
	insert := func(value string) {
		m := quotedValue.FindStringSubmatch(value)
		switch {
		case m == nil:
			text.WriteString(unknownName)
		case m[2] == "":
			text.WriteString(strings.ReplaceAll(m[1], "''", "'"))
		case variable == "" || variable == strings.ToLower(m[2]):
			variable = strings.ToLower(m[2])
			pieces = append(pieces, text.String())
			text.Reset()
		default:
			text.WriteString(unknownName)
		}
	}
	if m := formatSQL.FindStringSubmatch(expression); m != nil {
		args := splitSQL(m[1], ",")
		template := quotedValue.FindStringSubmatch(args[0])
		if template == nil || template[2] != "" {
			return []string{unknownName}, ""
		}
		source, last, next := strings.ReplaceAll(template[1], "''", "'"), 0, 1
		for _, spec := range formatArgument.FindAllStringSubmatchIndex(source, -1) {
			text.WriteString(source[last:spec[0]])
			last = spec[1]
			if source[spec[4]] == '%' {
				text.WriteByte('%')
				continue
			}
			index := next
			if spec[2] >= 0 {
				index, _ = strconv.Atoi(source[spec[2]:spec[3]])
			}
			next = index + 1
			if index > 0 && index < len(args) {
				insert(args[index])
			} else {
				text.WriteString(unknownName)
			}
		}
		text.WriteString(source[last:])
	} else {
		for _, part := range splitSQL(expression, "||") {
			insert(part)
		}
	}
	return append(pieces, text.String()), variable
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
