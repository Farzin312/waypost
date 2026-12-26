package guard

import (
	"cmp"
	"strings"
)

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
		values := r.block.values[strings.ToLower(word)]
		if r.looped += len(values); r.looped > maxLooped {
			break
		}
		names = append(names, values...)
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
