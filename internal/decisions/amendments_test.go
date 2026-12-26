package decisions

import (
	"slices"
	"strings"
	"testing"
)

func TestAmendments(t *testing.T) {
	files := map[string]string{
		"docs/decisions/0001-map.md":   adr("0001", "accepted", ""),
		"docs/decisions/0002-sea.md":   adr("0002", "superseded", ""),
		"docs/decisions/0003-tide.md":  adr("0003", "accepted", ""),
		"docs/decisions/0010-late.md":  adr("0010", "accepted", "amends: [\"0001 (adds one exception)\", 0002]"),
		"docs/decisions/0011-link.md":  adr("0011", "accepted", "amends: \"[tide](0003-tide.md)\""),
		"docs/decisions/0012-idea.md":  adr("0012", "proposed", "amends: 0003"),
		"docs/decisions/0013-lost.md":  adr("0013", "accepted", "amends: 0099"),
		"docs/decisions/0014-self.md":  adr("0014", "accepted", "amends: 0014"),
		"docs/decisions/0015-again.md": adr("0015", "accepted", "amends: 0001"),
	}
	x, records := index(t, files)
	byID := make(map[string]Record)
	for _, r := range records {
		byID[r.ID] = r
	}
	for id, want := range map[string]string{"0001": "0001 (amended by 0010, 0015)", "0003": "0003 (amended by 0011)", "0010": "0010", "0014": "0014"} {
		if got := byID[id].Label(); got != want {
			t.Errorf("label of %s is %q, want %q", id, got, want)
		}
	}
	if byID["0002"].Amended() || !byID["0001"].Amended() || byID["0001"].Replaced() {
		t.Error("only a decision in force can be amended, and it stays in force")
	}
	if got := x.Amenders(byID["0001"]); len(got) != 2 || got[0].ID != "0010" {
		t.Errorf("amenders: %+v", got)
	}
	if got := findings(t, files); !slices.Equal(got, []string{"amends_missing 0013"}) {
		t.Errorf("findings: %q", got)
	}
	if got := Active(records); len(got) != len(records)-1 {
		t.Errorf("an amended decision must stay active: %d of %d", len(got), len(records))
	}
}

func TestMissingGuards(t *testing.T) {
	x, _ := index(t, map[string]string{
		"docs/decisions/0001-a.md": adr("0001", "accepted", "guard: [helm-angle, tests/helm.test.ts, \"tests/helm.test.ts::turns\", \"src/**/*.go\", \"[the test](../../tests/helm.test.ts)\", \"People look at it each month\"]"),
		"docs/decisions/0002-b.md": adr("0002", "accepted", "guard: [gone-check, tests/gone.test.ts]"),
		"docs/decisions/0003-c.md": adr("0003", "superseded", "guard: gone-check"),
		"tests/helm.test.ts":       "x\n",
		"src/a/b.go":               "package a\n",
	})
	var got []string
	for _, f := range x.MissingGuards(func(id string) bool { return id == "helm-angle" }) {
		_, name, _ := strings.Cut(f.Message, `"`)
		name, _, _ = strings.Cut(name, `"`)
		got = append(got, f.Subject+" "+name)
	}
	if !slices.Equal(got, []string{"0002 gone-check", "0002 tests/gone.test.ts"}) {
		t.Errorf("%q", got)
	}
}

const outcomesText = `# What this project learned.
schema_version: "1"
outcomes:
  - id: stale-cache-1 # the first
    date: 2026-10-01
    kind: failure
    pattern: stale-cache
    scope: [src/cache/**, web]
    impact: high
    summary: The old page came back.
    remedy_kind: skill_edit
    status: open
    review_after: 2026-11-01
  - id: stale-cache-2
    date: 2026-11-01
    kind: failure
    pattern: stale-cache
    scope: [src/cache]
    impact: low
    summary: It came back again.
    remedy_kind: none
    portability: shared
    status: active
  - id: slow-build
    date: 2026-11-02
    kind: failure
    pattern: slow-build
    scope: [.]
    impact: medium
    summary: Builds took an hour.
    remedy_kind: check
    remedy_ref: build-budget
    status: mechanized
`

func TestOutcomesRoundTrip(t *testing.T) {
	list, problems := ParseOutcomes([]byte(outcomesText))
	if len(list) != 3 || len(problems) != 0 || list[0].Portability != "repo" || !list[1].Shared() {
		t.Fatalf("%+v %q", list, problems)
	}
	next, err := AddOutcome([]byte(outcomesText), Outcome{ID: "new-one", Date: "2026-12-01", Kind: "win", Pattern: "new", Scope: []string{"src"}, Impact: "low",
		Summary: "It is: \"quoted\" # and marked", RemedyKind: "none", Portability: "repo", Status: "open"})
	if err != nil {
		t.Fatal(err)
	}
	next, err = CloseOutcome(next, "stale-cache-1", "mechanized", "", "cache-check")
	if err != nil {
		t.Fatal(err)
	}
	list, problems = ParseOutcomes(next)
	if len(problems) != 0 || len(list) != 4 || list[0].Status != "mechanized" || list[0].RemedyRef != "cache-check" || list[3].Summary != "It is: \"quoted\" # and marked" {
		t.Fatalf("%+v %q", list, problems)
	}
	for _, kept := range []string{"# What this project learned.", "# the first"} {
		if !strings.Contains(string(next), kept) {
			t.Errorf("lost the comment %q:\n%s", kept, next)
		}
	}
	if fresh, err := AddOutcome(nil, list[3]); err != nil || !strings.HasPrefix(string(fresh), "schema_version: \"1\"\n") {
		t.Errorf("first entry: %v\n%s", err, fresh)
	}
	if _, err := AddOutcome(next, list[0]); err == nil {
		t.Error("added an id twice")
	}
	if _, err := CloseOutcome(next, "nobody", "retired", "", ""); err == nil {
		t.Error("closed an unknown outcome")
	}
}

func TestMalformedOutcomes(t *testing.T) {
	entry := func(old, new string) string { return strings.Replace(outcomesText, old, new, 1) }
	for name, tc := range map[string]struct {
		text  string
		valid int
	}{
		"empty":           {"", 0},
		"not YAML":        {"outcomes: [", 0},
		"wrong version":   {entry(`"1"`, `"2"`), 0},
		"unknown field":   {entry("impact: high", "impact: high\n    command: rm"), 0},
		"two documents":   {outcomesText + "---\na: b\n", 0},
		"too large":       {outcomesText + strings.Repeat("#", MaxFileBytes), 0},
		"not text":        {"\xff\xfe", 0},
		"bad date":        {entry("2026-10-01", "2026-13-01"), 2},
		"bad kind":        {entry("kind: failure", "kind: meh"), 2},
		"bad impact":      {entry("impact: high", "impact: huge"), 2},
		"bad status":      {entry("status: open", "status: later"), 2},
		"bad id":          {entry("id: stale-cache-1", "id: Stale Cache"), 2},
		"same id":         {entry("id: stale-cache-2", "id: stale-cache-1"), 2},
		"long summary":    {entry("The old page came back.", strings.Repeat("x", 241)), 2},
		"absolute scope":  {entry("[src/cache/**, web]", "[/etc/passwd]"), 2},
		"scope that rose": {entry("[src/cache/**, web]", "[../other]"), 2},
		"no scope":        {entry("[src/cache/**, web]", "[]"), 2},
		"bomb":            {"schema_version: \"1\"\na: &a [x,x,x,x,x,x,x,x]\nb: &b [*a,*a,*a,*a,*a,*a,*a,*a]\nc: &c [*b,*b,*b,*b,*b,*b,*b,*b]\nd: &d [*c,*c,*c,*c,*c,*c,*c,*c]\ne: [*d,*d,*d,*d,*d,*d,*d,*d]\n", 0},
	} {
		list, problems := ParseOutcomes([]byte(tc.text))
		if len(list) != tc.valid || len(problems) == 0 {
			t.Errorf("%s: %d entries, %q", name, len(list), problems)
		}
		if tc.text == "" {
			continue // a new file starts from nothing
		}
		if _, err := CloseOutcome([]byte(tc.text), "slow-build", "retired", "", ""); err == nil {
			t.Errorf("%s: edited a file that has to be repaired", name)
		}
	}
	// Reading never fails, and the fallback is read only when it is alone.
	for name, tc := range map[string]struct {
		files map[string]string
		path  string
		notes int
	}{
		"absent":   {map[string]string{"a": "x"}, OutcomesFile, 0},
		"fallback": {map[string]string{OtherOutcomesFile: outcomesText}, OtherOutcomesFile, 0},
		"both":     {map[string]string{OutcomesFile: outcomesText, OtherOutcomesFile: outcomesText}, OutcomesFile, 1},
		"broken":   {map[string]string{OutcomesFile: "outcomes: ["}, OutcomesFile, 1},
	} {
		x, _ := index(t, tc.files)
		if log := ReadOutcomes(x.view); log.Path != tc.path || len(log.Diagnostics) != tc.notes {
			t.Errorf("%s: %+v", name, log)
		}
	}
}

func TestOutcomeSelectionAndFindings(t *testing.T) {
	list, _ := ParseOutcomes([]byte(outcomesText))
	names := func(paths, components []string, limit int) (out []string, omitted int) {
		got, omitted := SelectOutcomes(list, paths, components, limit)
		for _, o := range got {
			out = append(out, o.ID)
		}
		return out, omitted
	}
	if got, _ := names([]string{"src/cache/a.go"}, nil, 3); !slices.Equal(got, []string{"stale-cache-1", "stale-cache-2"}) {
		t.Errorf("by path: %q", got)
	}
	if got, omitted := names([]string{"src/cache/a.go"}, nil, 1); !slices.Equal(got, []string{"stale-cache-1"}) || omitted != 1 {
		t.Errorf("limit: %q, %d omitted", got, omitted)
	}
	if got, _ := names([]string{"other.go"}, []string{"web"}, 3); !slices.Equal(got, []string{"stale-cache-1"}) {
		t.Errorf("by component, and never one that a check owns: %q", got)
	}
	codes := func(l OutcomeLog, today string) (out []string) {
		for _, f := range l.Findings(today) {
			out = append(out, f.Code+" "+f.Subject)
		}
		return out
	}
	if got := codes(OutcomeLog{Outcomes: list}, "2026-11-01"); !slices.Equal(got, []string{"recurring_outcome stale-cache"}) {
		t.Errorf("on the review date: %q", got)
	}
	if got := codes(OutcomeLog{Outcomes: list}, "2026-11-02"); !slices.Equal(got, []string{"outcome_review_due stale-cache-1", "recurring_outcome stale-cache"}) {
		t.Errorf("a day later: %q", got)
	}
	many := slices.Repeat([]Outcome{{ID: "a", Kind: "win", Status: "open"}}, MaxOpenOutcomes)
	if got := codes(OutcomeLog{Outcomes: many}, "2026-11-02"); len(got) != 0 {
		t.Errorf("at the limit: %q", got)
	}
	if got := codes(OutcomeLog{Outcomes: append(many, many[0])}, "2026-11-02"); len(got) != 1 || !strings.HasPrefix(got[0], "outcome_bloat") {
		t.Errorf("over the limit: %q", got)
	}
}
