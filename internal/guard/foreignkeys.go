package guard

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/repoview"
)

var (
	columnName     = regexp.MustCompile(`(?i)^\s*(?:add\s+(?:column\s+)?(?:if\s+not\s+exists\s+)?)?` + sqlName + `\s`)
	foreignKey     = regexp.MustCompile(`(?i)\bforeign\s+key\s*\(\s*` + sqlName)
	keyConstraint  = regexp.MustCompile(`(?i)\b(?:primary\s+key|unique(?:\s+nulls\s+(?:not\s+)?distinct)?)\s*\(\s*` + sqlName)
	inlineKey      = regexp.MustCompile(`(?i)\b(?:primary\s+key|unique)\b`)
	references     = regexp.MustCompile(`(?i)\breferences\b`)
	tableItem      = regexp.MustCompile(`(?i)^\s*(?:add\s+)?(?:constraint|foreign|primary|unique|check|exclude|like)\b`)
	createIndex    = regexp.MustCompile(`(?is)^create\s+(?:unique\s+)?index\b.*?\bon\s+(?:only\s+)?` + sqlName + `\s*(?:using\s+\w+\s*)?\(\s*` + sqlName)
	dropColumn     = regexp.MustCompile(`(?i)^\s*drop\s+column\s+(?:if\s+exists\s+)?` + sqlName)
	otherSQLEngine = regexp.MustCompile("(?i)`|\\bengine\\s*=")
)

type keyedTable struct {
	foreign map[string]keySite
	indexed map[string]bool
}

type keySite struct {
	path string
	line int
}

// scanForeignKeys reports foreign keys without an index. PostgreSQL and SQLite
// do not create one, so a delete or join on the parent reads the whole table.
// MySQL creates it, so a directory in that dialect is left out.
func (s *scanner) scanForeignKeys(view *repoview.View, migration func(string) bool) {
	databases := make(map[string]map[string]*keyedTable)
	other := make(map[string]bool)
	for _, rel := range view.Paths() {
		dir := path.Dir(rel)
		if path.Ext(rel) != ".sql" || !view.Files[rel].Regular() || !migration(rel) {
			continue
		}
		if path.Base(rel) == "migration.sql" {
			dir = path.Dir(dir) // Prisma gives each migration a directory.
		}
		if other[dir] {
			continue
		}
		raw, err := view.Read(rel, maxFileBytes)
		if err != nil {
			continue // The file scan reports it.
		}
		statements := lastingStatements(sqlStatements(string(raw)))
		if slices.ContainsFunc(statements, func(st sqlStatement) bool { return otherSQLEngine.MatchString(st.code) }) {
			other[dir] = true
			delete(databases, dir)
			continue
		}
		if databases[dir] == nil {
			databases[dir] = make(map[string]*keyedTable)
		}
		line, counted := 1, 0
		for _, st := range statements {
			line += strings.Count(string(raw[counted:st.offset]), "\n")
			counted = st.offset
			applyKeys(databases[dir], st.code, keySite{rel, line})
		}
	}
	for dir, tables := range databases {
		var missing []string
		var first keySite
		for name, table := range tables {
			for column, site := range table.foreign {
				if table.indexed[column] {
					continue
				}
				missing = append(missing, name+"."+column)
				if first.path == "" || site.path < first.path || site.path == first.path && site.line < first.line {
					first = site
				}
			}
		}
		if len(missing) == 0 {
			continue
		}
		slices.Sort(missing)
		shown := strings.Join(missing[:min(6, len(missing))], ", ")
		s.add(UnindexedForeignKey, first.path, first.line, dir, fmt.Sprintf("%d foreign key(s) have no index (%s); index the ones on tables that grow", len(missing), shown))
	}
}

func applyKeys(tables map[string]*keyedTable, code string, site keySite) {
	starts := func(re *regexp.Regexp) []int {
		if m := re.FindStringSubmatchIndex(code); m != nil && m[0] == 0 {
			return m
		}
		return nil
	}
	if m := starts(createTable); m != nil {
		name := parseName(code[m[2]:m[3]]).name
		if tables[name] != nil {
			return
		}
		table := &keyedTable{make(map[string]keySite), make(map[string]bool)}
		tables[name] = table
		if body := strings.TrimSpace(code[m[3]:]); strings.HasPrefix(body, "(") {
			for _, item := range splitSQL(body[1:], ",") {
				table.add(item, site)
			}
		}
	} else if m := starts(createIndex); m != nil {
		if table := tables[parseName(code[m[2]:m[3]]).name]; table != nil {
			table.indexed[parseName(code[m[4]:m[5]]).name] = true
		}
	} else if m := starts(alterTable); m != nil {
		name := parseName(code[m[2]:m[3]]).name
		table := tables[name]
		if table == nil {
			return
		}
		for _, action := range splitSQL(code[m[4]:m[5]], ",") {
			if to := renameTable.FindStringSubmatch(action); to != nil {
				delete(tables, name)
				tables[parseName(to[1]).name] = table
			} else if column := dropColumn.FindStringSubmatch(action); column != nil {
				delete(table.foreign, parseName(column[1]).name)
			} else if len(action) > 3 && strings.EqualFold(strings.TrimSpace(action)[:3], "add") {
				table.add(action, site)
			}
		}
	} else if m := starts(dropObjects); m != nil && strings.EqualFold(code[m[2]:m[3]], "table") {
		for _, name := range strings.Split(code[m[4]:m[5]], ",") {
			delete(tables, parseName(name).name)
		}
	}
}

// add reads one column or constraint. The first column of a key decides.
func (t *keyedTable) add(item string, site keySite) {
	if m := foreignKey.FindStringSubmatch(item); m != nil {
		t.foreign[parseName(m[1]).name] = site
		return
	}
	if m := keyConstraint.FindStringSubmatch(item); m != nil {
		t.indexed[parseName(m[1]).name] = true
		return
	}
	m := columnName.FindStringSubmatch(item)
	if m == nil || tableItem.MatchString(item) {
		return
	}
	column := parseName(m[1]).name
	if references.MatchString(item) {
		t.foreign[column] = site
	}
	if inlineKey.MatchString(item) {
		t.indexed[column] = true
	}
}
