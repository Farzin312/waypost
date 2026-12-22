package guard

import (
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/config"
)

func TestDataImportsNameTheModule(t *testing.T) {
	data := func(size int) string { return "[" + strings.Repeat(" ", size) + "]" }
	report := Analyze(fixture(t, map[string]string{
		"src/generated/huge.json": data(dataImportLimit),
		"src/data/atlas.json":     data(dataImportWarn),
		"src/data/small.json":     "{}",
		"src/registry.ts":         "import manifest from \"./generated/huge.json\";\n",
		"src/lazy.ts":             "export const load = () => import('@/data/atlas.json');\n",
		"src/fine.ts":             "import a from './data/small.json';\nimport b from 'other/atlas.json';\n// waypost-security:allow\nimport c from './data/atlas.json';\n",
		"src/registry.test.ts":    "import manifest from './generated/huge.json';\n",
	}), &config.GuardPolicyConfig{Mode: "enforce"}, nil)
	if got, want := found(report, DataImportWarn, DataImportLimit), []string{"data_import_limit src/registry.ts", "data_import_warn src/lazy.ts"}; !slices.Equal(got, want) || report.Blocking != 1 {
		t.Fatalf("imports = %q, blocking %d, want %q", got, report.Blocking, want)
	}
}

func TestForeignKeysNeedAnIndex(t *testing.T) {
	report := Analyze(fixture(t, map[string]string{
		"db/migrations/001.sql": "-- `users` holds accounts\ncreate table users (id int primary key);\n" +
			"create table notes (\n  id int primary key,\n  user_id int not null references users (id) on delete cascade,\n  tag_id int references tags,\n" +
			"  owner int unique references users,\n  price numeric(10, 2),\n  team int,\n  constraint team_fk foreign key (team, id) references teams (a, b)\n);\n" +
			"create table links (a int references notes, b int references notes, primary key (a, b));\ncreate table gone (x int references users);\n",
		"db/migrations/002.sql": "create index concurrently if not exists notes_user on public.notes using btree (user_id desc);\n" +
			"alter table notes add column editor_id int references users, drop column if exists tag_id;\ndrop table gone;\n",
		"legacy/migrations/001.sql": "create table `orders` (user_id int references users (id)) engine=InnoDB;\n",
	}), &config.GuardPolicyConfig{Mode: "enforce"}, nil)
	var messages []string
	for _, f := range report.Findings {
		if f.Code == UnindexedForeignKey {
			messages = append(messages, f.Path+" "+f.Message)
		}
	}
	if len(messages) != 1 || !strings.HasPrefix(messages[0], "db/migrations/001.sql 3 foreign key(s) have no index (links.b, notes.editor_id, notes.team);") {
		t.Fatalf("foreign keys: %q", messages)
	}
}

func TestAuthThatFailsOpenBlocks(t *testing.T) {
	const compare = "  if (req.headers.get('authorization') !== expected) throw new HttpError(401, 'No');\n}\n"
	report := Analyze(fixture(t, map[string]string{
		"open.ts":     "function authorize(req: Request) {\n  const expected = process.env.INGEST_TOKEN;\n  if (!expected) return;\n" + compare,
		"next.ts":     "export function guard(req, res, next) {\n  const secret = process.env.API_SECRET ?? '';\n  if (!secret) { return next(); }\n  res.status(403);\n}\n",
		"closed.ts":   "function authorize(req: Request) {\n  const expected = process.env.INGEST_TOKEN;\n  if (!expected) return new Response('', { status: 503 });\n" + compare,
		"optional.ts": "export function report() {\n  const key = process.env.ANALYTICS_KEY;\n  if (!key) return;\n  send(key);\n}\n",
		"local.ts":    "function authorize(req: Request) {\n  const expected = process.env.INGEST_TOKEN;\n  if (!expected) return; // waypost-security:allow local tool\n" + compare,
	}), &config.GuardPolicyConfig{Mode: "enforce"}, nil)
	if got, want := found(report, AuthFailsOpen), []string{"auth_fails_open next.ts", "auth_fails_open open.ts"}; !slices.Equal(got, want) || report.Blocking != 2 {
		t.Fatalf("auth = %q, blocking %d", got, report.Blocking)
	}
}
