package guard

import (
	"bytes"
	"cmp"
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
	createSchema   = regexp.MustCompile(`(?i)\bcreate\s+schema\s+(?:if\s+not\s+exists\s+)?` + sqlName)
	searchPath     = regexp.MustCompile(`(?is)^(?:set\s+(?:session\s+|(local)\s+)?search_path\s*(?:=|\bto\b)(.*)|select\s+(?:pg_catalog\s*\.\s*)?set_config\s*\(\s*'search_path'\s*,\s*'([^']*)'\s*,\s*(true)?.*)$`)
	endTransaction = regexp.MustCompile(`(?i)^(?:(?:commit|end|abort)\b|rollback(?:\s+(?:work|transaction))?\s*(?:and\b|$))`)
	startSavepoint = regexp.MustCompile(`(?i)^(?:begin\b|start\s+transaction\b|savepoint\s+` + sqlName + `)`)
	rollbackTo     = regexp.MustCompile(`(?i)^rollback\s+(?:(?:work|transaction)\s+)?to\s+(?:savepoint\s+)?` + sqlName)
	resetPath      = regexp.MustCompile(`(?i)^(?:reset\s+(?:search_path|all)|discard\s+all)\b`)
	executeSQL     = regexp.MustCompile(`(?i)\bexecute\b(\s+(?:function|procedure|on)\b)?`)
	literalSQL     = regexp.MustCompile(`(?s)^'((?:''|[^'])*)'$`)
	dollarTag      = regexp.MustCompile(`^\$\w*\$`)
	sqlString      = regexp.MustCompile(`'((?:''|[^'])*)'`)
	arrayLoop      = regexp.MustCompile(`(?is)\b(?:foreach\s+([a-z_]\w*)\s+in\s+array|for\s+([a-z_]\w*)\s+in\s+select\s+unnest\s*\()\s*\(?\s*array\s*\[([^\]]*)\]`)
	wholeName      = regexp.MustCompile(`(?i)^` + sqlName + `$`)
	sqlCall        = regexp.MustCompile(`(?i)` + sqlName + `\s*\(`)
	assembledName  = regexp.MustCompile(`(?i)\b(?:create\s+(?:unlogged\s+)?|alter\s+)table\s+(?:if\s+(?:not\s+)?exists\s+)?(?:only\s+)?(` + sqlPart + `)\s*\.\s*"?(?:%|$)`)
	assembledTable = regexp.MustCompile(`(?i)\bcreate\s+(?:unlogged\s+)?table\b`)
	leavesPublic   = regexp.MustCompile(`(?i)\bdrop\s+(?:table|schema)\b|\brename\s+to\b|\bset\s+schema\b`)
	sqlWord        = regexp.MustCompile(`[A-Za-z_]\w*`)
	sqlFilter      = regexp.MustCompile(`(?i)\bwhere\b`)
	sqlPattern     = regexp.MustCompile(`(?i)\b(?:like|ilike|similar)\b|~`)
	tableCatalog   = regexp.MustCompile(`(?i)\b(?:pg_tables|pg_class|information_schema\s*\.\s*tables|pg_stat_user_tables)\b`)
	ddlStart       = regexp.MustCompile(`(?i)^(?:create|alter|drop|set|reset|discard|select|with|call|do|begin|start|savepoint|commit|rollback|end|abort)\b`)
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
	step    int // When the status was set.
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
	tables    map[string]map[string]*tableState // By schema.
	schemas   map[string]bool                   // Created here. Others may exist too.
	functions map[tableName]functionKind
	triggers  map[string]*eventTrigger
	// step counts the changes. The others hold the last step at which dynamic SQL
	// enabled every public table, or may have enabled or disabled any table.
	step       int
	enableAll  int
	mayEnable  int
	mayDisable int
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
			projects[dir] = &databaseState{tables: make(map[string]map[string]*tableState), schemas: map[string]bool{"public": true},
				functions: make(map[tableName]functionKind), triggers: make(map[string]*eventTrigger)}
		}
		projects[dir].replay(rel, raw)
	}
	for _, db := range projects {
		var unknown []string
		for name, state := range db.tables["public"] {
			if state.allowed {
				continue
			}
			switch db.settle(state, true) {
			case exposed:
				s.add(MissingRLS, state.path, state.line, name, "table "+name+" is in the public schema without row level security; enable it in a new migration")
			case unclear:
				unknown = append(unknown, name)
			}
		}
		if len(unknown) > 0 {
			slices.Sort(unknown)
			shown := strings.Join(unknown[:min(5, len(unknown))], ", ")
			s.add(UnclearRLS, db.unclearPath, db.unclearLine, "", fmt.Sprintf("dynamic SQL hides whether %d public table(s) have row level security (%s); check them in the database or enable each one by name", len(unknown), shown))
		}
	}
}

// settle applies what dynamic SQL did since the status of the table was set.
func (db *databaseState) settle(table *tableState, public bool) rlsStatus {
	status, step := table.status, table.step
	if db.enableAll > step {
		if !public && status == exposed {
			return unclear // The loop may cover other schemas too.
		}
		status, step = protected, db.enableAll
	}
	if status == exposed && db.mayEnable > step || status == protected && db.mayDisable > step {
		return unclear
	}
	return status
}

func (db *databaseState) lookup(table tableName) *tableState {
	return db.tables[table.schema][table.name]
}

func (db *databaseState) put(table tableName, state *tableState) {
	if db.tables[table.schema] == nil {
		db.tables[table.schema] = make(map[string]*tableState)
	}
	db.tables[table.schema][table.name] = state
}

// migrationReplay applies one migration file. Supabase resets the session
// settings between files.
type migrationReplay struct {
	*databaseState
	rel     string
	raw     []byte
	path    []string               // The search path.
	session []string               // The path that a transaction restores.
	saved   map[string]searchPaths // By savepoint. The transaction itself has no name.
	block   sqlBlock               // The DO block around the current statement.
	line    int
	counted int
	allowed map[int]bool
}

type searchPaths struct{ path, session []string }

// sqlBlock is what a DO block says about its dynamic SQL.
type sqlBlock struct {
	values            map[string][]string // The literal array that each loop variable walks.
	whole             bool                // It walks every public table in the catalog.
	enables, disables bool                // A variable holds such SQL.
}

func (db *databaseState) replay(rel string, raw []byte) {
	r := migrationReplay{databaseState: db, rel: rel, raw: raw, path: []string{"public"}, saved: make(map[string]searchPaths), line: 1, allowed: make(map[int]bool)}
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

// find looks for an existing object the way the search path does.
func (r *migrationReplay) find(name string, exists func(tableName) bool) tableName {
	object := parseName(name)
	if object.schema != "" {
		return object
	}
	for _, schema := range r.path {
		if object.schema = schema; exists(object) {
			return object
		}
	}
	return r.create(name)
}

func (r *migrationReplay) table(name string) tableName {
	return r.find(name, func(table tableName) bool { return r.lookup(table) != nil })
}

func (r *migrationReplay) function(name string) tableName {
	return r.find(name, func(function tableName) bool { _, ok := r.functions[function]; return ok })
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
	r.step++
	table.status, table.step = status, r.step
	if status == exposed {
		table.path, table.line = r.rel, r.at(offset)
		table.allowed = table.allowed || r.exempt(offset)
	}
}

// maySet records that dynamic SQL may have given any table a status.
func (r *migrationReplay) maySet(status rlsStatus, offset int) {
	r.step++
	if status == protected {
		r.mayEnable = r.step
	} else {
		r.mayDisable = r.step
	}
	r.doubt(offset)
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
		kind := otherFunction
		enables, disables := switches(st.text)
		if forNewTables.MatchString(st.code) {
			if enables && !disables {
				kind = enablesOnCreate
			}
		} else if enables || disables {
			kind = changesOnCall
		}
		r.functions[r.create(m[1])] = kind
	} else if m := find(createTrigger); m != nil {
		r.triggers[parseName(m[1]).name] = &eventTrigger{function: r.function(m[2]), enabled: true}
	} else if m := find(alterTrigger); m != nil {
		if trigger := r.triggers[parseName(m[1]).name]; trigger != nil {
			trigger.enabled = strings.EqualFold(m[2], "enable")
		}
	} else if m := find(createTable); m != nil {
		if table := r.create(m[1]); r.lookup(table) == nil { // IF NOT EXISTS keeps the table that is there.
			state := &tableState{}
			r.put(table, state)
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
	} else if m := startSavepoint.FindStringSubmatch(st.code); !block && m != nil {
		r.saved[strings.ToLower(m[1])] = searchPaths{r.path, r.session}
	} else if m := rollbackTo.FindStringSubmatch(st.code); !block && m != nil {
		if saved, ok := r.saved[strings.ToLower(m[1])]; ok {
			r.path, r.session = saved.path, saved.session
		}
	} else if !block && endTransaction.MatchString(st.code) {
		if before, ok := r.saved[""]; ok && !strings.EqualFold(st.code[:3], "com") && !strings.EqualFold(st.code[:3], "end") {
			r.path = before.path
		} else if r.session != nil {
			r.path = r.session
		}
		r.session = nil
		clear(r.saved)
	} else if resetPath.MatchString(st.code) {
		r.path, r.session = []string{"public"}, nil
	} else if !block && len(st.bodies) > 0 && strings.EqualFold(st.code[:2], "do") {
		for _, body := range st.bodies {
			source := st.text[body[0]:body[1]]
			r.block = r.readBlock(source)
			for _, inner := range sqlStatements(source) {
				for _, loop := range arrayLoop.FindAllStringSubmatch(inner.text, -1) {
					var values []string
					for _, value := range sqlString.FindAllStringSubmatch(loop[3], -1) {
						values = append(values, value[1])
					}
					r.block.values[strings.ToLower(loop[1]+loop[2])] = values
				}
				r.run(inner, offset+body[0]+inner.offset, true)
			}
		}
	} else if block || callStart.MatchString(st.code) {
		for _, call := range sqlCall.FindAllStringSubmatch(st.code, -1) {
			if r.functions[r.function(call[1])] == changesOnCall {
				r.maySet(protected, offset)
				r.maySet(exposed, offset)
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
		r.set(r.lookup(table), status, offset)
	}
	target := table
	if to := renameTable.FindStringSubmatch(actions); to != nil {
		target.name = parseName(to[1]).name
	} else if to := moveTable.FindStringSubmatch(actions); to != nil {
		target.schema = parseName(to[1]).name
	}
	if state := r.lookup(table); state != nil && target != table {
		// What ran on every public table did not reach one that arrives later.
		r.step++
		state.status, state.step = r.settle(state, table.schema == "public"), r.step
		if state.status == unclear {
			r.doubt(offset)
		}
		delete(r.tables[table.schema], table.name)
		r.put(target, state)
	}
}

func (r *migrationReplay) drop(kind string, names []string) {
	for _, name := range names {
		switch kind {
		case "table":
			table := r.table(name)
			delete(r.tables[table.schema], table.name)
		case "schema":
			delete(r.tables, parseName(name).name)
			delete(r.schemas, parseName(name).name)
		case "event trigger":
			delete(r.triggers, parseName(name).name)
		default:
			delete(r.functions, r.function(name))
		}
	}
}

// switches tells which changes of row level security the source spells out.
func switches(source string) (enables, disables bool) {
	for _, change := range switchRLS.FindAllStringSubmatch(source, -1) {
		if strings.EqualFold(change[1], "enable") {
			enables = true
		} else {
			disables = true
		}
	}
	return enables, disables
}

func (r *migrationReplay) readBlock(source string) sqlBlock {
	block := sqlBlock{values: make(map[string][]string)}
	for _, st := range sqlStatements(source) {
		if !executeSQL.MatchString(st.code) && !switchRLS.MatchString(st.code) {
			enables, disables := switches(st.text)
			block.enables, block.disables = block.enables || enables, block.disables || disables
		}
	}
	if !tableCatalog.MatchString(source) || sqlPattern.MatchString(source) {
		return block
	}
	block.whole = !sqlFilter.MatchString(source)
	for _, m := range sqlString.FindAllStringSubmatch(source, -1) {
		if m[1] == "public" {
			block.whole = true
		} else if wholeName.MatchString(m[1]) && r.lookup(r.table(m[1])) != nil {
			block.whole = false // The block may treat this table differently.
			break
		}
	}
	return block
}

// execute follows EXECUTE in a DO block. A plain string runs as it is. Of SQL
// that is put together, only the tables it names and protects count. Whatever
// else it may change becomes unclear, so a guess never blocks.
func (r *migrationReplay) execute(expression string, offset int) {
	expression = strings.TrimSpace(expression)
	if m := literalSQL.FindStringSubmatch(expression); m != nil {
		r.replayText(strings.ReplaceAll(m[1], "''", "'"), offset)
		return
	}
	if tag := dollarTag.FindString(expression); tag != "" {
		if body, rest, _ := strings.Cut(expression[len(tag):], tag); rest == "" {
			r.replayText(body, offset)
			return
		}
	}
	enables, disables := switches(expression)
	if !enables && !disables {
		enables, disables = r.block.enables, r.block.disables
	}
	if disables {
		r.maySet(exposed, offset)
	}
	if enables && !disables && r.block.whole {
		r.step++
		r.enableAll = r.step
	} else if enables {
		r.maySet(protected, offset)
		if !disables {
			for _, table := range r.namedTables(expression) {
				r.set(table, protected, offset)
			}
		}
	}
	if assembledTable.MatchString(expression) {
		r.createNamed(expression, offset)
	}
	if leavesPublic.MatchString(expression) {
		r.maySet(protected, offset)
	}
}

// assembledNames lists the names in the strings and loop variables of an
// expression, and the schema when it states one. The first names, as many as
// stated, are strings.
func (r *migrationReplay) assembledNames(expression string) (names []string, stated int, schema string) {
	for _, m := range sqlString.FindAllStringSubmatch(expression, -1) {
		if prefix := assembledName.FindStringSubmatch(m[1]); prefix != nil {
			schema = parseName(prefix[1]).name
		} else if target := alterTable.FindStringSubmatch(m[1]); target != nil {
			names = append(names, target[1])
		} else if name := strings.ToLower(m[1]); r.schemas[name] {
			schema = name
		} else if wholeName.MatchString(m[1]) {
			names = append(names, m[1])
		}
	}
	stated = len(names)
	for _, word := range sqlWord.FindAllString(sqlString.ReplaceAllString(expression, "''"), -1) {
		names = append(names, r.block.values[strings.ToLower(word)]...)
	}
	return names, stated, schema
}

// createNamed adds the tables that assembled SQL creates. Nobody can say what
// else that SQL does, so they start as unclear.
func (r *migrationReplay) createNamed(expression string, offset int) {
	names, _, schema := r.assembledNames(expression)
	for _, name := range names {
		if !wholeName.MatchString(name) {
			continue
		}
		target := r.create(name)
		if parseName(name).schema == "" && schema != "" {
			target.schema = schema
		}
		if r.lookup(target) == nil {
			state := &tableState{path: r.rel, line: r.at(offset), allowed: r.exempt(offset)}
			r.put(target, state)
			if r.coversNewTables() {
				r.set(state, protected, offset)
			} else {
				r.set(state, unclear, offset)
				r.doubt(offset)
			}
		}
	}
}

// namedTables finds the existing tables that an expression names. It gives up on
// a string that may be a schema from elsewhere.
func (r *migrationReplay) namedTables(expression string) (tables []*tableState) {
	names, stated, schema := r.assembledNames(expression)
	for i, name := range names {
		if !wholeName.MatchString(name) {
			continue
		}
		found := len(tables)
		// format() keeps the case of a name that it quotes.
		for _, spelling := range []string{name, `"` + name + `"`} {
			target := parseName(spelling)
			if target.schema = cmp.Or(target.schema, schema); target.schema == "" {
				target = r.table(spelling)
			}
			if table := r.lookup(target); table != nil {
				tables = append(tables, table)
			}
		}
		if i < stated && len(tables) == found {
			return nil
		}
	}
	return tables
}

func (r *migrationReplay) replayText(source string, offset int) {
	for _, st := range sqlStatements(source) {
		r.run(st, offset, false)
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
