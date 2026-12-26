package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/outdated"
	"gopkg.in/yaml.v3"
)

const retiredEntries = `retirements:
  - {id: elsewhere, retired: Old web kit, scopes: ["web/**"], match: {literals: [old web kit]}}
  - {id: old-tool, retired: Old Tool, replaced_by: New Tool, decision: '0002', match: {literals: [old tool]}}
  - {id: old-api, retired: Old API, scopes: ["api/**"], mode: enforce, match: {literals: [old api]}}
`

func retirementFixture(t *testing.T, entries string, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	mustGit(t, dir, "init", "-b", "main")
	mustWriteFile(t, filepath.Join(dir, ".waypost.yaml"), "schema_version: '1'\ncomponents: [{id: api, root: api}, {id: web, root: web}]\n"+entries)
	mustWriteFile(t, filepath.Join(dir, "api/a.go"), "package api\n")
	mustWriteFile(t, filepath.Join(dir, "docs/decisions/0002-tool.md"), decisionFile("'0002'", "accepted", "[web]", ""))
	for rel, content := range files {
		mustWriteFile(t, filepath.Join(dir, rel), content)
	}
	command(t, 0, "sync", "--apply", "--dir", dir)
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-m", "init")
	return dir
}

func noteIDs(notes []retirementNote) (out []string) {
	for _, n := range notes {
		out = append(out, n.ID)
	}
	return out
}

func TestContextNamesRetirements(t *testing.T) {
	dir := retirementFixture(t, retiredEntries, nil)

	full := decodeJSON[ContextOutput](t, command(t, 0, "context", "--dir", dir, "--format", "json"))
	if got := noteIDs(full.Retirements); !slices.Equal(got, []string{"elsewhere", "old-tool", "old-api"}) {
		t.Errorf("context: %q", got)
	}
	clean := decodeJSON[ContextChanged](t, command(t, 0, "context", "--changed", "--dir", dir, "--format", "json"))
	if got := noteIDs(clean.Retirements); len(got) != 3 || !slices.Contains(clean.SelectedChecks, config.StalenessCheckID) {
		t.Errorf("without changes: %q, checks %q", got, clean.SelectedChecks)
	}
	mustWriteFile(t, filepath.Join(dir, "api/a.go"), "package api\n// changed\n")
	changed := decodeJSON[ContextChanged](t, command(t, 0, "context", "--changed", "--dir", dir, "--format", "json"))
	if got := noteIDs(changed.Retirements); !slices.Equal(got, []string{"old-api", "old-tool"}) || changed.Omitted["retirements"] != 0 {
		t.Errorf("scoped first, others left out: %q, omitted %v", got, changed.Omitted)
	}
	for _, args := range [][]string{{"context"}, {"context", "--changed"}, {"review"}} {
		out := command(t, 0, append(args, "--dir", dir)...)
		if !bytes.Contains(out, []byte("old-tool: Old Tool is retired, use New Tool (decision 0002)")) {
			t.Errorf("%v: %s", args, out)
		}
	}
}

func TestContextWithoutRetirementsIsUnchanged(t *testing.T) {
	dir := retirementFixture(t, "", nil)
	mustWriteFile(t, filepath.Join(dir, "api/a.go"), "package api\n// changed\n")
	for _, args := range [][]string{{"context"}, {"context", "--changed"}, {"review"}, {"doctor"}, {"outdated", "--offline"}} {
		out := bytes.ToLower(command(t, 0, append(args, "--dir", dir, "--format", "json")...))
		for _, word := range []string{"retire", "stale_ref", "staleness"} {
			if bytes.Contains(out, []byte(word)) {
				t.Errorf("%v mentions %s: %s", args, word, out)
			}
		}
	}
}

func TestRetirementNotesAreBounded(t *testing.T) {
	var many, long []config.Retirement
	for n := range 12 {
		many = append(many, config.Retirement{ID: fmt.Sprintf("r-%d", n), Retired: "Old"})
		long = append(long, config.Retirement{ID: fmt.Sprintf("r-%d", n), Retired: strings.Repeat("o", 160), ReplacedBy: strings.Repeat("n", 240)})
	}
	if notes, omitted := retirementNotes(&config.Config{Retirements: many}, nil); len(notes) != maxRetirementNotes || omitted != 4 {
		t.Errorf("%d shown, %d omitted", len(notes), omitted)
	}
	notes, omitted := retirementNotes(&config.Config{Retirements: long}, nil)
	if raw, _ := json.Marshal(notes); len(raw) > retirementBytes || len(notes) == 0 || len(notes)+omitted != 12 {
		t.Errorf("%d bytes, %d shown, %d omitted", len(raw), len(notes), omitted)
	}
	// Decisions go first when the context is too long, then retirements.
	r := ContextChanged{Omitted: make(map[string]int)}
	for range 12 {
		r.Invariants = append(r.Invariants, contextRule{"rule", strings.Repeat("s", 1250)})
	}
	r.Retirements = notes
	for range 2 {
		r.Reuse = nil
		r.CoverageGaps = append(r.CoverageGaps, strings.Repeat("g", 190))
	}
	r.bound()
	if raw, _ := json.Marshal(r); len(raw) > changedContextBytes || r.Omitted["retirements"] == 0 || r.Omitted["invariants"] != 0 {
		t.Errorf("%d bytes, omitted %v", len(raw), r.Omitted)
	}
}

func TestReviewNamesTouchedStaleReferences(t *testing.T) {
	dir := retirementFixture(t, retiredEntries, map[string]string{".agents/old.md": "old tool\n"})
	mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), "Run old tool.\n")
	out := decodeJSON[ReviewOutput](t, command(t, 0, "review", "--dir", dir, "--format", "json"))
	for _, reason := range out.Reasons {
		if reason.Code == "stale_reference" {
			if !slices.Equal(reason.Items, []string{"retired_reference AGENTS.md:1 old-tool"}) {
				t.Errorf("%q", reason.Items)
			}
			return
		}
	}
	t.Errorf("no stale_reference in %+v", out.Reasons)
}

func TestReviewNamesEveryNewRetiredPath(t *testing.T) {
	const entries = `retirements:
  - {id: old-api, retired: Old API, mode: enforce, match: {paths: ["api/*.old"]}}
`
	dir := retirementFixture(t, entries, map[string]string{"api/a.old": "x\n"})
	mustWriteFile(t, filepath.Join(dir, "api/z.old"), "x\n")
	out := decodeJSON[ReviewOutput](t, command(t, 0, "review", "--dir", dir, "--format", "json"))
	for _, reason := range out.Reasons {
		if reason.Code == "stale_reference" && slices.Equal(reason.Items, []string{"retired_path api/z.old old-api"}) && out.Tier != "none" {
			return
		}
	}
	t.Errorf("tier %s, %+v", out.Tier, out.Reasons)
}

func TestDoctorAndOutdatedReportStaleReferences(t *testing.T) {
	const entries = `retirements:
  - {id: old-tool, retired: Old Tool, replaced_by: New Tool, review_after: '2026-01-01', match: {literals: [old tool]}}
`
	dir := retirementFixture(t, entries, map[string]string{
		"AGENTS.md":                    "Run old tool. Follow ADR-0001.\n",
		"docs/decisions/0001-first.md": decisionFile("'0001'", "superseded", "[web]", ""),
		"docs/decisions/0003-next.md":  decisionFile("'0003'", "accepted", "[web]", "supersedes: ['0002', '0001']"),
	})
	report := decodeJSON[doctorReport](t, command(t, 0, "doctor", "--dir", dir, "--format", "json"))
	codes := make(map[string]string)
	for _, item := range report.Items {
		codes[item.Code] = item.Status + " " + item.Message
	}
	for code, want := range map[string]string{
		"retirements": "WARN 1 declared, 0 blocking, 4 current findings", "retired_reference": "WARN AGENTS.md:1 mentions Old Tool",
		"superseded_decision_cited": "superseded by 0003", "decision_supersession_conflict": "0003 supersedes it", "retirement_review_due": "2026-01-01",
	} {
		if !strings.Contains(codes[code], want) {
			t.Errorf("%s: %q, want %q", code, codes[code], want)
		}
	}
	found := decodeJSON[outdated.Report](t, command(t, 0, "outdated", "--offline", "--dir", dir, "--format", "json"))
	if len(found.StaleReferences) != 3 || len(found.ExpiredCrutches) != 1 || found.ExpiredCrutches[0].Kind != "retirement" {
		t.Errorf("%+v, %+v", found.StaleReferences, found.ExpiredCrutches)
	}
	if text := command(t, 0, "outdated", "--offline", "--dir", dir); !bytes.Contains(text, []byte("retired_reference AGENTS.md mentions")) || bytes.Contains(text, []byte("No findings")) {
		t.Errorf("%s", text)
	}

	mustWriteFile(t, filepath.Join(dir, ".waypost.yaml"), "schema_version: '1'\n"+strings.Replace(entries, "review_after: '2026-01-01'", "mode: enforce", 1))
	command(t, 0, "sync", "--apply", "--dir", dir)
	if out := command(t, 1, "doctor", "--dir", dir); !bytes.Contains(out, []byte("FAIL [retired_reference]")) {
		t.Errorf("enforce fails: %s", out)
	}
}

func TestRetirementSchemaConformance(t *testing.T) {
	raw, err := os.ReadFile("../../schemas/waypost.v1.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	for text, valid := range map[string]bool{
		retiredEntries: true,
		"retirements: [{id: a, retired: A, match: {paths: ['old/**']}, mode: ratchet, allow: [b], review_after: '2027-01-01'}]\ndisable_retirements: [b]": true,
		"retirements: [{id: a, retired: A, match: {}}]":                                false,
		"retirements: [{id: a, match: {literals: [old tool]}}]":                        false,
		"retirements: [{id: a, retired: A, match: {literals: [abc]}}]":                 false,
		"retirements: [{id: a, retired: A, match: {literals: [old tool]}, mode: off}]": false,
		"retirements: [{id: a, retired: A, match: {regex: x}}]":                        false,
	} {
		var value map[string]any
		if err := yaml.Unmarshal([]byte("schema_version: '1'\n"+text), &value); err != nil {
			t.Fatal(err)
		}
		if errs := validateAgainstSchema(schema, value, ""); (len(errs) == 0) != valid {
			t.Errorf("%s: %q", text, errs)
		}
	}
}

func TestHistoryListsRetirementChanges(t *testing.T) {
	dir := retirementFixture(t, retiredEntries, nil)
	mustWriteFile(t, filepath.Join(dir, ".waypost.yaml"), "schema_version: '1'\ncomponents: [{id: api, root: api}, {id: web, root: web}]\n")
	command(t, 0, "sync", "--apply", "--dir", dir)
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-m", "drop retirements")
	for name, args := range map[string][]string{"history": {"history"}, "spec": {"spec", "--ref", "HEAD", "--history"}} {
		raw := command(t, 0, append(args, "--dir", dir, "--format", "json")...)
		if !bytes.Contains(raw, []byte(`"kind":"retirement"`)) && !bytes.Contains(raw, []byte(`"kind": "retirement"`)) {
			t.Errorf("%s does not list the change: %s", name, raw)
		}
		schema := loadJSONSchema(t, filepath.Join("..", "..", "schemas", name+".v1.schema.json"))
		if problems := validateAgainstSchema(schema, decodeJSON[any](t, raw), ""); len(problems) > 0 {
			t.Errorf("%s: %q", name, problems)
		}
	}
}

// The schema and the loader must agree on every text rule that a schema can hold.
func TestRetirementTextRulesMatchTheSchema(t *testing.T) {
	schema := loadJSONSchema(t, "../../schemas/waypost.v1.schema.json")
	entry := func(field, text string) map[string]any {
		r := map[string]any{"id": "a", "retired": "A", "match": map[string]any{"literals": []any{"old tool"}}}
		if field == "literal" {
			r["match"] = map[string]any{"literals": []any{text}}
		} else {
			r[field] = text
		}
		return map[string]any{"schema_version": "1", "retirements": []any{r}}
	}
	for _, tc := range []struct {
		field, text string
		valid       bool
	}{
		{"literal", "jest", true}, {"literal", "a bc", true}, {"literal", "ab c", true}, {"literal", "a  b\tc", true}, {"literal", " jest ", true}, {"literal", "--x-", true},
		{"literal", "日本語版", true}, {"literal", "-- ٣", true}, {"literal", "a b", false}, {"literal", "a    b", false}, {"literal", " ab  ", false}, {"literal", "abc   ", false},
		{"literal", "  \n abc", false}, {"literal", "    ", false}, {"literal", "", false}, {"literal", "-----", false}, {"literal", "— — —", false}, {"literal", "////", false}, {"literal", "____", false},
		{"retired", "A", true}, {"retired", "", false}, {"retired", "--", false}, {"replaced_by", "", true}, {"replaced_by", "B", true}, {"replaced_by", "→", false},
		{"decision", "", true}, {"decision", "0002", true}, {"decision", "-", false},
	} {
		value := entry(tc.field, tc.text)
		raw, err := yaml.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		mustWriteFile(t, filepath.Join(dir, ".waypost.yaml"), string(raw))
		_, err = config.Load(dir, config.LoadOptions{Mode: "ci", Offline: true})
		problems := validateAgainstSchema(schema, value, "")
		if (err == nil) != tc.valid || (len(problems) == 0) != tc.valid {
			t.Errorf("%s %q: loader %v, schema %q, want valid %t", tc.field, tc.text, err, problems, tc.valid)
		}
	}
}
