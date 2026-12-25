package decisions

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/repoview"
)

func adr(id, status, extra string) string {
	return "---\nid: " + id + "\nstatus: " + status + "\n" + extra + "\n---\n# Decision " + id + "\n"
}

// index reads the fixture and requires that every record could be read.
func index(t *testing.T, files map[string]string) (*Index, []Record) {
	t.Helper()
	view, err := repoview.Working(write(t, files))
	if err != nil {
		t.Fatal(err)
	}
	result := Discover(view)
	if len(result.Diagnostics) > 0 {
		t.Fatalf("unreadable: %+v", result.Diagnostics)
	}
	return NewIndex(view, result.Records), result.Records
}

func findings(t *testing.T, files map[string]string) []string {
	t.Helper()
	x, _ := index(t, files)
	var out []string
	for _, f := range x.Consistency() {
		out = append(out, strings.TrimPrefix(f.Code, "decision_")+" "+f.Subject)
	}
	return out
}

func TestSupersedesKeepsListBoundaries(t *testing.T) {
	const partial = "0004: the layout of the page, not its data"
	for name, tc := range map[string]struct {
		extra string
		want  []string
	}{
		"scalar":           {"supersedes: 0004", []string{"0004"}},
		"comma":            {`supersedes: "0004, 0005"`, []string{"0004, 0005"}},
		"flow list":        {`supersedes: ["0004", "0005"]`, []string{"0004", "0005"}},
		"block list":       {"supersedes:\n  - 0004\n  - \"" + partial + "\"", []string{"0004", partial}},
		"empty list":       {"supersedes: []", nil},
		"empty":            {`supersedes: ""`, nil},
		"null":             {"supersedes:", nil},
		"odd superseded":   {"superseded_by: {a: b}", nil},
		"superseded twice": {"superseded_by: 1\nsuperseded-by: 2", nil},
	} {
		r := one(t, "docs/decisions/0009-x.md", adr("0009", "accepted", tc.extra))
		if !slices.Equal(r.replaces, tc.want) || r.Supersedes != strings.Join(tc.want, ", ") {
			t.Errorf("%s: %q, joined %q", name, r.replaces, r.Supersedes)
		}
	}
	for name, tc := range map[string]struct {
		body string
		want []string
	}{
		"inline list": {"**Supersedes:** [0004, 0005]", []string{"0004", "0005"}},
		"link":        {"**Supersedes:** [ADR 4](0004-a.md)", []string{"[ADR 4](0004-a.md)"}},
		"bullets":     {"**Supersedes:**\n- 0004\n- 0005", []string{"0004", "0005"}},
	} {
		r := one(t, SharedFile, "# Decisions\n\n## Nine\n\n**Status:** accepted\n"+tc.body+"\n")
		if !slices.Equal(r.replaces, tc.want) {
			t.Errorf("%s: %q", name, r.replaces)
		}
	}
}

func TestConsistency(t *testing.T) {
	const dir = "docs/decisions/"
	for name, tc := range map[string]struct {
		old, next string // records 0004 and 0009
		want      []string
	}{
		"conflict":          {adr("0004", "accepted", ""), adr("0009", "accepted", "supersedes: 0004"), []string{"supersession_conflict 0004"}},
		"list conflict":     {adr("0004", "Accepted (2026)", ""), adr("0009", "active", "supersedes: [ADR-4]"), []string{"supersession_conflict 0004"}},
		"path":              {adr("0004", "accepted", ""), adr("0009", "accepted", "supersedes: 0004-old.md"), []string{"supersession_conflict 0004"}},
		"repo path":         {adr("0004", "accepted", ""), adr("0009", "accepted", "supersedes: docs/decisions/0004-old.md"), []string{"supersession_conflict 0004"}},
		"link":              {adr("0004", "accepted", ""), adr("0009", "accepted", `supersedes: "[ADR 4](0004-old.md)"`), []string{"supersession_conflict 0004"}},
		"part, by prose":    {adr("0004", "accepted", ""), adr("0009", "accepted", `supersedes: ["0004: the layout, and nothing else"]`), nil},
		"part, by comma":    {adr("0004", "accepted", ""), adr("0009", "accepted", `supersedes: "0004, the layout only"`), nil},
		"prose":             {adr("0004", "accepted", ""), adr("0009", "accepted", "supersedes: the old layout"), nil},
		"none":              {adr("0004", "accepted", ""), adr("0009", "accepted", "supersedes: none"), nil},
		"superseded":        {adr("0004", "superseded by 0009", ""), adr("0009", "accepted", "supersedes: 0004"), nil},
		"amended":           {adr("0004", "accepted, amended by 0009", ""), adr("0009", "accepted", "supersedes: 0004"), nil},
		"deprecated":        {adr("0004", "deprecated", ""), adr("0009", "accepted", "supersedes: 0004"), nil},
		"no status":         {adr("0004", "", ""), adr("0009", "accepted", "supersedes: 0004"), nil},
		"still proposed":    {adr("0004", "accepted", ""), adr("0009", "proposed", "supersedes: 0004"), nil},
		"reverse only":      {adr("0004", "accepted", "superseded_by: 0009"), adr("0009", "accepted", ""), nil},
		"missing":           {adr("0004", "accepted", ""), adr("0009", "accepted", "supersedes: [0004, 0003]"), []string{"supersedes_missing 0009", "supersession_conflict 0004"}},
		"missing path":      {adr("0004", "accepted", ""), adr("0009", "accepted", "supersedes: gone.md"), []string{"supersedes_missing 0009"}},
		"missing, but over": {adr("0004", "accepted", ""), adr("0009", "superseded", "supersedes: 0003"), nil},
		"cycle":             {adr("0004", "accepted", "supersedes: 0009"), adr("0009", "accepted", "supersedes: 0004"), []string{"supersession_cycle 0004"}},
		"self":              {adr("0004", "accepted", "supersedes: 0004"), adr("0009", "accepted", ""), []string{"supersession_cycle 0004"}},
	} {
		got := findings(t, map[string]string{dir + "0004-old.md": tc.old, dir + "0009-new.md": tc.next})
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

func TestDuplicateNumbersAreNotAConflict(t *testing.T) {
	files := map[string]string{
		"docs/decisions/0004-a.md": adr("0004", "accepted", ""),
		"docs/decisions/0004-b.md": adr("0004", "accepted", ""),
		"docs/decisions/0009-n.md": adr("0009", "accepted", "supersedes: 0004"),
	}
	if got := findings(t, files); len(got) != 0 {
		t.Error(got)
	}
	// The path still says which one.
	files["docs/decisions/0009-n.md"] = adr("0009", "accepted", "supersedes: 0004-b.md")
	if got := findings(t, files); !slices.Equal(got, []string{"supersession_conflict 0004"}) {
		t.Error(got)
	}
}

func TestUnreadableRecordIsNotMissing(t *testing.T) {
	root := write(t, map[string]string{
		"docs/decisions/0004-old.md": "---\nid: 0004\nstatus: [a, b]\n---\n# Old\n",
		"docs/decisions/0009-new.md": adr("0009", "accepted", "supersedes: [0004, 0004-old.md]"),
	})
	view, err := repoview.Working(root)
	if err != nil {
		t.Fatal(err)
	}
	result := Discover(view)
	if len(result.Diagnostics) != 1 {
		t.Fatalf("%+v", result.Diagnostics)
	}
	if got := NewIndex(view, result.Records).Consistency(); len(got) != 0 {
		t.Error(got)
	}
	if err := os.Remove(filepath.Join(root, "docs/decisions/0004-old.md")); err != nil {
		t.Fatal(err)
	}
	if view, err = repoview.Working(root); err != nil {
		t.Fatal(err)
	}
	if got := NewIndex(view, Discover(view).Records).Consistency(); len(got) != 2 {
		t.Error(got)
	}
}

func TestSuccessorsAndReplaced(t *testing.T) {
	x, records := index(t, map[string]string{
		"docs/decisions/0004-a.md": adr("0004", "superseded", "superseded_by: \"0007, 0009\""),
		"docs/decisions/0005-b.md": adr("0005", "superseded in part by 0008", ""),
		"docs/decisions/0007-c.md": adr("0007", "accepted", ""),
		"docs/decisions/0008-d.md": adr("0008", "accepted", `supersedes: ["0004: the layout"]`),
		"docs/decisions/0009-e.md": adr("0009", "accepted", "supersedes: 0004"),
	})
	var names []string
	for _, r := range x.Successors(records[0]) {
		names = append(names, r.Name())
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"0007", "0008", "0009"}) {
		t.Error(names)
	}
	if !records[0].Replaced() || records[1].Replaced() || records[2].Replaced() {
		t.Error("only a full supersession replaces a record")
	}
}
