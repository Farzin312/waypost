package guard

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/repoview"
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
