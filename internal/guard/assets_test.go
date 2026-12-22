package guard

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/repoview"
)

func found(report Report, codes ...string) []string {
	var out []string
	for _, f := range report.Findings {
		if slices.Contains(codes, f.Code) {
			out = append(out, f.Code+" "+f.Path)
		}
	}
	slices.Sort(out)
	return out
}

func TestAssetsReportEngineOutputAndLargeBinaries(t *testing.T) {
	views := mediaViews(t, map[string]string{
		".gitattributes":                           "*.uasset filter=lfs diff=lfs merge=lfs -text\n",
		"game/Game.uproject":                       "{}",
		"game/Intermediate/Build/a.txt":            "x",
		"game/Saved/Logs/a.txt":                    "x",
		"game/Source/Saved/kept.cpp":               "int a;",
		"game/Plugins/Rain/Intermediate/a.txt":     "x",
		"game/Plugins/Rain/Source/Saved/kept.cpp":  "int a;",
		"game/Plugins/Kit/Wind/Saved/a.txt":        "x",
		"unity/Assets/Art/Sky.png":                 "\x89PNG\x00",
		"unity/Assets/Art/Sky.png.meta":            "guid: 2",
		"unity/ProjectSettings/ProjectVersion.txt": "m_EditorVersion: 6000.0.1f1",
		"unity/Library/cache.txt":                  "x",
		"unity/Assets/Hero.cs":                     "class Hero {}",
		"unity/Assets/Door.cs":                     "class Door {}",
		"unity/Assets/Door.cs.meta":                "guid: 1",
		"unity/Assets/Samples~/Skip.cs":            "class Skip {}",
		"unity/Assets/Sprites/Empty.meta":          "guid: 3",
		"godot/project.godot":                      "",
		"godot/.godot/cache.txt":                   "x",
		"web/Library/notes.txt":                    "not an engine",
		"art/raw.png":                              "\x89PNG\x00",
		"art/hero.uasset":                          "\xc1\x83\x2a\x9e\x00",
		"art/small.png":                            "\x89PNG\x00",
	})
	repo := views["untracked"].Repo
	for _, rel := range []string{"art/raw.png", "art/hero.uasset"} {
		if err := os.Truncate(filepath.Join(repo, rel), largeBinaryBytes+1); err != nil {
			t.Fatal(err)
		}
	}
	view, err := repoview.Working(repo)
	if err != nil {
		t.Fatal(err)
	}
	report := Analyze(view, &config.GuardPolicyConfig{Mode: "enforce"}, nil)
	want := []string{
		"generated_tracked game/Intermediate", "generated_tracked game/Plugins/Kit/Wind/Saved",
		"generated_tracked game/Plugins/Rain/Intermediate", "generated_tracked game/Saved", "generated_tracked godot/.godot",
		"generated_tracked unity/Library", "large_binary art/raw.png", "missing_meta unity/Assets/Art", "missing_meta unity/Assets/Hero.cs", "missing_meta unity/Assets/Sprites",
	}
	if got := found(report, LargeBinary, GeneratedTracked, MissingMeta); !slices.Equal(got, want) {
		t.Errorf("assets = %q, want %q", got, want)
	}
	if report.Blocking != 0 {
		t.Errorf("asset findings are advisory: %+v", report)
	}
	off := Analyze(view, &config.GuardPolicyConfig{Assets: config.BoolPtr(false)}, nil)
	if got := found(off, LargeBinary, GeneratedTracked, MissingMeta); len(got) != 0 {
		t.Errorf("assets disabled: %q", got)
	}
	// Local engine output is normal. Only the index matters.
	if got := found(Analyze(views["untracked"], &config.GuardPolicyConfig{}, nil), GeneratedTracked); len(got) != 0 {
		t.Errorf("untracked output: %q", got)
	}
}

func TestRLSFollowsStatementsAcrossMigrations(t *testing.T) {
	const enable = "alter table only public.%s enable row level security;\n"
	files := map[string]string{
		"supabase/migrations/001.sql": "create table notes (id int);\nCREATE TABLE IF NOT EXISTS \"public\".\"Tags\" (id int);\n" +
			"create table private.audit (id int);\n-- create table ghost (id int);\ncreate table later (id int);\ncreate table gone (id int);\n" +
			"create table lookup (id int); -- waypost-security:allow\n",
		"supabase/migrations/002.sql": strings.ReplaceAll(enable, "%s", "later") + "drop table gone;\ncreate table fresh (id int);\n" + strings.ReplaceAll(enable, "%s", "fresh"),
		"db/migrations/001.sql":       "create table server_only (id int);\n",
	}
	policy := &config.GuardPolicyConfig{Mode: "enforce"}
	report := Analyze(fixture(t, files), policy, nil)
	lines := map[int]bool{}
	for _, f := range report.Findings {
		if f.Code == MissingRLS {
			lines[f.Line] = true
		}
	}
	if got := slices.Sorted(maps.Keys(lines)); !slices.Equal(got, []int{1, 2}) || report.Blocking < 2 {
		t.Fatalf("lines %v, report %+v", got, report)
	}
	policy.Database = &config.DatabaseGuardConfig{RequireRLS: config.BoolPtr(false)}
	if got := found(Analyze(fixture(t, files), policy, nil), MissingRLS); len(got) != 0 {
		t.Fatalf("require_rls false: %q", got)
	}
	policy.Database = nil
}

// TestRLSReplaysMigrations names each public table that stays exposed.
func TestRLSReplaysMigrations(t *testing.T) {
	const create, enable = "create table notes (id int);\n", "alter table notes enable row level security;\n"
	const loop = "do $$ begin for t in select tablename from pg_tables loop\n" +
		"execute format('alter table public.%I enable row level security', t); end loop; end $$;\n"
	const trigger = "create function auto_rls() returns event_trigger language plpgsql as $$ begin\n" +
		"execute format('alter table %s enable row level security', cmd.object_identity); end $$;\n" +
		"create event trigger auto_rls on ddl_command_end execute function auto_rls();\n"
	for _, test := range []struct {
		name, sql, want string
	}{
		{"loop covers earlier tables", create + loop, ""},
		{"loop does not cover later tables", loop + create, "notes"},
		{"enable text in a string", create + "select 'enable row level security';\n", "notes"},
		{"enable text in a comment", create + "-- " + enable, "notes"},
		{"comment marks in a string", create + "select '--'; " + enable, ""},
		{"force alone", create + "alter table notes force row level security;\n", "notes"},
		{"enable with other actions", create + "alter table only public.notes add column a int, enable row level security, force row level security;\n", ""},
		{"disabled later", create + enable + "alter table notes disable row level security;\n", "notes"},
		{"allowed exception", create + enable + "alter table notes disable row level security; -- waypost-security:allow\n", ""},
		{"renamed before enable", "create table old (id int);\nalter table old rename to notes;\n" + enable, ""},
		{"renamed after create", "create table old (id int);\nalter table old rename to notes;\n", "notes"},
		{"repeated create", create + enable + "create table if not exists notes (id int);\n", ""},
		{"dropped in a list", create + "create table tags (id int);\ndrop table if exists public.tags, notes cascade;\n", ""},
		{"created again after drop", create + enable + "drop table notes;\n" + create, "notes"},
		{"moved out of public", create + "alter table notes set schema private;\n", ""},
		{"moved into public", "create table private.notes (id int);\nalter table private.notes set schema public;\n", "notes"},
		{"executed by name", create + "create table tags (id int);\ndo $$ begin execute 'alter table tags enable row level security'; end $$;\n", "notes"},
		{"event trigger covers later tables", trigger + create, ""},
		{"event trigger does not cover earlier tables", create + trigger, "notes"},
		{"dropped event trigger", trigger + "drop event trigger auto_rls;\n" + create, "notes"},
		{"another trigger dropped", trigger + "drop event trigger if exists obsolete;\n" + create, ""},
		{"disabled event trigger", trigger + "alter event trigger auto_rls disable;\n" + create, "notes"},
		{"enabled event trigger", trigger + "alter event trigger auto_rls disable;\nalter event trigger auto_rls enable always;\n" + create, ""},
		{"replaced trigger function", trigger + "create or replace function auto_rls() returns event_trigger language plpgsql as $$ begin end $$;\n" + create, "notes"},
		{"create in a quoted value", "select $$create table ghost (id int);$$;\n", ""},
		{"enable in a quoted value", create + "select $q$alter table notes enable row level security;$q$;\n", "notes"},
		{"function that nobody calls", create + "create function protect() returns void language sql as $$ alter table notes enable row level security; $$;\n", "notes"},
		{"executed disable", create + enable + "do $$ begin execute 'alter table notes disable row level security'; end $$;\n", "notes"},
		{"loop over names", create + "create table tags (id int);\ndo $$ begin foreach t in array array['notes', 'public.tags'] loop\nexecute format('alter table %s enable row level security', t); end loop; end $$;\n", ""},
		{"static statement in a block", "do $$ begin if true then create table notes (id int); end if; alter table notes enable row level security; end $$;\n", ""},
		{"search path names another schema", "create schema internal;\nset search_path to internal;\n" + create, ""},
		{"search path is reset", "set search_path = internal, public;\nreset search_path;\n" + create, "notes"},
		{"search path finds the table", create + "set search_path = 'internal', public;\n" + enable, ""},
		{"function setting is not the search path", "create function f() returns int language sql set search_path = '' as $$ select 1 $$;\n" + create, "notes"},
		{"schema dropped", create + "drop schema public cascade;\n", ""},
		{"local search path ends with the transaction", "create schema hidden;\nbegin;\nset local search_path = hidden;\ncommit;\n" + create, "notes"},
		{"local search path in the transaction", "create schema hidden;\nbegin;\nselect set_config('search_path', 'hidden', true);\n" + create + "commit;\n", ""},
		{"assembled by joining", create + "do $$ begin execute 'alter table ' || quote_ident('notes') || ' enable row level security'; end $$;\n", ""},
		{"numbered arguments", create + "do $$ begin execute format('alter table %2$I.%1$I enable row level security', 'notes', 'public'); end $$;\n", ""},
		{"variable outside the table name", create + "do $$ begin execute format('alter table notes enable row level security, add column %I int', c); end $$;\n", ""},
		{"helper found later in the path", "create schema utils;\ncreate function utils.protect() returns int language sql as $$ select 1 $$;\n" + create + "set search_path = public, utils;\nselect protect();\n", "notes"},
		{"rollback to a savepoint", "create schema hidden;\nbegin;\nset local search_path = hidden;\nsavepoint a;\nrollback to savepoint a;\n" + create + "rollback;\n", ""},
		{"local path ends with a rollback", "create schema hidden;\nbegin;\nset local search_path = hidden;\nrollback;\n" + create, "notes"},
		{"loop variable used twice", create + "create table tags (id int);\ndo $$ begin foreach t in array array['notes'] loop execute format('alter table %I enable row level security', t); end loop;\n" +
			"foreach t in array array['tags'] loop execute format('alter table %I enable row level security', t); end loop; end $$;\n", ""},
		{"local path set after a savepoint", "create schema staging;\nset search_path = staging, public;\nbegin;\nsavepoint a;\nset local search_path = public;\nrollback to a;\n" + create + "commit;\n", ""},
		{"local path undone by a savepoint", "create schema staging;\nbegin;\nsavepoint a;\nset local search_path = staging;\nrollback to savepoint a;\n" + create + "commit;\n", "notes"},
		{"enable that rolls back", create + "begin;\n" + enable + "rollback;\n", "notes"},
		{"enable undone by a savepoint", "begin;\n" + create + "savepoint a;\n" + enable + "rollback to a;\ncommit;\n", "notes"},
		{"enable before the savepoint", "begin;\n" + create + enable + "savepoint a;\ndrop table notes;\nrollback work to savepoint a;\ncommit;\n", ""},
		{"create that rolls back", "begin;\n" + create + "begin;\nabort;\n", ""},
		{"drop that rolls back", create + "start transaction;\ndrop table notes;\nrollback;\n", "notes"},
		{"disable that rolls back", create + enable + "begin;\nalter table notes disable row level security;\nrollback transaction;\n", ""},
		{"second transaction commits", "begin;\n" + create + "rollback;\nbegin;\n" + create + "end;\n", "notes"},
		{"rollback outside a transaction", create + "rollback;\n", "notes"},
		{"path set in a transaction that rolls back", "create schema staging;\nbegin;\nset search_path = staging;\nrollback;\n" + create, "notes"},
		{"same name in the assembled schema", "create schema archive;\ncreate table archive.notes (id int);\n" + create + enable + "do $$ begin foreach t in array array['notes'] loop execute format('alter table archive.%I enable row level security', t); end loop; end $$;\n", ""},
		{"quoted mixed case", "create table \"Notes\" (id int);\ndo $$ begin execute format('alter table %I enable row level security', 'Notes'); end $$;\n", ""},
		{"tagged body", create + "do $$ begin execute $sql$alter table notes enable row level security$sql$; end $$;\n", ""},
		{"text in a variable", create + "do $$ begin for t in select tablename from pg_tables where schemaname = 'public' loop stmt := format('alter table %I enable row level security', t); execute stmt; end loop; end $$;\n", ""},
		{"loop over unnest", create + "do $$ begin for t in select unnest(array['notes']) loop execute format('alter table public.%I enable row level security', t); end loop; end $$;\n", ""},
		{"trigger function in another schema", trigger + "create schema hidden;\ncreate function hidden.auto_rls() returns int language sql as $$ select 1 $$;\n" + create, ""},
		{"trigger function that disables", strings.ReplaceAll(trigger, "enable row", "disable row") + create, "notes"},
		{"exception on the line before", "create table legacy (id int); -- waypost-security:allow\n" + create, "notes"},
		{"exception above", "-- waypost-security:allow reference data\n" + create, ""},
	} {
		policy := &config.GuardPolicyConfig{Mode: "enforce", Database: &config.DatabaseGuardConfig{BlockDestructiveDDL: config.BoolPtr(false)}}
		report := Analyze(fixture(t, map[string]string{"supabase/migrations/001.sql": test.sql}), policy, nil)
		got := ""
		for _, f := range report.Findings {
			got += strings.TrimPrefix(strings.Fields(f.Message)[1], " ")
		}
		if want := min(1, len(test.want)); got != test.want || report.Blocking != want {
			t.Errorf("%s: exposed %q, blocking %d, want %q and %d", test.name, got, report.Blocking, test.want, want)
		}
	}
}

// TestRLSReportsWhatItCannotFollow keeps dynamic SQL from blocking or passing silently.
func TestRLSReportsWhatItCannotFollow(t *testing.T) {
	const create = "create table notes (id int);\n"
	const helper = "create function protect(t text) returns void language plpgsql as $$ begin execute format('alter table %I enable row level security', t); end $$;\n"
	for name, sql := range map[string]string{
		"called helper":         create + helper + "select protect('notes');\n",
		"name in variable":      create + "do $$ declare t text := current_setting('app.table'); begin execute format('alter table %I enable row level security', t); end $$;\n",
		"schema made elsewhere": "set search_path = app, public;\n" + create,
		"moved after the loop":  "create table private.notes (id int);\ndo $$ begin for t in select schemaname, tablename from pg_tables where schemaname in ('public', 'private') loop execute format('alter table %I.%I enable row level security', t.schemaname, t.tablename); end loop; end $$;\nalter table private.notes set schema public;\n",
		"twin in an archive":    "create schema archive;\ncreate table archive.notes (id int);\n" + create + "do $$ begin foreach t in array array['notes'] loop execute format('alter table archive.%I enable row level security', t); end loop; end $$;\n",
		"assembled create":      "do $$ begin foreach t in array array['views', 'clicks'] loop execute format('create table if not exists public.%I (id int)', t); end loop; end $$;\n",
		"another table":         create + "create table tags (id int);\ndo $$ begin raise notice 'notes'; execute format('alter table %I enable row level security', 'tags'); end $$;\n",
		"another schema":        create + "alter table notes enable row level security;\ndo $$ begin execute format('alter table private.%I disable row level security', 'notes'); end $$;\n",
		"schema from elsewhere": create + "do $$ begin execute format('alter table %I.%I enable row level security', 'app', 'notes'); end $$;\n",
		"disable everywhere":    create + "alter table notes enable row level security;\ndo $$ begin for t in select tablename from pg_tables loop execute format('alter table %I disable row level security', t); end loop; end $$;\n",
		"assembled drop":        create + "do $$ begin execute format('drop table %I', t); end $$;\n",
		"variable statement":    create + "do $$ begin stmt := format('alter table %I enable row level security', t); execute stmt; end $$;\n",
		"catalog by pattern":    create + "do $$ begin for t in select tablename from pg_tables where schemaname = 'public' and tablename like 'app%' loop execute format('alter table %I enable row level security', t); end loop; end $$;\n",
		"helper in the path":    create + "create schema utils;\n" + strings.Replace(helper, "protect", "utils.protect", 1) + "set search_path = public, utils;\nselect protect('notes');\n",
		"filtered catalog":      create + "do $$ begin for t in select tablename from pg_tables where tablename <> 'notes' loop execute format('alter table %I enable row level security', t); end loop; end $$;\n",
	} {
		report := Analyze(fixture(t, map[string]string{"supabase/migrations/001.sql": sql}), &config.GuardPolicyConfig{Mode: "enforce"}, nil)
		if got := found(report, MissingRLS, UnclearRLS); !slices.Equal(got, []string{"unclear_rls supabase/migrations/001.sql"}) || report.Blocking != 0 {
			t.Errorf("%s: %q, blocking %d", name, got, report.Blocking)
		}
	}
}

func TestRLSFollowsTheConfiguredMigrations(t *testing.T) {
	files := map[string]string{
		"supabase/migrations/001_notes.sql":       "create table notes (id int);\n",
		"supabase/migrations/002_enable_test.sql": "alter table notes enable row level security;\n",
	}
	policy := &config.GuardPolicyConfig{Mode: "enforce"}
	if got := found(Analyze(fixture(t, files), policy, nil), MissingRLS); len(got) != 0 {
		t.Errorf("a migration named _test still runs: %q", got)
	}
	delete(files, "supabase/migrations/002_enable_test.sql")
	policy.Database = &config.DatabaseGuardConfig{MigrationPaths: []string{"db/migrations/**"}}
	if got := found(Analyze(fixture(t, files), policy, nil), MissingRLS); len(got) != 0 {
		t.Errorf("paths outside migration_paths: %q", got)
	}
}

// TestRLSScanIsLinear compares sizes, because the race detector multiplies both.
func TestRLSScanIsLinear(t *testing.T) {
	for name, statement := range map[string]string{
		"lines":    "create table t%[1]d (id int); -- one\n",
		"one line": "create table t%[1]d (id int); ",
		"dynamic":  "create table t%[1]d (id int); do $$ begin execute format('alter table %%I enable row level security', x); end $$;\n",
		"helper":   "create table t%[1]d (id int); select protect('t%[1]d');\n",
		"block":    "execute format('alter table %%I enable row level security', 't%[1]d');\n",
		"loop":     "when 't%[1]d' then execute format('create table %%I (id int default %[1]d)', t);\n",
	} {
		cost := func(count int) (time.Duration, int64) {
			var sql, names strings.Builder
			for i := range count {
				fmt.Fprintf(&sql, statement, i)
				fmt.Fprintf(&names, ", 't%d'", i)
			}
			source := sql.String()
			switch name {
			case "block":
				source = "do $$ begin\n" + source + "end $$;\n"
			case "loop":
				source = "do $$ declare t text; begin foreach t in array array['x'" + names.String() + "] loop case t\n" + source + "end case; end loop; end $$;\n"
			}
			view := fixture(t, map[string]string{"supabase/migrations/001.sql": "create function protect(t text) returns void language plpgsql as $$ begin execute format('alter table %I enable row level security', t); end $$;\n" + source})
			best := time.Hour
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			for range 3 {
				start := time.Now()
				Analyze(view, &config.GuardPolicyConfig{}, nil)
				best = min(best, time.Since(start))
			}
			runtime.ReadMemStats(&after)
			return best, int64(after.TotalAlloc - before.TotalAlloc)
		}
		smallTime, smallBytes := cost(500)
		largeTime, largeBytes := cost(4000)
		if largeBytes > 16*smallBytes || largeTime > 24*smallTime {
			t.Errorf("%s: 8 times the statements cost %v and %d bytes, was %v and %d", name, largeTime, largeBytes, smallTime, smallBytes)
		}
	}
}

func TestSQLMigrationDefaultSurvivesLoadedPolicy(t *testing.T) {
	view := fixture(t, map[string]string{"rooms/migrations/001.sql": "drop table notes;\n"})
	policy := &config.GuardPolicyConfig{Mode: "enforce", Database: &config.DatabaseGuardConfig{RequireRLS: config.BoolPtr(false)}}
	loaded := policy.Defaults()
	changes := []gitdiff.Change{{Status: "M", Path: "rooms/migrations/001.sql"}}
	report := Analyze(view, &loaded, changes)
	if got := found(report, DestructiveDDL, ImmutableMigration); len(got) != 2 || report.Blocking != 2 {
		t.Fatalf("default migrations: %+v", report)
	}
	loaded.Database.MigrationPaths = []string{"db/**"}
	if report := Analyze(view, &loaded, changes); len(report.Findings) != 0 {
		t.Fatalf("explicit paths replace the default: %+v", report)
	}
}

func TestNewSecurityFindingsCanBeGrandfathered(t *testing.T) {
	files := map[string]string{
		"supabase/migrations/001.sql": "create table notes (id int);\n",
		"server.ts":                   "export const key = process.env.NEXT_PUBLIC_DB_PASSWORD;\n",
	}
	report := Analyze(fixture(t, files), &config.GuardPolicyConfig{Mode: "ratchet"}, nil)
	if report.Blocking != 2 {
		t.Fatalf("new findings block: %+v", report)
	}
	baseline := &Baseline{SchemaVersion: "1"}
	for _, f := range report.Findings {
		baseline.Entries = append(baseline.Entries, f.Entry)
	}
	raw, err := json.Marshal(baseline)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseBaseline(raw)
	if err != nil {
		t.Fatal(err)
	}
	report.ApplyBaseline(parsed)
	if report.Blocking != 0 || report.Grandfathered != 2 {
		t.Fatalf("grandfathered: %+v", report)
	}
}

func TestPublicSecretsAndDestructuredClientEnv(t *testing.T) {
	report := Analyze(fixture(t, map[string]string{
		"server.ts": "export const key = process.env.NEXT_PUBLIC_SUPABASE_SERVICE_ROLE_KEY;\n",
		"vite.ts":   "const a = import.meta.env.VITE_API_SECRET;\nconst b = import.meta.env.VITE_PASSWORDLESS;\nconst c = import.meta.env.VITE_PUBLIC_KEY;\n",
		"copy.ts":   "const label = 'NEXT_PUBLIC_CLIENT_SECRET'; // env\n// env VITE_DB_PASSWORD\nconst u = import.meta.env.VITE_PASSWORD_RESET_URL;\n",
		"pick.ts":   "const { VITE_DB_PASSWORD: p = pick(a, b) }: Env = import.meta.env;\nconst q = import.meta.env['VITE_SERVICE_ROLE_KEY'];\n",
		"text.ts":   "const url = `https://site/?p=${import.meta.env.VITE_DB_PASSWORD}&q=${pick({ a: `${import.meta.env?.VITE_SECRET}` })}`;\nconst { 'VITE_API_PASSWORD': pass } = import.meta.env;\n",
		"page.tsx":  "'use client';\nconst { NEXT_PUBLIC_FOO = pick<A, B>(), NEXT_PUBLIC_BAR = a < b ? 'sm' : 'lg', API_KEY } = process.env;\nconst { NEXT_PUBLIC_A = pick<() => string, { a: string; b?: number }, Key>(), NEXT_PUBLIC_B = width < 600, SESSION_KEY = wide > 9 } = process.env;\nconst copy = `process.env.HIDDEN ${1}`;\nexport default () => <p>don't</p>;\nconst help = 'set process.env.STRIPE_KEY';\n",
		"form.tsx":  "'use client';\nconst { NEXT_PUBLIC_URL = pick(a, { b }), STRIPE_KEY: key, NODE_ENV, ...rest } = process.env;\n",
	}), &config.GuardPolicyConfig{Mode: "enforce"}, nil)
	want := []string{"client_env_leak form.tsx", "client_env_leak page.tsx", "client_env_leak page.tsx", "public_env_secret pick.ts", "public_env_secret pick.ts", "public_env_secret server.ts", "public_env_secret text.ts", "public_env_secret text.ts", "public_env_secret text.ts", "public_env_secret vite.ts"}
	if got := found(report, PublicEnvSecret, ClientEnvLeak); !slices.Equal(got, want) || report.Blocking != len(want) {
		t.Fatalf("env = %q, blocking %d, want %q", got, report.Blocking, want)
	}
}
