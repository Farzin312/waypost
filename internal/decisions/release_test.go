package decisions

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Farzin312/waypost/internal/repoview"
)

func missing(x *Index) (out []string) {
	for _, f := range x.MissingGuards(func(string) bool { return false }) {
		out = append(out, f.Subject+" "+f.Message)
	}
	return out
}

func TestGuardLinksAreResolvedFromTheRecord(t *testing.T) {
	x, _ := index(t, map[string]string{
		"docs/decisions/0001-a.md": adr("0001", "accepted", `guard: ["[t](../../tests/helm.test.ts)", "../../tests/helm.test.ts", "[dir](../../tests)", "../../tests/*.ts", ".github/ci.yml", "[CI](https://ci.example.com/x)", "[near](near.md)"]`),
		"docs/decisions/0002-b.md": adr("0002", "accepted", `guard: ["[t](../../tests/gone.test.ts)", "../../tests/lost.test.ts", "[out](../../../tests/helm.test.ts)", "../../tests/*.go"]`),
		"docs/decisions/near.md":   "x\n",
		"tests/helm.test.ts":       "x\n",
		".github/ci.yml":           "x\n",
	})
	got := missing(x)
	if len(got) != 4 {
		t.Fatalf("%q", got)
	}
	for n, name := range []string{"gone.test.ts", "lost.test.ts", "../../../tests", "tests/*.go"} {
		if !strings.HasPrefix(got[n], "0002") || !strings.Contains(got[n], name) {
			t.Errorf("finding %d is %q, want %s", n, got[n], name)
		}
	}
}

func TestGuardsAreCountedOnceAndCapped(t *testing.T) {
	var many []string
	for n := range 40 {
		many = append(many, fmt.Sprintf("gone-%d", n))
	}
	x, records := index(t, map[string]string{
		"docs/decisions/0001-a.md": adr("0001", "accepted", "guard: ["+strings.Join(slices.Repeat([]string{"gone"}, 5000), ", ")+"]"),
		"docs/decisions/0002-b.md": adr("0002", "accepted", "guard: ["+strings.Join(many, ", ")+"]"),
	})
	if len(records[0].Guard) != 1 || len(records[1].Guard) != 32 {
		t.Fatalf("%d and %d guards", len(records[0].Guard), len(records[1].Guard))
	}
	if got := missing(x); len(got) != 34 || !strings.Contains(got[33], "8 more guards") {
		t.Fatalf("%d findings, the last is %q", len(got), got[len(got)-1])
	}
}

// Every guard was compared with every file, as text and as a pattern.
func TestGuardLookupIsQuickInALargeTree(t *testing.T) {
	view := &repoview.View{Files: make(map[string]repoview.File)}
	for n := range 20_000 {
		rel := fmt.Sprintf("src/%d/%d/a.go", n%100, n)
		view.Files[rel] = repoview.File{Path: rel, Mode: "100644"}
	}
	var records []Record
	for n := range 60 {
		r := Record{ID: fmt.Sprintf("%04d", n+1), Status: "accepted", Path: fmt.Sprintf("docs/decisions/%04d-x.md", n+1)}
		for g := range 32 {
			r.Guard = append(r.Guard, fmt.Sprintf("src/gone-%d-%d.go", n, g), "src/*.txt")
		}
		records = append(records, r)
	}
	x := NewIndex(view, records)
	start := time.Now()
	got := missing(x)
	if spent := time.Since(start); len(got) != 60*64 || spent > 2*time.Second {
		t.Fatalf("%d findings in %v", len(got), spent)
	}
}

func TestMechanizedOutcomesAreMechanical(t *testing.T) {
	read := func(raw []byte, id string) Outcome {
		list, problems := ParseOutcomes(raw)
		n := slices.IndexFunc(list, func(o Outcome) bool { return o.ID == id })
		if len(problems) > 0 || n < 0 {
			t.Fatalf("%q in\n%s", problems, raw)
		}
		return list[n]
	}
	for name, tc := range map[string]struct{ id, status, kind, ref, want string }{
		"a reference makes it a check":     {"stale-cache-2", "mechanized", "", "cache-check", "check"},
		"it upgrades a remedy for people":  {"stale-cache-1", "mechanized", "", "cache-check", "check"},
		"the kind can be given":            {"stale-cache-2", "mechanized", "boundary", "wall", "boundary"},
		"a mechanical kind stays":          {"slow-build", "mechanized", "", "other", "check"},
		"no reference, nothing is claimed": {"stale-cache-2", "mechanized", "", "", "none"},
		"other statuses keep the kind":     {"stale-cache-1", "graduated", "", "skill-x", "skill_edit"},
		"other statuses take a kind":       {"stale-cache-2", "retired", "trial", "", "trial"},
	} {
		next, err := CloseOutcome([]byte(outcomesText), tc.id, tc.status, tc.kind, tc.ref)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if o := read(next, tc.id); o.RemedyKind != tc.want || o.Mechanical() != (tc.status == "mechanized") {
			t.Errorf("%s: %+v", name, o)
		}
	}
	for _, kind := range []string{"skill_edit", "none", "magic"} {
		if _, err := CloseOutcome([]byte(outcomesText), "stale-cache-2", "mechanized", kind, "x"); err == nil {
			t.Errorf("mechanized with the kind %q", kind)
		}
	}
}

// The parser follows aliases and merge keys, and an edit cannot.
func TestEditsRefuseIndirectOutcomes(t *testing.T) {
	const first = "  - &one\n    id: one\n    date: 2026-10-01\n    kind: failure\n    pattern: p\n    scope: &scope [src]\n    impact: low\n    summary: S\n    remedy_kind: none\n    status: open\n"
	const head = "schema_version: \"1\"\noutcomes:\n"
	for name, text := range map[string]string{
		"merge key":   head + first + "  - <<: *one\n    id: two\n",
		"value alias": head + first + "  - {id: two, date: 2026-10-01, kind: win, pattern: p, scope: *scope, impact: low, summary: S, remedy_kind: none, status: open}\n",
		"item alias":  head + first + "  - *one\n",
	} {
		if list, problems := ParseOutcomes([]byte(text)); name != "item alias" && (len(list) != 2 || len(problems) > 0) {
			t.Fatalf("%s: the fixture is not valid: %+v %q", name, list, problems)
		}
		if out, err := CloseOutcome([]byte(text), "one", "retired", "", ""); err == nil {
			t.Errorf("%s: close wrote\n%s", name, out)
		}
		if out, err := AddOutcome([]byte(text), Outcome{ID: "new", Date: "2026-12-01", Kind: "win", Pattern: "n", Scope: []string{"src"}, Impact: "low", Summary: "S", RemedyKind: "none", Portability: "repo", Status: "open"}); err == nil {
			t.Errorf("%s: add wrote\n%s", name, out)
		}
	}
}
