package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func loadRetirements(t *testing.T, root string, files map[string]string) (*ResolvedConfig, error) {
	t.Helper()
	dir := t.TempDir()
	files[ConfigFileName] = root
	for rel, text := range files {
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return Load(dir, LoadOptions{Mode: "ci", Offline: true})
}

func TestRetirementValidation(t *testing.T) {
	long := strings.Repeat("x", 161)
	for name, tc := range map[string]struct{ entry, want string }{
		"minimal":         {`{id: old, retired: Old, match: {literals: [old tool]}}`, ""},
		"complete":        {`{id: old, retired: Old, replaced_by: New, decision: docs/decisions/0002-x.md, match: {literals: [old tool], paths: ["old/**"], case_sensitive: true}, scopes: ["**/*.md"], allow: [README.md], mode: ratchet, review_after: "2027-06-01"}`, ""},
		"unicode":         {`{id: old, retired: Old, match: {literals: [日本語版]}}`, ""},
		"id":              {`{id: Old Tool, retired: Old, match: {literals: [old tool]}}`, "id of at most 64"},
		"no text":         {`{id: old, match: {literals: [old tool]}}`, "requires retired text"},
		"long text":       {`{id: old, retired: ` + long + `, match: {literals: [old tool]}}`, "limit 160"},
		"long successor":  {`{id: old, retired: Old, replaced_by: ` + long + long + `, match: {literals: [old tool]}}`, "limit 240"},
		"empty successor": {`{id: old, retired: Old, replaced_by: "-", match: {literals: [old tool]}}`, "letter or digit"},
		"excuses itself":  {`{id: old, retired: Old, replaced_by: The Old  Tool kit, match: {literals: [other, old tool]}}`, `holds the retired literal "old tool"`},
		"case only":       {`{id: old, retired: Github, replaced_by: GitHub, match: {literals: [Github]}}`, "case_sensitive: true if only capitals differ"},
		"case, sensitive": {`{id: old, retired: Github, replaced_by: GitHub, match: {literals: [Github], case_sensitive: true}}`, ""},
		"wide letters":    {`{id: old, retired: Old, replaced_by: WEIẞ neu, match: {literals: [weiß]}}`, "holds the retired literal"},
		"inside a word":   {`{id: old, retired: Old, replaced_by: old toolbox, match: {literals: [old tool]}}`, ""},
		"shorter name":    {`{id: old, retired: Old, replaced_by: tool, match: {literals: [old tool]}}`, ""},
		"no match":        {`{id: old, retired: Old, match: {}}`, "match.literals or match.paths"},
		"short":           {`{id: old, retired: Old, match: {literals: [" ab  "]}}`, "at least 4"},
		"punctuation":     {`{id: old, retired: Old, match: {literals: ["-----"]}}`, "at least 4"},
		"mode":            {`{id: old, retired: Old, mode: block, match: {literals: [old tool]}}`, "warn, ratchet, or enforce"},
		"date":            {`{id: old, retired: Old, review_after: soon, match: {literals: [old tool]}}`, "review_after"},
		"glob":            {`{id: old, retired: Old, match: {paths: ["../x"]}}`, "../x"},
		"decision":        {`{id: old, retired: Old, decision: ../0002.md, match: {literals: [old tool]}}`, "decision"},
		"unknown field":   {`{id: old, retired: Old, match: {regex: x}}`, "regex"},
		"duplicate":       {`{id: old, retired: Old, match: {literals: [old tool]}}, {id: old, retired: Old, match: {literals: [old tool]}}`, "duplicate"},
	} {
		_, err := loadRetirements(t, "schema_version: '1'\nretirements: ["+tc.entry+"]\n", map[string]string{})
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

func TestRetirementsInherit(t *testing.T) {
	const parent = `schema_version: '1'
retirements:
  - {id: a, retired: A, match: {literals: [tool a]}}
  - {id: b, retired: B, match: {literals: [tool b]}}
  - {id: c, retired: C, match: {literals: [tool c]}}
`
	const child = `schema_version: '1'
extends: ./parent.yaml
retirements:
  - {id: b, retired: B, mode: enforce, match: {literals: [tool b]}}
  - {id: d, retired: D, match: {literals: [tool d]}}
disable_retirements: [c]
`
	resolved, err := loadRetirements(t, child, map[string]string{"parent.yaml": parent})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range resolved.Effective.Retirements {
		got = append(got, r.ID+" "+r.EffectiveMode())
	}
	if !slices.Equal(got, []string{"a warn", "b enforce", "d warn"}) {
		t.Errorf("%q", got)
	}
}

func TestStalenessCheckIDIsReserved(t *testing.T) {
	_, err := loadRetirements(t, "schema_version: '1'\nchecks: [{id: waypost-staleness, command: 'true'}]\n", map[string]string{})
	if err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Errorf("%v", err)
	}
}

func TestWeakened(t *testing.T) {
	base := Retirement{ID: "old", Retired: "Old", Mode: "ratchet", Match: RetirementMatch{Literals: []string{"old tool"}, Paths: []string{"old/**"}}}
	for name, tc := range map[string]struct {
		change func(*Retirement)
		want   string
		same   bool
	}{
		"nothing":       {func(*Retirement) {}, "", true},
		"wording":       {func(r *Retirement) { r.Retired, r.Decision, r.ReviewAfter = "Older", "0002", "2027-01-01" }, "", true},
		"stricter":      {func(r *Retirement) { r.Mode = "enforce" }, "", false},
		"more literals": {func(r *Retirement) { r.Match.Literals = []string{"old tool", "older tool"} }, "", false},
		"wider":         {func(r *Retirement) { r.Scopes = append(GuidanceGlobs(), "docs/**") }, "", false},
		"mode":          {func(r *Retirement) { r.Mode = "" }, "lowers mode from ratchet to warn", false},
		"literal":       {func(r *Retirement) { r.Match.Literals = []string{"older tool"} }, "drops a literal", false},
		"path":          {func(r *Retirement) { r.Match.Paths = nil }, "drops a path", false},
		"case":          {func(r *Retirement) { r.Match.CaseSensitive = true }, "becomes case sensitive", false},
		"scope":         {func(r *Retirement) { r.Scopes = []string{"AGENTS.md"} }, "narrows scopes", false},
		"allow":         {func(r *Retirement) { r.Allow = []string{"AGENTS.md"} }, "widens allow", false},
		"new excuse":    {func(r *Retirement) { r.ReplacedBy = "the" }, "excuses more text through replaced_by", false},
	} {
		next := base
		tc.change(&next)
		if got := base.Weakened(next); got != tc.want || base.SameMatch(next) != tc.same {
			t.Errorf("%s: %q, same %t", name, got, base.SameMatch(next))
		}
	}
}

func TestWeakenedByReplacement(t *testing.T) {
	const wider = "excuses more text through replaced_by"
	for name, tc := range map[string]struct {
		old, next      string
		oldCase, cased bool
		want           string
	}{
		"same":           {"New Tool", "New Tool", false, false, ""},
		"spelling":       {"New Tool", "new  tool", false, false, ""},
		"removed":        {"New Tool", "", false, false, ""},
		"longer":         {"New Tool", "New Tool 2", false, false, ""},
		"shorter":        {"New Tool", "New", false, false, wider},
		"part of a word": {"New Tool", "New Toolbox", false, false, wider},
		"other":          {"New Tool", "the", false, false, wider},
		"case":           {"GitHub", "github", true, true, wider},
		"case, dropped":  {"GitHub", "GitHub", true, false, wider},
	} {
		old := Retirement{ID: "old", Mode: "enforce", ReplacedBy: tc.old, Match: RetirementMatch{Literals: []string{"old tool"}, CaseSensitive: tc.oldCase}}
		next := old
		next.ReplacedBy, next.Match.CaseSensitive = tc.next, tc.cased
		if got := old.Weakened(next); got != tc.want {
			t.Errorf("%s: %q", name, got)
		}
	}
	// A path has no text to excuse.
	old := Retirement{ID: "old", Mode: "enforce", Match: RetirementMatch{Paths: []string{"old/**"}}}
	next := old
	next.ReplacedBy = "New"
	if got := old.Weakened(next); got != "" {
		t.Errorf("paths only: %q", got)
	}
}
