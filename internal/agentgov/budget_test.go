package agentgov

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Farzin312/waypost/internal/config"
)

var budgetDay = time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)

func words(n int) string { return strings.Repeat("word ", n) }

func TestSkillFoldersAreReadWhole(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, ".agents/skills/a/SKILL.md", skill("a", "Inspect contracts.", "", "See [x](reference/x.md) and [y](references/deep/y.md) and [z](guides/z.md).\n"))
	base := Scan(worktree(t, root)).Reading()
	put(t, root, ".agents/skills/a/reference/x.md", words(10))
	put(t, root, ".agents/skills/a/references/deep/y.md", words(20))
	put(t, root, ".agents/skills/a/guides/z.md", words(40))
	put(t, root, ".agents/skills/a/.more/review.md", words(80))
	put(t, root, ".agents/skills/a/guides/UPPER.MD", words(160))
	put(t, root, ".agents/skills/a/references/ALSO.Md", words(320))
	put(t, root, ".agents/skills/broken/notes.md", words(640)) // no SKILL.md
	put(t, root, ".agents/skills/a/guides/data.json", words(1000))
	put(t, root, ".claude/skills/a/reference/x.md", words(1000))
	got := Scan(worktree(t, root)).Reading()
	if got.References-base.References != 1270 || got.Skills != base.Skills || got.Total()-base.Total() != 1270 {
		t.Fatalf("reading %+v, was %+v", got, base)
	}
}

func TestTotalsDoNotCountDescriptionsTwice(t *testing.T) {
	t.Parallel()
	r := Reading{Instructions: 1, Descriptions: 10, Skills: 100, References: 1000, Agents: 10000}
	if r.Always() != 11 || r.Total() != 11101 {
		t.Fatalf("always %d, total %d", r.Always(), r.Total())
	}
}

func TestWordBudgets(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const agents = "agents: [{id: critic, kind: invariant, purpose: context-isolation}]\n"
	policy := func(extra string) *config.Config {
		return loadPolicy(t, root, "agents_policy: {mode: enforce"+extra+"}\n"+agents)
	}
	check := func(cfg *config.Config) Report {
		return Scan(worktree(t, root)).Evaluate(cfg, nil, budgetDay, nil)
	}
	put(t, root, "AGENTS.md", words(1900))
	put(t, root, ".agents/agents/critic.md", skill("critic", "Independent look.", "", words(1000)))
	if got := findingsFor(check(policy("")), "reading_budget"); len(got) != 0 {
		t.Fatalf("advice below the levels: %+v", got)
	}
	put(t, root, "AGENTS.md", words(2100))
	put(t, root, ".agents/agents/critic.md", skill("critic", "Independent look.", "", words(1300)))
	r := check(policy(""))
	got := findingsFor(r, "reading_budget")
	if len(got) != 2 || r.Blocking != 0 || slices.ContainsFunc(got, func(f Finding) bool { return !f.Advisory }) {
		t.Fatalf("defaults must advise only: %+v", got)
	}
	r = check(policy(", max_always_words: 2000, max_agent_words: 1200, max_guidance_words: 3000"))
	if got = findingsFor(r, "reading_budget"); len(got) != 3 || r.Blocking != 3 {
		t.Fatalf("chosen limits must block: %+v", got)
	}
	if r = check(policy(", max_always_words: 3000, max_agent_words: 3000, max_guidance_words: 9000")); r.Blocking != 0 || len(findingsFor(r, "reading_budget")) != 0 {
		t.Fatalf("within the limits: %+v", r.Findings)
	}
	for f := range slices.Values(findingsFor(check(loadPolicy(t, root, "agents_policy: {mode: warn, max_always_words: 2000}\n"+agents)), "reading_budget")) {
		if f.Subject == "always_words" && f.Measure <= 2000 {
			t.Fatalf("measure is not the word count: %+v", f)
		}
	}
}

func TestWordBudgetRatchets(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cfg := loadPolicy(t, root, "agents_policy: {mode: ratchet, max_always_words: 50}\n")
	put(t, root, "AGENTS.md", words(100))
	first := Scan(worktree(t, root)).Evaluate(cfg, nil, budgetDay, nil)
	if first.Blocking != 1 {
		t.Fatalf("no baseline: %+v", first.Findings)
	}
	recorded, err := ParseBaseline(must(first.CurrentBaseline().Encode()))
	if err != nil {
		t.Fatal(err)
	}
	at := func(n int) int {
		put(t, root, "AGENTS.md", words(n))
		r := Scan(worktree(t, root)).Evaluate(cfg, nil, budgetDay, nil)
		r.ApplyBaseline(recorded)
		return r.Blocking
	}
	if at(100) != 0 || at(80) != 0 || at(101) != 1 {
		t.Fatalf("a ratchet must hold at the recorded count: %d %d %d", at(100), at(80), at(101))
	}
}

func TestUnreadPageCannotPassABudget(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, ".agents/skills/a/SKILL.md", skill("a", "Inspect contracts.", "", "See [x](guides/x.md).\n"))
	put(t, root, ".agents/skills/a/guides/x.md", strings.Repeat("word ", maxDefinitionBytes/5+10))
	const skills = "skills: [{id: a, source: repo, kind: invariant}]\n"
	r := Scan(worktree(t, root)).Evaluate(loadPolicy(t, root, "agents_policy: {mode: enforce, max_guidance_words: 100000}\n"+skills), nil, budgetDay, nil)
	if r.Blocking == 0 {
		t.Fatalf("an unread page passed a budget: %+v", r.Findings)
	}
	if r = Scan(worktree(t, root)).Evaluate(loadPolicy(t, root, "agents_policy: {mode: enforce}\n"+skills), nil, budgetDay, nil); r.Blocking != 0 {
		t.Fatalf("a page that v0.15 never read blocks without a budget: %+v", r.Findings)
	}
}

func TestGrowthSeesTextMoveIntoEverySession(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	prose := "Always weigh the anchor before the tide turns against you.\n"
	put(t, root, "AGENTS.md", "# Rules\n")
	put(t, root, ".agents/skills/a/SKILL.md", skill("a", "Inspect contracts.", "", "See [x](references/x.md).\n"))
	put(t, root, ".agents/skills/a/references/x.md", prose+"Stay.\n")
	base := Scan(worktree(t, root))
	put(t, root, "AGENTS.md", "# Rules\n"+prose)
	put(t, root, ".agents/skills/a/references/x.md", "Stay.\n")
	g := Scan(worktree(t, root)).GrowthSince(base)
	if g.Guidance != 0 || g.Always != 10 || g.Removed != 0 || g.Advice != "" {
		t.Fatalf("%+v", g)
	}
	base = Scan(worktree(t, root))
	put(t, root, ".agents/skills/a/references/x.md", "Stay.\n"+words(251))
	if g = Scan(worktree(t, root)).GrowthSince(base); g.Guidance != 251 || !strings.HasPrefix(g.Advice, "net_guidance_growth") {
		t.Fatalf("%+v", g)
	}
	put(t, root, ".agents/skills/a/references/x.md", words(300))
	if g = Scan(worktree(t, root)).GrowthSince(base); g.Removed != 1 || g.Advice != "" {
		t.Fatalf("a replaced line pays for the growth: %+v", g)
	}
}

func TestInlineCrutches(t *testing.T) {
	t.Parallel()
	const good = `<!-- waypost:crutch id=retry review_after=2026-01-01 drop_when="the parser retries" -->`
	for name, tc := range map[string]struct {
		text    string
		line    int // 0 means that no marker counts
		problem string
	}{
		"plain":                 {"# A\n\n" + good + "\n", 3, ""},
		"other order, no quote": {"<!--waypost:crutch drop_when=fixed review_after=2026-01-01 id=retry-->", 1, ""},
		"two lines":             {"<!-- waypost:crutch id=retry\n review_after=2026-01-01 drop_when=\"it\n is fixed\" -->", 1, ""},
		"after another comment": {"<!-- note --> " + good, 1, ""},
		"after an empty one":    {"<!-->" + good, 1, ""},
		"after a short one":     {"<!--->\n" + good, 2, ""},
		"after a dashed end":    {"<!-- note --->\n" + good, 2, ""},
		"nested opener":         {"<!-- <!-- waypost:crutch id=retry -->", 0, ""},
		"in a fence":            {"```\n" + good + "\n```\n", 0, ""},
		"in a code span":        {"Write `" + good + "` there.", 0, ""},
		"longer name":           {"<!-- waypost:crutches are bad -->", 0, ""},
		"ordinary comment":      {"<!-- about waypost:crutch -->", 0, ""},
		"no date":               {"<!-- waypost:crutch id=retry drop_when=\"x\" -->", 1, "review_after"},
		"bad date":              {"<!-- waypost:crutch id=retry review_after=2026-02-30 drop_when=\"x\" -->", 1, "review_after"},
		"no exit":               {"<!-- waypost:crutch id=retry review_after=2026-01-01 -->", 1, "drop_when"},
		"bad id":                {"<!-- waypost:crutch id=\"Re Try\" review_after=2026-01-01 drop_when=x -->", 1, "id must"},
		"unknown field":         {"<!-- waypost:crutch id=a owner=b -->", 1, "expected"},
		"twice":                 {"<!-- waypost:crutch id=a id=b -->", 1, "twice"},
		"open quote":            {"<!-- waypost:crutch id=a drop_when=\"x -->", 1, "quote"},
		"never closed":          {"a\n<!-- waypost:crutch id=retry review_after=2026-01-01 drop_when=x", 2, "not closed"},
		"too long":              {"<!-- waypost:crutch id=retry drop_when=\"" + strings.Repeat("x", 2000) + "\" -->", 1, "longer"},
	} {
		got := inlineCrutches(tc.text)
		if tc.line == 0 {
			if len(got) != 0 {
				t.Errorf("%s: %+v", name, got)
			}
			continue
		}
		if len(got) != 1 || got[0].Line != tc.line || (tc.problem == "") != (got[0].Problem == "") || !strings.Contains(got[0].Problem, tc.problem) {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got := inlineCrutches(good + "\n\n" + good); len(got) != 2 || got[1].Line != 3 || !got[0].Expired("2026-01-02") || got[0].Expired("2026-01-01") {
		t.Errorf("two markers: %+v", got)
	}
}

func TestCrutchFindingsAdvise(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cfg := loadPolicy(t, root, `agents_policy: {mode: enforce}
rules:
  - {id: open, kind: crutch, summary: S, reason: R, review_after: '2099-01-01'}
  - {id: closed, kind: crutch, summary: S, reason: R, review_after: '2099-01-01', drop_when: it ships}
  - {id: lasting, kind: invariant, summary: S, reason: R}
`)
	put(t, root, "AGENTS.md", `<!-- waypost:crutch id=old review_after=2026-01-01 drop_when="x" -->
<!-- waypost:crutch id=new review_after=2099-01-01 drop_when="x" -->
<!-- waypost:crutch id=broken -->
`)
	r := Scan(worktree(t, root)).Evaluate(cfg, nil, budgetDay, nil)
	for code, want := range map[string]string{"expired_inline_crutch": "old", "invalid_inline_crutch": "line 3", "crutch_missing_exit": "rule:open"} {
		got := findingsFor(r, code)
		if len(got) != 1 || !got[0].Advisory || !strings.Contains(got[0].Message, want) || strings.Contains(got[0].Message, "closed") {
			t.Errorf("%s: %+v", code, got)
		}
	}
	if r.Blocking != 0 {
		t.Fatalf("%+v", r.Findings)
	}
}

func TestProhibitionClusters(t *testing.T) {
	t.Parallel()
	orders := func(n int, form string) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, form+"\n", i)
		}
		return b.String()
	}
	for name, tc := range map[string]struct {
		text string
		want int
	}{
		"plain bullets":      {orders(8, "- Never do %d."), 1},
		"topic bullets":      {orders(8, "- **Topic:** the helm %d never turns alone."), 1},
		"prose":              {orders(8, "Please do not touch part %d.\n"), 1},
		"numbered":           {orders(8, "%d. Avoid haste."), 1},
		"too few":            {orders(7, "- Never do %d."), 0},
		"in a fence":         {"```\n" + orders(20, "- Never do %d.") + "```\n", 0},
		"avoid as a word":    {orders(9, "- Ways to avoid haste %d."), 0},
		"names a decision":   {orders(9, "- Never do %d.") + "See ADR 0004.\n", 0},
		"names decisions":    {orders(9, "- Never do %d.") + "From ADRs `0015` and `0016`.\n", 0},
		"names a checker":    {orders(9, "- Never do %d.") + "Run `layout-tool check --json`.\n", 0},
		"names a UI label":   {orders(9, "- Never do %d.") + "The `Test chime` button plays it.\n", 1},
		"names a record":     {orders(9, "- Never do %d.") + "See docs/decisions/0004-x.md.\n", 0},
		"names a test":       {orders(9, "- Never do %d.") + "Run `tests/helm.test.ts`.\n", 0},
		"names a check":      {orders(9, "- Never do %d.") + "The `helm-angle` check holds this.\n", 0},
		"has a dated crutch": {orders(9, "- Never do %d.") + "<!-- waypost:crutch id=a review_after=2099-01-01 drop_when=\"x\" -->\n", 0},
	} {
		for _, rel := range []string{".agents/skills/a/SKILL.md", ".agents/skills/a/references/x.md", ".agents/agents/critic.md"} {
			t.Run(name+" "+rel, func(t *testing.T) {
				t.Parallel()
				root := t.TempDir()
				cfg := loadPolicy(t, root, "agents_policy: {mode: enforce}\nskills: [{id: a, source: repo, kind: invariant}]\nchecks: [{id: helm-angle, command: 'echo'}]\n")
				put(t, root, ".agents/skills/a/SKILL.md", skill("a", "Inspect contracts.", "", "See [x](references/x.md).\n"))
				body := tc.text
				if strings.HasSuffix(rel, "SKILL.md") {
					body = skill("a", "Inspect contracts.", "", tc.text)
				} else if strings.HasSuffix(rel, "critic.md") {
					body = skill("critic", "Independent look.", "", tc.text)
				}
				put(t, root, rel, body)
				got := findingsFor(Scan(worktree(t, root)).Evaluate(cfg, nil, budgetDay, nil), "ungrounded_prohibition_cluster")
				if len(got) != tc.want || tc.want == 1 && !got[0].Advisory {
					t.Errorf("%+v", got)
				}
			})
		}
	}
}

// Doubling the input must not much more than double the time.
func TestScannersAreLinear(t *testing.T) {
	quickest := func(run func()) time.Duration {
		best := time.Hour
		for range 3 {
			start := time.Now()
			run()
			best = min(best, time.Since(start))
		}
		return best
	}
	for name, piece := range map[string]string{
		"open comments": "<!-- ", "dashes": "<!--->", "ends": "--->", "backticks": "`` ` ", "markers": "<!-- waypost:crutch ", "quotes": `<!-- waypost:crutch id="`,
		"negations": "never do not ", "bullets": "\n- **", "newlines": "\n \n", "names": "check-check_",
	} {
		run := func(n int) time.Duration {
			text := strings.Repeat(piece, n/len(piece))
			return quickest(func() {
				inlineCrutches(text)
				prohibitions(text)
				(&Report{}).grounded(text)
				codeSpans(text)
				maskExamples(text, false)
			})
		}
		small, large := run(8<<10), run(32<<10)
		if large > 10*small+20*time.Millisecond {
			t.Errorf("%s: %v for 8 KiB and %v for 32 KiB", name, small, large)
		}
	}
}
