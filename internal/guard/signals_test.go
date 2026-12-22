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
		"src/text.ts":             "// import manifest from './generated/huge.json';\nconst example = \"import x from './generated/huge.json'\";\n",
		"src/alias.ts":            "import a from '@app/generated/huge.json';\n",
		"src/twins.ts":            "import a from '@/shared/atlas.json';\n",
		"web/shared/atlas.json":   data(dataImportWarn),
		"api/shared/atlas.json":   "{}",
		"src/registry.test.ts":    "import manifest from './generated/huge.json';\n",
	}), &config.GuardPolicyConfig{Mode: "enforce"}, nil)
	if got, want := found(report, DataImportWarn, DataImportLimit), []string{"data_import_limit src/registry.ts", "data_import_warn src/alias.ts", "data_import_warn src/lazy.ts"}; !slices.Equal(got, want) || report.Blocking != 1 {
		t.Fatalf("imports = %q, blocking %d, want %q", got, report.Blocking, want)
	}
}

func TestForeignKeysNeedAnIndex(t *testing.T) {
	report := Analyze(fixture(t, map[string]string{
		"db/migrations/001.sql": "-- `users` holds accounts\ncreate table users (id int primary key);\n" +
			"create table notes (\n  id int primary key,\n  user_id int not null references users (id) on delete cascade,\n  tag_id int references tags,\n" +
			"  owner int unique references users,\n  price numeric(10, 2),\n  team int,\n  constraint team_fk foreign key (team, id) references teams (a, b)\n);\n" +
			"create table links (a int references notes, b int references notes, primary key (a, b));\ncreate table gone (x int references users);\n",
		"db/migrations/002.sql": "create index concurrently if not exists notes_user\n  on public.notes using btree (user_id desc);\n" +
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

func TestAuthThatFailsOpen(t *testing.T) {
	const compare = "  if (req.headers.get('authorization') !== `Bearer ${expected}`) throw new HttpError(401, 'No');\n}\n"
	const open = "function authorize(req: Request) {\n  const expected = process.env.INGEST_TOKEN;\n  if (!expected) return;\n"
	report := Analyze(fixture(t, map[string]string{
		"open.ts":     open + compare,
		"next.ts":     "export function guard(req, res, next) {\n  const secret = process.env.API_SECRET ?? '';\n  if (!secret) { return next(); }\n  if (!timingSafeEqual(req.get('x-key'), secret)) return res.status(403).end();\n  next();\n}\n",
		"joined.ts":   open + "  if (req.headers.get('authorization') !== 'Bearer ' + expected) throw new Error('Unauthorized');\n}\n",
		"text.ts":     open + "  if (req.headers.get('authorization') !== expected) throw new Error('Unauthorized');\n}\n",
		"closed.ts":   "function authorize(req: Request) {\n  const expected = process.env.INGEST_TOKEN;\n  if (!expected) return new Response('', { status: 503 });\n" + compare,
		"string.ts":   "function gate(req: Request) {\n  const expected = process.env.INGEST_TOKEN;\n  if (!expected) return 'Forbidden';\n" + compare,
		"optional.ts": "export function report() {\n  const key = process.env.ANALYTICS_KEY;\n  if (!key) return;\n  send(key);\n}\n",
		"local.ts":    "function authorize(req: Request) {\n  const expected = process.env.INGEST_TOKEN;\n  if (!expected) return; // waypost-security:allow local tool\n" + compare,
		"outbound.ts": "async function notify() {\n  const token = process.env.TOKEN;\n  if (!token) return;\n  const res = await fetch(url, { headers: { Authorization: token } });\n  if (res.status === 401) throw new Error('Unauthorized');\n}\n",
		"caller.ts":   "function allowed(req: Request) {\n  const expected = process.env.TOKEN;\n  if (!expected) return;\n  return req.headers.get('authorization') === expected;\n}\nfunction handle(req: Request) {\n  if (!allowed(req)) return new Response(null, { status: 401 });\n}\n",
		"keyboard.ts": "function bind() {\n  const enabled = process.env.ENABLE_KEYBOARD_SHORTCUTS;\n  if (!enabled) return;\n  if (mode === enabled) throw new Error('forbidden');\n}\n",
		"dev.ts":      "function authorize(req: Request) {\n  if (process.env.NODE_ENV === 'development') {\n    const token = process.env.DEV_TOKEN;\n    if (!token) return;\n  }\n  if (req.headers.get('authorization') !== token) throw new Error('Unauthorized');\n}\n",
	}), &config.GuardPolicyConfig{Mode: "enforce"}, nil)
	if got, want := found(report, AuthFailsOpen), []string{"auth_fails_open joined.ts", "auth_fails_open next.ts", "auth_fails_open open.ts", "auth_fails_open text.ts"}; !slices.Equal(got, want) || report.Blocking != 0 {
		t.Fatalf("auth = %q, blocking %d", got, report.Blocking)
	}
}
