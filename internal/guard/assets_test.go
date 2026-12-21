package guard

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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
		"generated_tracked unity/Library", "large_binary art/raw.png", "missing_meta unity/Assets/Art", "missing_meta unity/Assets/Hero.cs",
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

func TestRLSScanIsLinear(t *testing.T) {
	sql := strings.Repeat("create table if not exists notes (id int); -- one\n", 4000)
	view := fixture(t, map[string]string{"supabase/migrations/001.sql": sql})
	bytesPerRun := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			Analyze(view, &config.GuardPolicyConfig{}, nil)
		}
	}).AllocedBytesPerOp()
	if limit := int64(200 * len(sql)); bytesPerRun > limit {
		t.Errorf("scan of %d bytes allocates %d, limit %d", len(sql), bytesPerRun, limit)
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
		"form.tsx":  "'use client';\nconst { NEXT_PUBLIC_URL = pick(a, { b }), STRIPE_KEY: key, NODE_ENV, ...rest } = process.env;\n",
	}), &config.GuardPolicyConfig{Mode: "enforce"}, nil)
	want := []string{"client_env_leak form.tsx", "public_env_secret pick.ts", "public_env_secret pick.ts", "public_env_secret server.ts", "public_env_secret vite.ts"}
	if got := found(report, PublicEnvSecret, ClientEnvLeak); !slices.Equal(got, want) || report.Blocking != len(want) {
		t.Fatalf("env = %q, blocking %d, want %q", got, report.Blocking, want)
	}
}
