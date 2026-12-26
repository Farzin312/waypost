package guard

import (
	"bytes"
	"regexp"
	"slices"
	"strings"
)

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
	looped  int // Loop values read so far.
}

// maxLooped bounds the loop values read in a file, where many statements can
// each repeat a long list. Leaving names out can lose a warning. It never adds one.
const maxLooped = 200_000

// sqlBlock is what a DO block says about its dynamic SQL.
type sqlBlock struct {
	values            map[string][]string // The literal array that each loop variable walks.
	whole             bool                // It walks every public table in the catalog.
	enables, disables bool                // A variable holds such SQL.
}

func (db *databaseState) replay(rel string, raw []byte) {
	r := migrationReplay{databaseState: db, rel: rel, raw: raw, path: []string{"public"}, line: 1, allowed: make(map[int]bool)}
	for _, st := range lastingStatements(sqlStatements(string(raw))) {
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
// so its keywords count anywhere. Elsewhere they start the statement. A
// condition in a block counts as true: most ask whether the table exists.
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
