package guard

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/repoview"
)

func fixture(t *testing.T, files map[string]string) *repoview.View {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	view, err := repoview.Working(dir)
	if err != nil {
		t.Fatal(err)
	}
	return view
}

func TestSecurityRules(t *testing.T) {
	secrets := []string{
		"-----BEGIN PRIVATE KEY-----", "-----BEGIN RSA PRIVATE KEY-----",
		"AKIA" + strings.Repeat("X7", 8), "ghp_" + strings.Repeat("M1", 18),
		"github_pat_" + strings.Repeat("b9_", 20), "sk_live_" + strings.Repeat("z4", 15),
		"sk-ant-" + strings.Repeat("j4", 25), "sk-proj-" + strings.Repeat("l7", 25),
		"sk-" + strings.Repeat("o3", 25), "postgres://person:unc0mm0n-pass@db.example.com/test",
	}
	client := "\uFEFF/* leading documentation */\n'use client';\n" +
		"process.env.SERVER_VALUE\nprocess.env.NODE_ENV\nprocess.env.NEXT_PUBLIC_KEY\n" +
		"process.env.EXPO_PUBLIC_KEY\nprocess.env.VITE_KEY\nprocess.env.ALLOW_ME // waypost-security:allow\n"
	sinks := `root.innerHTML = "x";
eval(input);
new Function(input);
<article dangerouslySetInnerHTML={{__html: content}} />
 // waypost-security:allow
root.innerHTML = "allowed";
root.innerHTML === "comparison";
const desc = "eval(";
`
	query := "db.query(`SELECT * FROM t WHERE id = ${id}`);\n" +
		"db.execute(\n  `UPDATE t SET name = '${name}'`\n);\n" +
		"sql.raw(`DELETE FROM t WHERE id = ${id}`);\n" +
		"sql`SELECT * FROM t WHERE id = ${id}`;\n" +
		"db.query('SELECT * FROM t WHERE id = $1', [id]);\n" +
		"// waypost-security:allow\ndb.query(`SELECT * FROM t WHERE id = ${allowed}`);\n" +
		"db.query(`SELECT * FROM t WHERE name = \\${quote}`);\n"
	v := fixture(t, map[string]string{
		".env": strings.Join(secrets, "\n") + "\n# " + secrets[2] + " waypost-security:allow\n" +
			"postgresql://postgres:password@db.example.com/database\npostgres://u:${PASSWORD}@localhost/db\n",
		".env.local.example": secrets[2],
		"fixtures/prod.ts":   secrets[2] + "\neval(x)",
		"component.spec.tsx": "eval(x)",
		"logic_test.go":      secrets[2],
		"__tests__/entry.ts": secrets[2],
		"docs/demos.js":      "eval(x)",
		"client.tsx":         client,
		"server.ts":          "process.env.SERVER_VALUE",
		"sinks.tsx":          sinks,
		"query.ts":           query,
	})
	got := Analyze(v, &config.GuardPolicyConfig{Mode: "enforce"}, nil)
	counts := map[string]int{}
	for _, f := range got.Findings {
		counts[f.Code]++
		for _, secret := range secrets {
			if strings.Contains(f.Message, secret) || strings.Contains(f.Fingerprint, secret) {
				t.Fatalf("finding exposed credential content: %+v", f)
			}
		}
	}
	for code, want := range map[string]int{HardcodedSecret: len(secrets), UnsafeSink: 4, SQLInterpolation: 3, ClientEnvLeak: 1} {
		if counts[code] != want {
			t.Errorf("%s = %d, want %d, findings %+v", code, counts[code], want, got.Findings)
		}
	}
	if got.Blocking != len(secrets)+8 || len(got.Diagnostics) > 0 {
		t.Fatalf("unexpected report: %+v", got)
	}
	policy := &config.GuardPolicyConfig{Security: &config.SecurityGuardConfig{Enabled: config.BoolPtr(false)}}
	if suppressed := Analyze(v, policy, nil); len(suppressed.Findings) != 0 || suppressed.Mode != "warn" {
		t.Fatalf("security disabled: %+v", suppressed)
	}
}

func TestSecuritySinkAndCredentialVariants(t *testing.T) {
	token := strings.Repeat("X7", 18)
	v := fixture(t, map[string]string{
		"model.py": "model.eval()\nmodel. \teval()\neval(input)\n",
		"dom.mts": "root.innerHTML += text\nroot.outerHTML = text\nroot.insertAdjacentHTML('beforeend', text)\ndocument.write(text)\n" +
			"if (root.outerHTML === text) console.log('comparison')\n",
		"client.cts": "'use client';\nprocess.env['PRIVATE_KEY'];\nprocess.env[\"NODE_ENV\"];\nprocess.env['NEXT_PUBLIC_KEY'];\n" +
			"const message = \"process.env['IGNORED']\";\n",
		"sql.py": `db.execute(f"SELECT * FROM t WHERE id = {id}")
db.execute(fr'''UPDATE t
SET id = {id}''')
db.execute(f"SELECT '{{literal}}'")
db.execute("SELECT * FROM t WHERE id = %s", (id,))
`,
		"credentials.txt": "ASIA" + strings.Repeat("X7", 8) + "\ngho_" + token + "\nghs_" + token + "\nghu_" + token + "\nghr_" + token,
	})
	report := Analyze(v, &config.GuardPolicyConfig{Mode: "enforce"}, nil)
	want := map[string][]int{
		"model.py": {3}, "dom.mts": {1, 2, 3, 4}, "client.cts": {2},
		"sql.py": {1, 3}, "credentials.txt": {1, 2, 3, 4, 5},
	}
	got := map[string][]int{}
	for _, f := range report.Findings {
		got[f.Path] = append(got[f.Path], f.Line)
	}
	if len(got) != len(want) {
		t.Fatalf("unexpected findings: %+v", report.Findings)
	}
	for path, lines := range want {
		slices.Sort(got[path])
		if !slices.Equal(got[path], lines) {
			t.Errorf("%s: lines %v, want %v", path, got[path], lines)
		}
	}
}

func TestSecretBaselineDependsOnOccurrences(t *testing.T) {
	policy := &config.GuardPolicyConfig{Mode: "ratchet"}
	first := "postgres://service:abc123@localhost/db"
	replacement := "postgres://service:xyz789@localhost/db"
	scan := func(path, source string) Report {
		return Analyze(fixture(t, map[string]string{path: source}), policy, nil)
	}
	baseline := scan("connection.conf", first+"\n"+first).CurrentBaseline()
	rotated := scan("connection.conf", "\n"+replacement+"\n"+replacement)
	rotated.ApplyBaseline(baseline)
	if rotated.Grandfathered != 2 || len(baseline.Entries) != 2 ||
		baseline.Expansion(rotated.CurrentBaseline()) != 0 {
		t.Fatalf("secret changes altered occurrence fingerprints: %+v", rotated)
	}
	increased := scan("connection.conf", first+"\n"+first+"\n"+replacement)
	increased.ApplyBaseline(baseline)
	if increased.Blocking != 1 || baseline.Expansion(scan("other.conf", first).CurrentBaseline()) != 1 {
		t.Fatalf("baseline failed to distinguish occurrences or paths: %+v", increased)
	}
}

func TestGuardSkippedReadsAreAdvisory(t *testing.T) {
	v := fixture(t, map[string]string{
		"invalid.py": "\xff", "large.txt": strings.Repeat("x", maxFileBytes+1),
		"unavailable.py": "", "available.py": "print('ok')",
	})
	if err := os.Remove(filepath.Join(v.Repo, "unavailable.py")); err != nil {
		t.Fatal(err)
	}
	report := Analyze(v, &config.GuardPolicyConfig{Mode: "enforce"}, nil)
	if report.Blocking != 0 || len(report.Diagnostics) != 0 || report.FilesScanned != 1 || len(report.Findings) != 3 ||
		len(report.CurrentBaseline().Entries) != 0 {
		t.Fatalf("unexpected report: %+v", report)
	}
	for _, f := range report.Findings {
		if f.Code != ScanSkipped || !f.Advisory {
			t.Errorf("unexpected finding: %+v", f)
		}
	}
}

func TestNestedAndExtendedDestructiveDDL(t *testing.T) {
	for _, tc := range []struct {
		name, sql string
		lines     []int
	}{
		{"dollar body", "DO $$\nBEGIN\n  DROP SCHEMA old;\nEND $$;", []int{3}},
		{"execute within tagged body", "DO $body$\nBEGIN\n  EXECUTE 'DROP VIEW \"old\"';\n  EXECUTE $sql$ DROP DATABASE archive $sql$;\nEND $body$;", []int{3, 4}},
		{"execute with escaped quotes and newline", "DO $$ BEGIN EXECUTE 'SELECT ''DROP TABLE text'';\nDROP VIEW v'; END $$;", []int{2}},
		{"drop types", "DROP SCHEMA old;\nDROP DATABASE archive;\nDROP VIEW v;", []int{1, 2, 3}},
		{"optional column", "ALTER TABLE t DROP old;\nALTER TABLE t DROP IF EXISTS \"spaced name\";\nALTER TABLE t DROP " + "`legacy`" + ";\nALTER TABLE t DROP INDEX ix;", []int{1, 2, 3}},
		{"column type", "ALTER TABLE t ALTER COLUMN c TYPE bigint;\nALTER TABLE t ALTER COLUMN c SET DATA TYPE text;\nALTER TABLE t ALTER COLUMN c DROP DEFAULT;", []int{1, 2}},
		{"allowed type", "SELECT 1;\n-- waypost-db:allow-destructive\nALTER TABLE t ALTER COLUMN c TYPE bigint;", nil},
		{"allowed body", "DO $$ BEGIN\n-- waypost-db:allow-destructive\nDROP TABLE old;\nEND $$;\nDO $$ BEGIN DROP VIEW v; END $$; -- waypost-db:allow-destructive", nil},
		{"ordinary literals", "SELECT $$ DROP SCHEMA demo; $$;\nSELECT 'ALTER TABLE t DROP c';\nDO $$ BEGIN PERFORM 'DROP DATABASE text'; END $$;", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s scanner
			s.scanSQL("migrations/001.sql", tc.sql)
			var lines []int
			for _, f := range s.report.Findings {
				lines = append(lines, f.Line)
			}
			if !slices.Equal(lines, tc.lines) {
				t.Fatalf("lines %v, want %v, findings %+v", lines, tc.lines, s.report.Findings)
			}
		})
	}
}

func TestMigrationsAndSize(t *testing.T) {
	v := fixture(t, map[string]string{
		"migrations/001.sql": `-- DROP TABLE example excluded as a comment
SELECT 'DROP TABLE text';
CREATE FUNCTION safe() RETURNS text AS $$ SELECT 'DROP TABLE text;' $$ LANGUAGE SQL;
DROP
 TABLE accounts;
ALTER TABLE accounts DROP COLUMN obsolete;
TRUNCATE TABLE tokens;
DELETE FROM logs USING (SELECT * FROM t WHERE t.active) as l;
DELETE FROM users WHERE id = 1;
-- waypost-db:allow-destructive
DROP TABLE obsolete;
DROP TABLE authorized; -- waypost-db:allow-destructive
DROP TABLE still_blocked;
`,
		"migrations/002.sql": "-- waypost-db:allow-destructive\nDROP TABLE authorized;\nTRUNCATE allowed;\n",
		"migrations/003.sql": "SELECT 1;",
		"app.ts":             strings.Repeat("line\n", 701),
		"warn.js":            strings.Repeat("line\n", 451),
		"exact.ts":           strings.Repeat("line\n", 450),
		"allowed.go":         "// waypost-scale:allow-large\n" + strings.Repeat("line\n", 800),
		"late.py":            strings.Repeat("line\n", 700) + "# waypost-scale:allow-large",
		"generated.go":       "// Code generated by tool. DO NOT EDIT.\n" + strings.Repeat("line\n", 800),
		"types.d.ts":         strings.Repeat("line\n", 800),
		"bundle.min.js":      strings.Repeat("line\n", 800),
		"vendor/lib.ts":      strings.Repeat("line\n", 800),
		"fixtures/demo.ts":   strings.Repeat("line\n", 800),
		"migrations/tool.ts": strings.Repeat("line\n", 800),
		"ignored/debt.ts":    strings.Repeat("line\n", 800),
	})
	got := Analyze(v, &config.GuardPolicyConfig{Mode: "enforce", IgnorePaths: []string{"ignored/**"}}, []gitdiff.Change{
		{Path: "migrations/001.sql", Status: "M"},
		{Path: "prisma/migrations/old.sql", Status: "D"},
		{Path: "migrations/002.sql", Status: "A"},
		{OldPath: "migrations/003.sql", Path: "moved.sql", Status: "R100"},
	})
	count := map[string]int{}
	for _, f := range got.Findings {
		count[f.Code]++
		if f.Code == ModuleSizeWarn && !f.Advisory {
			t.Errorf("line warning is blocking: %+v", f)
		}
	}
	for code, want := range map[string]int{DestructiveDDL: 5, ImmutableMigration: 3, ModuleSizeWarn: 1, ModuleSizeLimit: 2} {
		if count[code] != want {
			t.Errorf("%s = %d, want %d, findings %+v", code, count[code], want, got.Findings)
		}
	}
	if got.Blocking != 10 {
		t.Fatalf("want ten blocking findings, got %+v", got)
	}
}

func TestStableBaselineShrinksByOccurrenceAndFileSize(t *testing.T) {
	p := &config.GuardPolicyConfig{Mode: "ratchet"}
	before := Analyze(fixture(t, map[string]string{"src.ts": "eval(x);\neval(y);\n", "large.go": strings.Repeat("\n", 704)}), p, nil)
	old := before.CurrentBaseline()
	raw, err := old.Encode()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseBaseline(raw)
	if err != nil {
		t.Fatal(err)
	}
	shrunk := Analyze(fixture(t, map[string]string{"src.ts": "\n\n eval(y);", "large.go": strings.Repeat("\n", 701)}), p, nil)
	shrunk.ApplyBaseline(parsed)
	if shrunk.Blocking != 0 || shrunk.Grandfathered != 2 || parsed.Expansion(shrunk.CurrentBaseline()) != 0 || shrunk.CurrentBaseline().Expansion(parsed) != 2 {
		t.Fatalf("shrink: %+v", shrunk)
	}
	growth := Analyze(fixture(t, map[string]string{"src.ts": "eval(x);\neval(y);\neval(z);\n", "large.go": strings.Repeat("\n", 705)}), p, nil)
	growth.ApplyBaseline(parsed)
	if growth.Blocking != 2 || parsed.Expansion(growth.CurrentBaseline()) != 2 {
		t.Fatalf("growth: %+v", growth)
	}
	entries := slices.Clone(old.Entries)
	slices.Reverse(entries)
	invalid, _ := (&Baseline{SchemaVersion: "1", Entries: entries}).Encode()
	if _, err := ParseBaseline(invalid); err == nil {
		t.Fatal("accepted an unsorted baseline")
	}
}
