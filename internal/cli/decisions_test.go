package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/decisions"
)

// decisionFixture commits a small project, then changes the api component.
func decisionFixture(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	mustGit(t, dir, "init", "-b", "main")
	mustWriteFile(t, filepath.Join(dir, ".waypost.yaml"), `schema_version: '1'
policy: {max_context_items: 3}
components: [{id: api, root: api}, {id: web, root: web}]
`)
	mustWriteFile(t, filepath.Join(dir, "api/a.go"), "package api\n")
	for rel, content := range files {
		mustWriteFile(t, filepath.Join(dir, rel), content)
	}
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-m", "init")
	mustWriteFile(t, filepath.Join(dir, "api/a.go"), "package api\n// changed\n")
	return dir
}

func decisionFile(id, status, scope, extra string) string {
	return fmt.Sprintf("---\nid: %s\nstatus: %s\nscope: %s\n%s\n---\n# Title %s\n", id, status, scope, extra, id)
}

func recordIDs(records []decisions.Record) (out []string) {
	for _, r := range records {
		out = append(out, r.ID)
	}
	return out
}

func decodeJSON[T any](t *testing.T, raw []byte) (out T) {
	t.Helper()
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	return out
}

func TestContextWithoutDecisionsIsUnchanged(t *testing.T) {
	dir := decisionFixture(t, map[string]string{"docs/decisions/README.md": "# Index\n"})
	for _, args := range [][]string{{"context"}, {"context", "--changed"}} {
		for _, format := range []string{"json", "text"} {
			out := command(t, 0, append(args, "--dir", dir, "--format", format)...)
			if format == "text" && bytes.Contains(out, []byte("Decision")) {
				t.Errorf("%v mentions decisions: %s", args, out)
			}
			if format == "json" {
				for key := range decodeJSON[map[string]any](t, out) {
					if strings.Contains(key, "decision") {
						t.Errorf("%v has key %s", args, key)
					}
				}
			}
		}
	}
	empty := command(t, 0, "decisions", "--dir", dir, "--format", "json")
	if !bytes.Contains(empty, []byte(`"decisions": []`)) {
		t.Errorf("empty list: %s", empty)
	}
	if out := string(command(t, 0, "decisions", "--dir", dir)); !strings.Contains(out, "They are optional") {
		t.Errorf("empty text: %s", out)
	}
}

func TestDecisionsReachContext(t *testing.T) {
	dir := decisionFixture(t, map[string]string{
		"docs/decisions/1.md": decisionFile("D-1", "accepted", "web", "lens: UX"),
		"docs/decisions/2.md": decisionFile("D-2", "superseded", "api", "lens: ux"),
		"docs/decisions/3.md": decisionFile("D-3", "accepted", "", "learned: shared"),
		"adr/4.md":            decisionFile("D-4", "settled", "api/**", "reopen_when: \"load <doubles>\"\nlearned: \"one\\e[31m two\""),
		"adr/5.md":            "# Undecided\n",
		"adr/6.md":            "---\nstatus: [\n---\n# Broken\n",
	})

	full := decodeJSON[ContextOutput](t, command(t, 0, "context", "--dir", dir, "--format", "json"))
	if got := recordIDs(full.Decisions); !slices.Equal(got, []string{"D-1", "D-3", "D-4"}) || full.DecisionsOmitted != 1 {
		t.Errorf("context: %q, omitted %d", got, full.DecisionsOmitted)
	}
	changed := changedState(t, dir, "HEAD")
	if got := recordIDs(changed.Decisions); !slices.Equal(got, []string{"D-4", "D-3", ""}) || changed.Omitted["decisions"] != 0 {
		t.Errorf("changed: %q, omitted %v", got, changed.Omitted)
	}
	for name, gaps := range map[string][]string{"context": full.CoverageGaps, "changed": changed.CoverageGaps} {
		if !slices.ContainsFunc(gaps, func(gap string) bool { return strings.Contains(gap, `"adr/6.md": invalid frontmatter`) }) {
			t.Errorf("%s hides the malformed file: %q", name, gaps)
		}
	}

	text := string(command(t, 0, "context", "--dir", dir))
	for _, want := range []string{"Decisions (3 shown, +1 more):", "  - D-1 Title D-1 (accepted) docs/decisions/1.md", "      lens: UX", "load &lt;doubles&gt;", "adr/6.md"} {
		if !strings.Contains(text, want) {
			t.Errorf("context text lacks %q:\n%s", want, text)
		}
	}
	text = string(command(t, 0, "context", "--changed", "--dir", dir))
	for _, want := range []string{"Decision D-4 Title D-4 (settled) adr/4.md\n  reopen when: load &lt;doubles&gt;\n  learned: one", "Decision Undecided (status not recorded) adr/5.md\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("changed text lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "\x1b") || strings.Contains(text, "D-1") || strings.Contains(text, "D-2") {
		t.Errorf("changed text leaked control bytes or unrelated records:\n%q", text)
	}
}

func TestChangedDecisionsStayBounded(t *testing.T) {
	files := map[string]string{"docs/decisions/global.md": decisionFile("A-0", "accepted", "", "")}
	long := strings.Repeat("<é>", 400)
	for i := range 12 {
		files[fmt.Sprintf("docs/decisions/%02d.md", i)] = decisionFile(fmt.Sprintf("D-%02d", i), "accepted", "[api"+strings.Repeat(", "+strings.Repeat("<", 200), 20)+"]",
			fmt.Sprintf("title: %q\nreopen_when: %q\nlearned: %q", long, long, long))
	}
	dir := decisionFixture(t, files)
	raw := command(t, 0, "context", "--changed", "--dir", dir, "--format", "json")
	out := decodeJSON[ContextChanged](t, raw)
	if len(raw) > changedContextBytes || len(out.Decisions) == 0 || len(out.Decisions)+out.Omitted["decisions"] != 13 || out.Decisions[0].ID != "D-00" {
		t.Fatalf("%d bytes, kept %q, omitted %v", len(raw), recordIDs(out.Decisions), out.Omitted)
	}

	files = map[string]string{}
	for i := range 10 {
		files[fmt.Sprintf("adr/%d.md", i)] = decisionFile(fmt.Sprintf("D-%d", i), "accepted", "api", "")
	}
	out = changedState(t, decisionFixture(t, files), "HEAD")
	if len(out.Decisions) != maxChangedDecisions || out.Omitted["decisions"] != 2 {
		t.Fatalf("kept %q, omitted %v", recordIDs(out.Decisions), out.Omitted)
	}
}

func TestDecisionsCommand(t *testing.T) {
	dir := decisionFixture(t, map[string]string{
		"adr/1.md": decisionFile("D_1", "accepted", "api", "lens: Security\ndate: 2026-12-01\nsupersedes: D-0\nreopen_when: a\nlearned: b"),
		"adr/2.md": decisionFile("D-2", "Superseded by D_1", "", "lens: security"),
		"adr/3.md": decisionFile("D-3", "proposed", "", "lens: ux"),
		"adr/4.md": "---\nid: 4\n",
	})
	list := func(args ...string) DecisionsOutput {
		t.Helper()
		return decodeJSON[DecisionsOutput](t, command(t, 0, append([]string{"decisions", "--dir", dir, "--format", "json"}, args...)...))
	}
	for _, tc := range []struct {
		args   []string
		want   []string
		hidden int
	}{
		{nil, []string{"D-3", "D_1"}, 1},
		{[]string{"--all"}, []string{"D-2", "D-3", "D_1"}, 0},
		{[]string{"--lens", "SECURITY"}, []string{"D_1"}, 1},
		{[]string{"--lens", "SECURITY", "--all"}, []string{"D-2", "D_1"}, 0},
		{[]string{"--lens", "none"}, nil, 0},
	} {
		got := list(tc.args...)
		if !slices.Equal(recordIDs(got.Decisions), tc.want) || got.SupersededOmitted != tc.hidden || len(got.Diagnostics) != 1 || got.SchemaVersion != "1" {
			t.Errorf("%v: %+v", tc.args, got)
		}
	}

	const details = "date: 2026-12-01\n  - lens: Security\n  - scope: api\n  - supersedes: D-0\n  - reopen when: a\n  - learned: b\n"
	text := string(command(t, 0, "decisions", "--dir", dir))
	markdown := string(command(t, 0, "decisions", "--dir", dir, "--format", "markdown"))
	for out, want := range map[string]string{
		text:     "- D_1 Title D_1 (accepted) adr/1.md\n  - " + details,
		markdown: "- D\\_1 Title D\\_1 (accepted) adr/1.md\n  - " + details,
	} {
		if !strings.Contains(out, want) || !strings.Contains(out, "1 superseded not shown") || !strings.Contains(out, "no closing ---") {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.HasPrefix(text, "#") || !strings.HasPrefix(markdown, "## Waypost decisions\n") {
		t.Errorf("headings: %q, %q", text[:20], markdown[:20])
	}

	// A commit ignores later edits, and a broken policy does not hide records.
	mustWriteFile(t, filepath.Join(dir, "adr/5.md"), "# Later\n")
	mustWriteFile(t, filepath.Join(dir, ".waypost.yaml"), "broken: [")
	if got := list("--ref", "HEAD"); len(got.Decisions) != 2 || got.Snapshot.Kind != "commit" {
		t.Errorf("ref: %+v", got)
	}
	if got := list(); len(got.Decisions) != 3 {
		t.Errorf("worktree: %+v", got)
	}

	command(t, 1, "decisions", "--dir", dir, "--format", "yaml")
	command(t, 1, "decisions", "--dir", dir, "extra")
	command(t, 1, "decisions", "--dir", dir, "--ref", "missing")
	if out := string(command(t, 0, "help")); !strings.Contains(out, "waypost decisions [--ref <ref>] [--lens <name>] [--all]") {
		t.Error("help omits decisions")
	}
}
