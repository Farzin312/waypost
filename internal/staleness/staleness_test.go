package staleness

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/repoview"
)

var today = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

func tree(t *testing.T, files map[string]string) *repoview.View {
	t.Helper()
	root := t.TempDir()
	for rel, text := range files {
		name := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	view, err := repoview.Working(root)
	if err != nil {
		t.Fatal(err)
	}
	return view
}

func retired(literals ...string) config.Retirement {
	return config.Retirement{ID: "old-tool", Retired: "Old Tool", ReplacedBy: "New Tool", Match: config.RetirementMatch{Literals: literals}}
}

func codes(r Report) []string {
	var out []string
	for _, f := range r.Findings {
		name := f.Code
		if f.Blocking {
			name += "!"
		}
		out = append(out, name+" "+f.Path)
	}
	return out
}

func TestMentions(t *testing.T) {
	for name, tc := range map[string]struct {
		text  string
		lines []int
	}{
		"plain":                 {"Run Old Tool.\n", []int{1}},
		"case":                  {"Run OLD TOOL.\n", []int{1}},
		"across lines":          {"one\ntwo run old\n  tool here\n", []int{2}},
		"across a quote":        {"> run old\n> tool here\n", []int{1}},
		"part of a word":        {"Run old toolbox, bold tool and old tool_x.\n", nil},
		"unicode part":          {"Run éold tool and old toolé.\n", nil},
		"punctuation":           {"(old tool), `old tool`: old tool's\n", []int{1, 1, 1}},
		"replacement named":     {"Use New Tool, never\nOld Tool.\n", nil},
		"replacement elsewhere": {"Use New Tool.\n\nRun Old Tool.\n", []int{3}},
		"replacement in a word": {"Use New Toolbox, not Old Tool.\n", []int{1}},
		"other list item":       {"- Use New Tool.\n- Run Old Tool.\n", []int{2}},
		"list item wraps":       {"- Run Old Tool\n  or New Tool.\n", nil},
		"other table row":       {"| a | b |\n| New Tool | x |\n| Old Tool | y |\n", []int{3}},
		"heading":               {"# New Tool\nRun Old Tool.\n", []int{2}},
		"marker":                {"Run Old Tool. <!-- waypost:retired old-tool -->\n", nil},
		"marker, tight":         {"Run Old Tool. <!--waypost:retired other, old-tool-->\n", nil},
		"marker above item":     {"<!-- waypost:retired old-tool -->\n- Run Old Tool.\n- Old Tool.\n", []int{3}},
		"marker above block":    {"<!-- waypost:retired old-tool -->\n\nRun Old Tool.\n\nOld Tool.\n", []int{5}},
		"marker above heading":  {"<!-- waypost:retired old-tool -->\n## Old Tool\n\nOld Tool.\n", []int{4}},
		"marker below prose":    {"Run Old Tool.\n<!-- waypost:retired old-tool -->\n- Run Old Tool.\n- Old Tool.\n", []int{1, 4}},
		"marker between items":  {"- Run Old Tool.\n  <!-- waypost:retired old-tool -->\n- Run Old Tool.\n", []int{1}},
		"plain comment":         {"Run old\n<!-- note -->\nNew Tool.\n", nil},
		"text between comments": {"<!-- waypost:retired old-tool --> X <!-- note -->\n- Run Old Tool.\n", []int{2}},
		"long comment end":      {"<!-- waypost:retired old-tool ---> X <!-- note -->\n- Run Old Tool.\n", []int{2}},
		"two comments":          {"<!-- waypost:retired old-tool --> <!-- note -->\n- Run Old Tool.\n- Old Tool.\n", []int{3}},
		"other marker":          {"Run Old Tool. <!-- waypost:retired old-tool-two -->\n", []int{1}},
		"code":                  {"```sh\nold tool --x\n\n# old tool\n```\n", []int{2, 4}},
		"windows":               {"a\r\n\r\nrun old\r\ntool\r\n", []int{3}},
	} {
		got := compile(retired("old tool")).hits("AGENTS.md", newFile([]byte(tc.text)))
		if !slices.Equal(got, tc.lines) {
			t.Errorf("%s: lines %v, want %v", name, got, tc.lines)
		}
	}
}

func TestLiteralOptions(t *testing.T) {
	r := retired("tool", "old tool")
	if got := compile(r).hits("a.md", newFile([]byte("old tool, tool"))); len(got) != 2 {
		t.Errorf("overlapping literals count once: %v", got)
	}
	r = retired("OldTool")
	r.Match.CaseSensitive = true
	if got := compile(r).hits("a.md", newFile([]byte("oldtool OldTool"))); len(got) != 1 {
		t.Errorf("case sensitive: %v", got)
	}
	// Dotted capital I changes length in lower case, which must not move lines.
	if got := compile(retired("old tool")).hits("a.md", newFile([]byte("İİİİ\nx old tool"))); !slices.Equal(got, []int{2}) {
		t.Errorf("offsets: %v", got)
	}
	// So can a match: the capital takes three bytes and the small letter two.
	if got := compile(retired("weiß")).hits("a.md", newFile([]byte("ẞẞẞẞ\nx WEIẞ\ny weiß"))); !slices.Equal(got, []int{2, 3}) {
		t.Errorf("letters of two widths: %v", got)
	}
	if got := compile(retired("ΟΔΟΣ")).hits("a.md", newFile([]byte("οδος"))); len(got) != 1 {
		t.Errorf("final sigma: %v", got)
	}
	r = retired("Github")
	r.ReplacedBy, r.Match.CaseSensitive = "GitHub", true
	if got := compile(r).hits("a.md", newFile([]byte("Github\n\nGithub, now GitHub\n\nGithub, not github"))); !slices.Equal(got, []int{1, 5}) {
		t.Errorf("the replacement follows the case rule too: %v", got)
	}
	r = retired("Old Kit")
	r.ReplacedBy = "Kit"
	if got := compile(r).hits("a.md", newFile([]byte("Use Old Kit.\n\nUse Kit, not Old Kit."))); !slices.Equal(got, []int{1}) {
		t.Errorf("a replacement inside the old name is no excuse: %v", got)
	}
	// Records are judged alone.
	if got := compile(retired("old tool")).hits("a.json", newFile([]byte("{\"a\": \"new tool\",\n\"b\": \"old tool\"}"))); !slices.Equal(got, []int{2}) {
		t.Errorf("json: %v", got)
	}
	r = retired("old tool")
	r.ReplacedBy = ""
	if got := compile(r).hits("a.md", newFile([]byte("old tool"))); len(got) != 1 {
		t.Errorf("no replacement: %v", got)
	}
}

func TestScopeAndExclusions(t *testing.T) {
	files := map[string]string{"big.md": "old tool " + strings.Repeat("x", maxBlockingFileBytes)}
	for _, rel := range []string{"AGENTS.md", "GEMINI.md", ".agents/skills/build/SKILL.md", "README.md", "docs/decisions/0001-a.md", "docs/adr.md", "adr/1.md",
		"design/decisions.md", "CHANGELOG.md", "packages/a/CHANGELOG", "docs/archive/a.md", "db/migrations/1.sql", "vendor/a.md", "yarn.lock", "dist/a.js", "keep/a.md"} {
		files[rel] = "old tool\n"
	}
	files["gen.go"] = "// Code generated by x. DO NOT EDIT.\n// old tool\n"
	files["image.txt"] = "\x00old tool"
	files["huge.png"] = strings.Repeat("x", maxBlockingFileBytes+1)
	view := tree(t, files)

	if got := codes(Inspect(Input{View: view, Retirements: []config.Retirement{retired("old tool")}, Now: today})); !slices.Equal(got, []string{
		"retired_reference .agents/skills/build/SKILL.md", "retired_reference AGENTS.md", "retired_reference GEMINI.md"}) {
		t.Errorf("default scope: %q", got)
	}
	r := retired("old tool")
	r.Scopes, r.Allow, r.Mode = []string{"**"}, []string{"keep/**"}, "enforce"
	report := Inspect(Input{View: view, Retirements: []config.Retirement{r}, Now: today})
	if got := codes(report); !slices.Equal(got, []string{"retired_reference! .agents/skills/build/SKILL.md", "retired_reference! AGENTS.md",
		"retired_reference! GEMINI.md", "retired_reference! README.md", "retirement_scan_skipped! big.md", "retired_reference! docs/adr.md"}) {
		t.Errorf("whole repository: %q", got)
	}
	if message := report.Findings[4].Message; strings.Contains(message, "huge.png") || !strings.Contains(message, "a blocking retirement covers it") {
		t.Errorf("media are not named: %s", message)
	}
	r.Mode = "warn"
	if got := codes(Inspect(Input{View: view, Retirements: []config.Retirement{r}, Now: today})); !slices.Contains(got, "retirement_scan_skipped big.md") {
		t.Errorf("a warning only advises: %q", got)
	}
}

// The shared limit is 64 MiB. Neither binary files nor the text that a warning
// searches may use up what a blocking rule needs.
func TestWarningsCannotStarveABlockingRule(t *testing.T) {
	files := map[string]string{"AGENTS.md": "old tool\n"}
	for n := range 66 {
		files[fmt.Sprintf("A/%d.bytes", n)] = "\x00" + strings.Repeat("x", maxFileBytes-1)
	}
	view := tree(t, files)
	first, second := retired("something else"), retired("old tool")
	first.ID, first.Scopes, second.Mode = "first", []string{"**"}, "enforce"
	if got := Inspect(Input{View: view, Retirements: []config.Retirement{first, second}, Now: today}); !slices.Equal(codes(got), []string{"retired_reference! AGENTS.md"}) || got.Files != 1 {
		t.Errorf("binary files: %q, %d files", codes(got), got.Files)
	}
	for n := range 66 {
		if err := os.WriteFile(filepath.Join(view.Repo, fmt.Sprintf("A/%d.bytes", n)), []byte(strings.Repeat("x", maxFileBytes)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := codes(Inspect(Input{View: view, Retirements: []config.Retirement{first, second}, Now: today})); !slices.Equal(got, []string{"retired_reference! AGENTS.md", "retirement_scan_skipped A/8.bytes"}) {
		t.Errorf("text: %q", got)
	}
	// A blocking rule that runs out itself must not pass.
	second.Scopes = []string{"**"}
	if got := Inspect(Input{View: view, Retirements: []config.Retirement{second}, Now: today}); got.Blocking() != 1 {
		t.Errorf("own budget: %q", codes(got))
	}
}

func TestUnreadableInputFailsABlockingRule(t *testing.T) {
	read := func(mode string, base, head map[string]string, lost string) []string {
		t.Helper()
		r := retired("old tool")
		r.Mode = mode
		in := Input{View: tree(t, head), Base: tree(t, base), Retirements: []config.Retirement{r}, Now: today}
		for _, view := range []*repoview.View{in.View, in.Base} {
			for rel, entry := range view.Files {
				entry.Blob = fmt.Sprint(entry.Size) // as a commit records it
				view.Files[rel] = entry
			}
		}
		root := in.View.Repo
		if lost == "base" {
			root = in.Base.Repo
		}
		if err := os.Remove(filepath.Join(root, "AGENTS.md")); err != nil {
			t.Fatal(err)
		}
		return codes(Inspect(in))
	}
	short, long := map[string]string{"AGENTS.md": "old tool\n"}, map[string]string{"AGENTS.md": "old tool\n\nmore\n"}
	for name, tc := range map[string]struct {
		mode       string
		base, head map[string]string
		lost, want string
	}{
		"enforce":              {"enforce", short, short, "head", "retirement_scan_skipped! AGENTS.md"},
		"ratchet, changed":     {"ratchet", short, long, "head", "retirement_scan_skipped! AGENTS.md"},
		"ratchet, not changed": {"ratchet", short, short, "head", "retirement_scan_skipped AGENTS.md"},
		"ratchet, base lost":   {"ratchet", short, long, "base", "retired_reference! AGENTS.md"},
		"warn":                 {"warn", short, long, "head", "retirement_scan_skipped AGENTS.md"},
	} {
		if got := read(tc.mode, tc.base, tc.head, tc.lost); !slices.Equal(got, []string{tc.want}) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestRatchet(t *testing.T) {
	r := retired("old tool")
	r.Mode, r.Match.Paths = "ratchet", []string{"old/**"}
	base := tree(t, map[string]string{"AGENTS.md": "old tool\n\nold tool\n", ".agents/a.md": "old tool\n", ".agents/was.md": "old tool\n", "old/kept.txt": "x", "old/was.txt": "x", "README.md": "old tool\n"})
	head := tree(t, map[string]string{"AGENTS.md": "old tool\n", ".agents/a.md": "old tool\n\nold tool\n", ".agents/now.md": "old tool\n", ".agents/new.md": "old tool\n",
		".agents/from-readme.md": "old tool\n", "old/kept.txt": "x", "old/now.txt": "x", "old/new.txt": "x"})
	in := Input{View: head, Base: base, Retirements: []config.Retirement{r}, Now: today, Renames: Renames([]gitdiff.Change{
		{Status: "R100", Path: "sub/.agents/now.md", OldPath: "sub/.agents/was.md"},
		{Status: "R", Path: "sub/old/now.txt", OldPath: "sub/old/was.txt"},
		{Status: "R", Path: "sub/.agents/from-readme.md", OldPath: "sub/README.md"},
		{Status: "R", Path: "other/x", OldPath: "sub/y"},
	}, "sub/")}
	want := []string{"retired_reference! .agents/a.md", "retired_reference! .agents/from-readme.md", "retired_reference! .agents/new.md", "retired_path! old/new.txt",
		"retired_reference .agents/now.md", "retired_reference AGENTS.md", "retired_path old/kept.txt"}
	if got := codes(Inspect(in)); !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
	in.Base = nil
	if report := Inspect(in); report.Blocking() != 0 || len(report.Findings) == 0 {
		t.Errorf("without a base a ratchet warns: %q", codes(report))
	}
	in.Retirements[0].Mode = "enforce"
	if report := Inspect(in); report.Blocking() != 6 {
		t.Errorf("enforce: %q", codes(report))
	}
}

func TestPathsReachLockfiles(t *testing.T) {
	r := config.Retirement{ID: "yarn", Retired: "Yarn", ReplacedBy: "npm", Match: config.RetirementMatch{Paths: []string{"**/yarn.lock"}}}
	got := Inspect(Input{View: tree(t, map[string]string{"web/yarn.lock": "x", "archive/yarn.lock": "x"}), Retirements: []config.Retirement{r}, Now: today})
	if len(got.Findings) != 1 || !strings.Contains(got.Findings[0].String(), "web/yarn.lock belongs to Yarn") || !strings.Contains(got.Findings[0].Message, "use npm") {
		t.Errorf("%v", got.Findings)
	}
}

func TestReviewDateAndDecision(t *testing.T) {
	r := retired("old tool")
	r.ReviewAfter, r.Decision = "2026-12-24", "0009"
	view := tree(t, map[string]string{"docs/decisions/0004-a.md": "---\nid: 0004\nstatus: accepted\n---\n# A\n"})
	if got := codes(Inspect(Input{View: view, Retirements: []config.Retirement{r}, Now: today})); !slices.Equal(got, []string{"retirement_decision_missing .waypost.yaml", "retirement_review_due .waypost.yaml"}) {
		t.Errorf("%q", got)
	}
	r.ReviewAfter, r.Decision = "2026-12-25", "ADR-4"
	if got := codes(Inspect(Input{View: view, Retirements: []config.Retirement{r}, Now: today})); len(got) != 0 {
		t.Errorf("%q", got)
	}
}

func TestSupersededCitations(t *testing.T) {
	decisions := map[string]string{
		"docs/decisions/0004-layout.md": "---\nid: 0004\nstatus: superseded\n---\n# Layout\n",
		"docs/decisions/0005-part.md":   "---\nid: 0005\nstatus: superseded in part by 0009\n---\n# Part\n",
		"docs/decisions/0009-grid.md":   "---\nid: 0009\nstatus: accepted\nsupersedes: 0004\n---\n# Grid\n",
		"design/decisions.md":           "# Design\n\n## Old accent\n\nid: D-12\nstatus: superseded\n",
	}
	for name, tc := range map[string]struct {
		text string
		want int
	}{
		"number":            {"Follow ADR-0004.", 1},
		"spelling":          {"Follow adr 4.", 1},
		"decision":          {"Follow decision 0004.", 1},
		"link":              {"Follow [this](docs/decisions/0004-layout.md).", 1},
		"id":                {"Follow D-12.", 1},
		"twice":             {"Follow ADR-0004.\n\nAgain ADR-0004.", 1},
		"successor":         {"ADR-0009 replaced ADR-0004.", 0},
		"successor by path": {"See docs/decisions/0009-grid.md, not ADR-0004.", 0},
		"superseded":        {"ADR-0004 (superseded) explains why.", 0},
		"archived":          {"ADR-0004 is archived.", 0},
		"under a heading":   {"## Superseded decisions\n\n- ADR-0004", 0},
		"in part":           {"Follow ADR-0005.", 0},
		"in force":          {"Follow ADR-0009.", 0},
		"longer number":     {"Follow ADR-00041 and step 0004.", 0},
		"file only":         {"See docs/decisions/ and design/decisions.md.", 0},
	} {
		files := map[string]string{"AGENTS.md": tc.text + "\n", "README.md": "Follow ADR-0004.\n"}
		for rel, text := range decisions {
			files[rel] = text
		}
		got := Inspect(Input{View: tree(t, files), Now: today})
		if len(got.Findings) != tc.want || !got.Relevant || got.Blocking() != 0 {
			t.Errorf("%s: %v", name, got.Findings)
		}
		if name == "number" && !strings.Contains(got.Findings[0].Message, "superseded by 0009") {
			t.Errorf("names the successor: %s", got.Findings[0])
		}
	}
	// A live record with the same number makes the citation ambiguous.
	files := map[string]string{"AGENTS.md": "Follow ADR-0004.\n", "adr/0004-other.md": "---\nid: 0004\nstatus: accepted\n---\n# Other\n"}
	for rel, text := range decisions {
		files[rel] = text
	}
	for _, f := range Inspect(Input{View: tree(t, files), Now: today}).Findings {
		if f.Code == "superseded_decision_cited" {
			t.Errorf("ambiguous: %s", f)
		}
	}
}

func TestNothingToCheckIsSilent(t *testing.T) {
	view := tree(t, map[string]string{"AGENTS.md": "x\n", "docs/decisions/0004-a.md": "---\nid: 0004\nstatus: accepted\n---\n# A\n"})
	if got := Inspect(Input{View: view, Now: today}); got.Relevant || len(got.Findings) != 0 || got.Files != 0 {
		t.Errorf("%+v", got)
	}
}

func TestSelect(t *testing.T) {
	ids := func(list []config.Retirement) (out []string) {
		for _, r := range list {
			out = append(out, r.ID)
		}
		return out
	}
	all := []config.Retirement{
		{ID: "general"},
		{ID: "elsewhere", Scopes: []string{"web/**"}},
		{ID: "api", Scopes: []string{"api/**"}},
		{ID: "everywhere", Scopes: []string{"**"}},
		{ID: "path", Match: config.RetirementMatch{Paths: []string{"api/old.go"}}},
	}
	if got := ids(Select(all, nil)); len(got) != len(all) {
		t.Errorf("no changes: %q", got)
	}
	if got := ids(Select(all, []string{"api/old.go"})); !slices.Equal(got, []string{"api", "everywhere", "path", "general"}) {
		t.Errorf("changes: %q", got)
	}
}

// quickest returns the best of a few runs, so that a busy machine does not
// decide the result.
func quickest(run func()) time.Duration {
	best := time.Hour
	for range 5 {
		started := time.Now()
		run()
		best = min(best, time.Since(started))
	}
	return best
}

func TestLongParagraphStaysFast(t *testing.T) {
	r := retired("old kit")
	r.ReplacedBy = "Kit"
	rule, page := compile(r), newFile([]byte(strings.Repeat("old kit ", 50_000)))
	page.paragraphs("a.md")
	found := 0
	if took := quickest(func() { found = len(rule.hits("a.md", page)) }); took > 500*time.Millisecond {
		t.Errorf("took %s", took)
	}
	if found != 50_000 {
		t.Errorf("found %d", found)
	}
}

func TestNamedWithOverlappingLiterals(t *testing.T) {
	r := retired("old kit", "old kit pro", "pro old")
	r.ReplacedBy = "kit"
	for text, want := range map[string][]int{
		"old kit pro old kit":      {1, 1},
		"old kit pro and a kit":    nil,
		"a kit, not old kit pro":   nil,
		"old kit, old kit pro":     {1, 1},
		"old kit pro old kit, kit": nil,
		"old kit, kit, old kit":    nil,
	} {
		if got := compile(r).hits("a.md", newFile([]byte(text))); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", text, got, want)
		}
	}
}

// Moving an old file into scope brings its text along, searched or not.
func TestRenameIntoScopeMustBeSearched(t *testing.T) {
	huge := "old tool " + strings.Repeat("x", maxBlockingFileBytes)
	r := retired("old tool")
	r.Mode = "ratchet"
	for from, want := range map[string]string{"docs/archive/legacy.md": "retirement_scan_skipped! AGENTS.md", ".agents/legacy.md": "retirement_scan_skipped AGENTS.md"} {
		in := Input{View: tree(t, map[string]string{"AGENTS.md": huge}), Base: tree(t, map[string]string{from: huge}), Retirements: []config.Retirement{r}, Now: today,
			Renames: map[string]string{"AGENTS.md": from}}
		for _, view := range []*repoview.View{in.View, in.Base} {
			for rel, entry := range view.Files {
				entry.Blob = "same"
				view.Files[rel] = entry
			}
		}
		if got := codes(Inspect(in)); !slices.Equal(got, []string{want}) {
			t.Errorf("from %s: %q", from, got)
		}
	}
}

func TestGuidanceCannotHideFromABlockingRule(t *testing.T) {
	const header = "// Code generated by x. DO NOT EDIT.\n"
	for name, tc := range map[string]struct {
		mode, base, head string
		want             []string
	}{
		"nul":                       {"enforce", "", "\x00\nold tool\n", []string{"retirement_scan_skipped! AGENTS.md"}},
		"late nul":                  {"enforce", "", strings.Repeat("x\n", 5000) + "old\x00 tool\n", []string{"retirement_scan_skipped! AGENTS.md"}},
		"nul, ratchet":              {"ratchet", "x\n", "\x00\nold tool\n", []string{"retirement_scan_skipped! AGENTS.md"}},
		"generated":                 {"enforce", "", header + "old tool\n", []string{"retired_reference! AGENTS.md"}},
		"generated mark":            {"enforce", "", "// @generated\nold tool\n", []string{"retired_reference! AGENTS.md"}},
		"generated, clean":          {"enforce", "", header + "new tool\n", nil},
		"generated before, ratchet": {"ratchet", header + "old tool\n", header + "\nold tool\n", []string{"retired_reference AGENTS.md"}},
		"warn":                      {"warn", "", header + "old tool\n", nil},
	} {
		r := retired("old tool")
		r.Mode = tc.mode
		in := Input{View: tree(t, map[string]string{"AGENTS.md": tc.head}), Base: tree(t, map[string]string{"AGENTS.md": tc.base}), Retirements: []config.Retirement{r}, Now: today}
		if got := codes(Inspect(in)); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestDefaultRetirementUsesInstructionDiscovery(t *testing.T) {
	view := tree(t, map[string]string{"apps/web/agents.md": "Old Tool", ".agents/notes.md": "Old Tool", ".agents/skills/build/run.sh": "Old Tool"})
	r := retired("Old Tool")
	r.Mode = "enforce"
	check := func(want ...string) {
		t.Helper()
		got := codes(Inspect(Input{View: view, Retirements: []config.Retirement{r}, Now: today}))
		if !slices.Equal(got, want) {
			t.Errorf("scope %q: got %q, want %q", r.Scopes, got, want)
		}
	}
	check("retired_reference! .agents/notes.md", "retired_reference! apps/web/agents.md")
	r.Scopes = []string{"**/AGENTS.md"}
	check()
	r.Scopes = []string{"**/agents.md"}
	check("retired_reference! apps/web/agents.md")
}
