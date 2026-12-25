package agentgov

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/repoview"
)

func put(t *testing.T, root, name, text string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func link(t *testing.T, root, name, target string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, full); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unavailable: %v", err)
		}
		t.Fatal(err)
	}
}

func worktree(t *testing.T, root string) *repoview.View {
	t.Helper()
	v, err := repoview.Working(root)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func git(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=Waypost", "-c", "user.email=test@example.com"}, args...)...)
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, raw)
	}
}

func skill(id, description, extra, body string) string {
	return "---\nname: " + id + "\ndescription: '" + description + "'\n" + extra + "---\n" + body
}

func has(r Report, code, subject string) bool {
	return slices.ContainsFunc(r.Findings, func(f Finding) bool { return f.Code == code && (subject == "" || f.Subject == subject) })
}

func requireFindings(t *testing.T, r Report, wants ...[2]string) {
	t.Helper()
	for _, want := range wants {
		if !has(r, want[0], want[1]) {
			t.Errorf("missing finding %v in %+v", want, r.Findings)
		}
	}
}

func loadPolicy(t *testing.T, root, yaml string) *config.Config {
	t.Helper()
	put(t, root, ".waypost.yaml", "schema_version: '1'\n"+yaml)
	p, err := config.Load(root, config.LoadOptions{Mode: "ci"})
	if err != nil {
		t.Fatal(err)
	}
	return &p.Effective
}

func TestInventoryMirrorWorkingAndCommitParity(t *testing.T) {
	root := t.TempDir()
	cfg := loadPolicy(t, root, `agents_policy: {mode: enforce}
skills:
  - {id: source-review, source: repo, kind: invariant}
agents:
  - {id: inventory, kind: invariant, purpose: tool-restriction, read_only: true}
`)
	put(t, root, ".agents/skills/source-review/SKILL.md", skill("source-review", "Inspect source clauses.", "", "# Review\n"))
	put(t, root, ".agents/agents/inventory.md", skill("inventory", "Inspect file paths.", "tools: [Read, Grep, Glob]\n", "# Review\n"))
	link(t, root, ".claude/skills", "../.agents/skills")
	link(t, root, ".claude/agents/inventory.md", "../../.agents/agents/inventory.md")
	git(t, root, "init")
	git(t, root, "add", ".")
	git(t, root, "commit", "-m", "governed")
	now := time.Now().UTC()
	a, _ := Inspect(worktree(t, root), cfg, nil, now)
	store := repoview.NewStore(root)
	defer store.Close()
	view, err := store.Commit("HEAD")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Inspect(view, cfg, nil, now)
	if !reflect.DeepEqual(a, b) || a.Blocking != 0 || len(a.Findings) != 0 || a.Skills != 1 || a.Agents != 1 {
		t.Fatalf("working = %+v\ncommit = %+v", a, b)
	}
	if target, ok, err := view.ReadLink(".claude/skills"); !ok || err != nil || target != "../.agents/skills" {
		t.Fatalf("ReadLink = %q, %v, %v", target, ok, err)
	}
	if _, ok, err := view.ReadLink(".agents/agents/inventory.md"); ok || err != nil {
		t.Fatalf("regular file reported as a link: %v %v", ok, err)
	}
}

func TestInvalidMirrorsAndLogicalInventory(t *testing.T) {
	root := t.TempDir()
	cfg := loadPolicy(t, root, "agents_policy: {mode: enforce, max_skills: 1}\n")
	canon := skill("canonical", "Review contracts.", "", "Body\n")
	put(t, root, ".agents/skills/canonical/SKILL.md", canon)
	put(t, root, ".claude/skills/canonical/SKILL.md", canon)
	put(t, root, ".claude/skills/orphan/SKILL.md", skill("orphan", "Orphaned copy.", "", "Body\n"))
	put(t, root, ".agents/skills/alias-target/SKILL.md", skill("alias-target", "Review tags.", "", "Body\n"))
	link(t, root, ".claude/skills/absolute", filepath.Join(root, ".agents/skills/alias-target"))
	link(t, root, ".claude/skills/dangling", "../../.agents/skills/dangling")
	link(t, root, ".claude/skills/chained", "./absolute")
	link(t, root, ".claude/skills/escape", "../../../outside")
	link(t, root, ".agents/skills/reversed", "../../.claude/skills/orphan")
	link(t, root, ".claude/agents", "../.agents/Agents")
	r, _ := Inspect(worktree(t, root), cfg, nil, time.Now())
	requireFindings(t, r,
		[2]string{"mirror_copy", ".claude/skills/canonical"}, [2]string{"mirror_orphan", ".claude/skills/orphan"},
		[2]string{"invalid_mirror", ".claude/skills/absolute"}, [2]string{"invalid_mirror", ".claude/skills/dangling"},
		[2]string{"invalid_mirror", ".claude/skills/chained"}, [2]string{"invalid_mirror", ".claude/skills/escape"},
		[2]string{"invalid_mirror", ".agents/skills/reversed"}, [2]string{"invalid_mirror", ".claude/agents"},
		[2]string{"inventory_budget", "skills"})
	if r.Skills != 8 {
		t.Fatalf("logical skills count = %d, findings = %+v", r.Skills, r.Findings)
	}
}

func TestDefinitionValidationAndBudgets(t *testing.T) {
	root := t.TempDir()
	cfg := loadPolicy(t, root, `agents_policy: {mode: enforce, max_description_chars: 20, max_agents: 0}
skills:
  - {id: long, source: repo, kind: invariant}
  - {id: unicode, source: repo, kind: invariant}
  - {id: missing, source: repo}
agents:
  - {id: audit, kind: invariant, purpose: tool-restriction, read_only: true}
`)
	put(t, root, ".agents/skills/long/SKILL.md", skill("long", strings.Repeat("é", 21), "x-unknown: nope\n", strings.Repeat("Body\n", 121)))
	body := `# Styling
#123 #456 #789 #abc #def #111 #222 #333
[ok](./references/example.md)
[missing](references/missing.md#section)
[escape](references/%2e%2e/SKILL.md)
`
	put(t, root, ".agents/skills/unicode/SKILL.md", skill("unicode", strings.Repeat("é", 20), "metadata: {version: '1'}\n", body))
	put(t, root, ".agents/skills/unicode/references/example.md", "Reference\n")
	put(t, root, ".agents/agents/audit.md", skill("audit", "Check the inventory.", "tools: [Read, Write]\nskills: [helper]\n", strings.Repeat("Line\n", 120)))
	r, _ := Inspect(worktree(t, root), cfg, nil, time.Now())
	requireFindings(t, r, [2]string{"missing_definition", "skill:missing"}, [2]string{"missing_metadata", "skill:missing"},
		[2]string{"description_size", "skill:long"}, [2]string{"unknown_frontmatter", "skill:long"}, [2]string{"scar_tissue", "skill:unicode"},
		[2]string{"definition_size", "agent:audit"}, [2]string{"inventory_budget", "agents"}, [2]string{"agent_tools", "agent:audit"},
		[2]string{"agent_preload", "agent:audit"})
	var badReferences int
	for _, f := range r.Findings {
		if f.Code == "invalid_definition" && f.Subject == "skill:unicode" {
			badReferences++
		}
		if f.Code == "definition_size" && f.Subject == "skill:long" && !f.Advisory {
			t.Error("skill line advisory is blocking")
		}
	}
	if badReferences != 2 || has(r, "description_size", "skill:unicode") {
		t.Fatalf("Unicode length or references incorrect: %+v", r.Findings)
	}
}

func TestFrontmatterRejectsInvalidYAMLAndDefinition(t *testing.T) {
	for _, tc := range []struct{ name, text string }{
		{"no-body", "---\nname: no-body\ndescription: desc\n---\n "},
		{"alias", "---\nname: &x alias\ndescription: *x\n---\nBody"},
		{"merge", "---\nname: merge\ndescription: ok\n<<: {foo: bar}\n---\nBody"},
		{"duplicate", "---\nname: duplicate\nname: duplicate\ndescription: ok\n---\nBody"},
		{"type", "---\nname: type\ndescription: true\n---\nBody"},
		{"metadata", skill("metadata", "Metadata", "metadata: {review: 12}\n", "Body")},
		{"mapping", "---\n- name\n---\nBody"},
		{"utf", skill("utf", "UTF", "", "Body\xff")},
		{"mismatch", skill("other", "Mismatch", "", "Body")},
		{"compatibility", skill("compatibility", "Check version", "compatibility: "+strings.Repeat("a", 501)+"\n", "Body")},
		{"button", skill("button", "Check type", "user-invocable: yes\n", "Body")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			cfg := loadPolicy(t, root, "agents_policy: {mode: enforce}\n")
			put(t, root, ".agents/skills/"+tc.name+"/SKILL.md", tc.text)
			r, _ := Inspect(worktree(t, root), cfg, nil, time.Now())
			requireFindings(t, r, [2]string{"invalid_definition", "skill:" + tc.name})
		})
	}
}

func TestTriggersSCopesReviewDatesAndReplacements(t *testing.T) {
	root := t.TempDir()
	cfg := loadPolicy(t, root, `agents_policy: {mode: enforce, max_auto_entries: 2}
skills:
  - {id: first, source: repo, kind: invariant, trigger: auto, paths: ["web/**"]}
  - {id: second, source: repo, kind: invariant, trigger: auto, components: [web]}
  - {id: third, source: repo, kind: invariant, trigger: auto, paths: ["api/**"]}
  - {id: narrow, source: repo, kind: invariant, trigger: auto, paths: ["absent/**"]}
  - {id: bad-scope, source: repo, kind: invariant, paths: ["../bad"], components: [unknown]}
  - {id: unbounded, source: repo, kind: crutch, trigger: auto}
  - {id: old, source: repo, kind: crutch, review_after: "2026-04-15", superseded_by: ["check:guard", "boundary:api"]}
  - {id: frontend-ui, source: repo, kind: invariant}
agents:
  - {id: preload, kind: invariant, purpose: tool-restriction}
checks:
  - {id: guard, command: "echo guard"}
boundaries:
  enabled: true
  rules:
    - {id: api, from: web, allow_depends_on: []}
`)
	put(t, root, "web/file.ts", "test")
	put(t, root, "api/file.go", "test")
	desc := "uSE WhEn synchronizing API contract version. sKIP wHEN formatting fixtures."
	for _, id := range []string{"first", "second", "third", "narrow", "bad-scope", "unbounded", "old", "frontend-ui"} {
		if id == "unbounded" {
			desc = "Use when writing writing. Skip when testing."
		}
		put(t, root, ".agents/skills/"+id+"/SKILL.md", skill(id, desc, "", "Body\n"))
	}
	put(t, root, ".agents/agents/preload.md", skill("preload", "Audit filesystem.", "", "Body\n"))
	cm := &compmap.Map{Components: []compmap.Component{{ID: "web", Root: "web", Paths: []string{"web/**"}}}}
	view := worktree(t, root)
	inv := Scan(view)
	day := time.Date(2026, 4, 15, 23, 59, 0, 0, time.UTC)
	r := inv.Evaluate(cfg, cm, day, nil)
	requireFindings(t, r, [2]string{"trigger_collision", "skill:first"}, [2]string{"trigger_collision", "skill:second"},
		[2]string{"invalid_scope", "skill:bad-scope"}, [2]string{"empty_scope", "skill:narrow"}, [2]string{"trigger_bounds", "skill:unbounded"},
		[2]string{"missing_review_date", "skill:unbounded"}, [2]string{"superseded_definition", "skill:old"}, [2]string{"possible_stack_mismatch", "skill:frontend-ui"},
		[2]string{"inventory_budget", "auto"}, [2]string{"agent_tools", "agent:preload"})
	if has(r, "expired_crutch", "skill:old") || has(r, "trigger_collision", "skill:third") {
		t.Fatalf("unexpected date or overlap finding: %+v", r.Findings)
	}
	items := r.Eligible([]string{"web/file.ts", "api/file.go"}, []string{"web"}, 2)
	if len(items) != 1 || items[0].ID != "third" || len(r.Eligible([]string{"api/file.go"}, nil, 0)) != 0 {
		t.Fatalf("eligible = %+v", items)
	}
	r = inv.Evaluate(cfg, cm, day.Add(2*time.Minute), nil)
	requireFindings(t, r, [2]string{"expired_crutch", "skill:old"})
	for _, f := range r.Findings {
		if f.Subject == "skill:old" && (f.Code == "expired_crutch" || f.Code == "superseded_definition") && !strings.Contains(f.Message, "waypost skills retire old --apply") {
			t.Errorf("no retirement command: %+v", f)
		}
	}
	for subject, want := range map[string]string{"agent:critic": "waypost skills retire critic --agent --apply", "skill:a; rm x": "", "rule:old": "", "skills": ""} {
		if got := RetireCommand(subject); got != want {
			t.Errorf("RetireCommand(%q) = %q", subject, got)
		}
	}
	forged := r.CurrentBaseline()
	for _, e := range forged.Entries {
		if e.Code == "expired_crutch" {
			t.Fatal("expired crutch became a baseline allowance")
		}
	}
}

func TestBaselineTightensActualMeasures(t *testing.T) {
	root := t.TempDir()
	cfg := loadPolicy(t, root, "agents_policy: {mode: ratchet, max_skill_lines: 7}\nskills: [{id: long, source: repo, kind: invariant}]\n")
	write := func(n int) {
		put(t, root, ".agents/skills/long/SKILL.md", skill("long", "Inspect contracts.", "", strings.Repeat("Line\n", n)))
	}
	write(7)
	large := Scan(worktree(t, root)).Evaluate(cfg, nil, time.Now(), nil).CurrentBaseline()
	raw, err := large.Encode()
	if err != nil {
		t.Fatal(err)
	}
	b, err := ParseBaseline(raw)
	if err != nil || b.Expansion(large) != 0 {
		t.Fatalf("parse baseline: %+v, %v", b, err)
	}
	put(t, root, config.DefaultAgentsBaselinePath, string(raw))
	write(5)
	r, _ := Inspect(worktree(t, root), cfg, nil, time.Now())
	small := r.CurrentBaseline()
	if r.Blocking != 0 || r.Grandfathered != 1 || b.Expansion(small) != 0 || small.Expansion(b) != 1 {
		t.Fatalf("unexpected ratchet: %+v, recorded %+v, current %+v", r, b, small)
	}
	write(8)
	r, _ = Inspect(worktree(t, root), cfg, nil, time.Now())
	if r.Blocking != 1 || r.Grandfathered != 0 {
		t.Fatalf("expanded allowance: %+v", r)
	}
	duplicate := *b
	duplicate.Entries = append(duplicate.Entries, duplicate.Entries[0])
	bad, _ := json.Marshal(duplicate)
	if _, err = ParseBaseline(bad); err == nil {
		t.Fatal("accepted duplicate baseline entry")
	}
}

func TestReadCapsAreIncomplete(t *testing.T) {
	for _, aggregate := range []bool{false, true} {
		t.Run(map[bool]string{true: "aggregate", false: "individual"}[aggregate], func(t *testing.T) {
			root := t.TempDir()
			cfg := loadPolicy(t, root, "agents_policy: {mode: enforce}\n")
			if aggregate {
				for n := range 34 {
					id := "skill-" + string(rune('a'+n/26)) + string(rune('a'+n%26))
					put(t, root, ".agents/skills/"+id+"/SKILL.md", skill(id, "Inventory item.", "", strings.Repeat("x", maxDefinitionBytes-128)))
				}
			} else {
				put(t, root, ".agents/skills/large/SKILL.md", strings.Repeat("x", maxDefinitionBytes+1))
			}
			r, _ := Inspect(worktree(t, root), cfg, nil, time.Now())
			if !r.Incomplete || !has(r, "scan_incomplete", "") {
				t.Fatalf("unexpected complete scan: %+v", r)
			}
		})
	}
}

func TestGlobIntersection(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"./src/**", "src/*.go", true},
		{"src/**/*.go", "src/**/*.ts", false},
		{"src/**/build/*.go", "src/ui/**/test/*.go", false},
		{"src/**/build/*.go", "src/ui/**/build/test.go", true},
		{"src/file[a-z].go", "src/file[1-5].go", false},
		{"src/file[^x].go", "src/file[x-z].go", true},
		{"src/file[^x].go", "src/file[x].go", false},
		{"src/file[á-ž].go", "src/file[é].go", true},
		{"src/*a?x*", "src/*abc*", true},
		{"foo/**/bar", "foo/bar", true},
	} {
		work := 100_000
		if got := globOverlap(tc.a, tc.b, &work); got != tc.want {
			t.Errorf("globOverlap(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestCaseCollisionsAndAutoByteLimit(t *testing.T) {
	v := &repoview.View{Files: map[string]repoview.File{
		".agents/skills/starts/SKILL.md": {},
		".agents/skills/Starts/SKILL.md": {},
	}}
	r := Scan(v).Evaluate(nil, nil, time.Now(), nil)
	if r.Skills != 2 || !has(r, "case_collision", "") || !has(r, "invalid_definition", "skill:Starts") {
		t.Fatalf("case collision inventory = %+v", r)
	}
	r.entries = []Entry{
		{ID: "large", Description: strings.Repeat("é", 1000), Paths: []string{"src/**"}},
		{ID: "small", Description: "Use when reading fixtures. Skip when formatting samples.", Paths: []string{"src/**"}},
	}
	if entries := r.Eligible([]string{"src/main"}, nil, 2); len(entries) != 1 || entries[0].ID != "small" {
		t.Fatalf("bounded context = %+v", entries)
	}
}

func TestMirrorIgnoresHelperDirectoriesWithoutSkillDefinitions(t *testing.T) {
	root := t.TempDir()
	cfg := loadPolicy(t, root, "agents_policy: {mode: enforce}\n")
	put(t, root, ".claude/skills/vendor/library/helper.sh", "#!/bin/sh\n")
	put(t, root, ".agents/skills/copied/SKILL.md", skill("copied", "Canonical.", "", "# Skill\n"))
	put(t, root, ".claude/skills/copied/SKILL.md", skill("copied", "A real copy.", "", "# Skill\n"))
	put(t, root, ".claude/skills/orphan/SKILL.md", skill("orphan", "Orphan.", "", "# Skill\n"))
	r, _ := Inspect(worktree(t, root), cfg, &compmap.Map{}, time.Now())
	requireFindings(t, r, [2]string{"mirror_copy", ".claude/skills/copied"}, [2]string{"mirror_orphan", ".claude/skills/orphan"})
	for _, f := range r.Findings {
		if strings.Contains(f.Subject, "vendor") {
			t.Fatalf("vendor helpers reported as skill: %+v", f)
		}
	}
}

func TestStackFamilies(t *testing.T) {
	root := t.TempDir()
	cfg := &config.Config{}
	for _, id := range []string{"frontend-ui", "frontend-design", "impeccable", "tailwind-css", "react-native", "nextjs-router", "supabase-auth", "postgres-index", "threejs-scene", "r3f-ui", "blender-materials", "unreal-build", "hyperframes-cli", "kling-4-prompting", "ffmpeg-cookbook", "video-sound"} {
		cfg.Skills = append(cfg.Skills, config.SkillRef{ID: id, Source: "example"})
	}
	before, _ := Inspect(worktree(t, root), cfg, nil, time.Now())
	for _, s := range cfg.Skills {
		if !has(before, "possible_stack_mismatch", "skill:"+s.ID) {
			t.Errorf("missed %s", s.ID)
		}
	}
	put(t, root, "apps/web/package.json", `{"dependencies":{"three":"1","pg":"1"}}`)
	put(t, root, "assets/scene.blend", "")
	put(t, root, "films/intro/package.json", `{"dependencies":{"hyperframes":"1"}}`)
	put(t, root, "game/Engine.uproject", "{}")
	after, _ := Inspect(worktree(t, root), cfg, nil, time.Now())
	if has(after, "possible_stack_mismatch", "") {
		t.Fatalf("unexpected mismatch: %+v", after)
	}
}

func TestHiddenTextInSkillsAndReferences(t *testing.T) {
	const skill = "---\nname: demo\ndescription: Use when checking a demo.\n---\n# Demo\n"
	const flag = "\U0001F3F4\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F"
	for name, tc := range map[string]struct {
		body, reference, want string
	}{
		"emoji, joiners and a leading BOM": {"Ship it \U0001F469\u200D\U0001F4BB " + flag + " \u0645\u06CC\u200C\u062E\n", "\uFEFFnotes\n", ""},
		"bidi override":                    {"one\ntwo \u202E three\n", "", ".agents/skills/demo/SKILL.md:7 hides U+202E"},
		"tag text after a flag":            {"ok \U0001F3F4\U000E0067\U000E0062\U000E007F\U000E0041\n", "", "SKILL.md:6 hides U+E0067"},
		"unfinished flag":                  {"ok \U0001F3F4\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\n", "", "SKILL.md:6 hides U+E0067"},
		"long flag":                        {"ok \U0001F3F4\U000E0069\U000E0067\U000E006E\U000E006F\U000E0072\U000E0065\U000E0061\U000E007F\n", "", "SKILL.md:6 hides U+E0069"},
		"text after a full flag":           {"ok " + flag + "\U000E0041\n", "", "SKILL.md:6 hides U+E0041"},
		"tag characters":                   {"ok \U000E0041\n", "", "SKILL.md:6 hides U+E0041"},
		"reference":                        {"See [notes](references/notes.md)\n", "a\nb\u200Bc\n", "references/notes.md:2 hides U+200B"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			put(t, root, ".agents/skills/demo/SKILL.md", skill+tc.body)
			if tc.reference != "" {
				put(t, root, ".agents/skills/demo/references/notes.md", tc.reference)
			}
			report, _ := Inspect(worktree(t, root), &config.Config{}, &compmap.Map{}, time.Now())
			var got []string
			for _, f := range report.Findings {
				if f.Code == "hidden_text" {
					got = append(got, f.Message)
				}
			}
			if tc.want == "" && len(got) != 0 || tc.want != "" && (len(got) != 1 || !strings.Contains(got[0], tc.want)) {
				t.Fatalf("hidden text = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStarterChecksRunThroughUVWhenLocked(t *testing.T) {
	root := t.TempDir()
	put(t, root, "pyproject.toml", "[dependency-groups]\ndev = ['pytest>=8']\n[tool.ruff]\n")
	put(t, root, "uv.lock", "version = 1\n")
	put(t, root, "tools/pyproject.toml", "[tool.pytest.ini_options]\n")
	put(t, root, "units/pyproject.toml", "[project]\n")
	put(t, root, "units/tests/test_a.py", "import unittest\n")
	checks, err := StarterChecks(worktree(t, root), &compmap.Map{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range checks {
		got[c.ID] = c.Command + " with " + c.RequiresBin
	}
	want := map[string]string{"python-test": "uv run pytest with uv", "python-test-2": "uv run pytest with uv",
		"python-test-3": "uv run python -m unittest discover -s tests with uv", "ruff": "uv run ruff check . with uv"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("checks = %v, want %v", got, want)
	}
	// A project that adopted the bare command earlier keeps it without a warning.
	for n := range checks {
		checks[n].Command = strings.Replace(strings.TrimPrefix(checks[n].Command, "uv run "), "python -m", "python3 -m", 1)
		checks[n].RequiresBin, _, _ = strings.Cut(checks[n].Command, " ")
	}
	if missing, err := missingStarterChecks(worktree(t, root), &config.Config{Checks: checks}, &compmap.Map{}); err != nil || len(missing) != 0 {
		t.Fatalf("bare commands: %+v, %v", missing, err)
	}
}

func TestNextReviewMovesWhenACrutchExpires(t *testing.T) {
	cfg := &config.Config{
		Rules:  []config.Rule{{ID: "a", Kind: "crutch", ReviewAfter: "2026-03-01"}, {ID: "b", Kind: "invariant", ReviewAfter: "2026-01-02"}},
		Skills: []config.SkillRef{{ID: "c", Kind: "crutch", ReviewAfter: "2026-02-01"}},
		Agents: []config.RepoAgent{{ID: "d", Kind: "crutch", ReviewAfter: "2026-04-01"}},
	}
	for day, want := range map[string]string{"2026-02-01": "2026-02-01", "2026-02-02": "2026-03-01", "2026-03-02": "2026-04-01", "2026-04-02": ""} {
		now, err := time.Parse(time.DateOnly, day)
		if err != nil {
			t.Fatal(err)
		}
		if got := NextReview(cfg, now); got != want {
			t.Errorf("%s: next review %q, want %q", day, got, want)
		}
	}
	if NextReview(nil, time.Now()) != "" {
		t.Error("no policy has no review date")
	}
}

func TestPinnedModel(t *testing.T) {
	const want = "do not pin a model in a repo skill or subagent; describe what the job needs and let routing pick the latest model"
	for _, tc := range []struct {
		name, field string
		pinned      bool
	}{
		{"omitted", "", false},
		{"inherit", "model: inherit\n", false},
		{"blank", "model: ''\n", false},
		{"full name", "model: claude-opus-5-5\n", true},
		{"alias", "model: opus\n", true},
		{"other family", "model: gpt-6.3-astra\n", true},
	} {
		for subject, rel := range map[string]string{"skill:demo": ".agents/skills/demo/SKILL.md", "agent:demo": ".agents/agents/demo.md"} {
			t.Run(tc.name+" "+subject, func(t *testing.T) {
				root := t.TempDir()
				cfg := loadPolicy(t, root, `agents_policy: {mode: enforce}
skills:
  - {id: demo, source: repo, kind: invariant}
agents:
  - {id: demo, kind: invariant, purpose: context-isolation}
`)
				for _, file := range []string{".agents/skills/demo/SKILL.md", ".agents/agents/demo.md"} {
					field := ""
					if file == rel {
						field = tc.field
					}
					put(t, root, file, skill("demo", "Check contracts.", field, "Body\n"))
				}
				r, _ := Inspect(worktree(t, root), cfg, nil, time.Now())
				if !tc.pinned {
					if len(r.Findings) != 0 || r.Blocking != 0 {
						t.Fatalf("findings = %+v", r.Findings)
					}
					return
				}
				if len(r.Findings) != 1 || r.Blocking != 1 || r.Findings[0].Code != "pinned_model" ||
					r.Findings[0].Subject != subject || !strings.Contains(r.Findings[0].Message, want) {
					t.Fatalf("blocking = %d, findings = %+v", r.Blocking, r.Findings)
				}
			})
		}
	}
}

func TestPinnedModelBaselineCoversOnlyTheRecordedModel(t *testing.T) {
	report := func(model string) Report {
		root := t.TempDir()
		put(t, root, ".agents/agents/demo.md", skill("demo", "Check contracts.", "model: "+model+"\n", "Body\n"))
		r, _ := Inspect(worktree(t, root), &config.Config{}, nil, time.Now())
		return r
	}
	entry := func(r Report) BaselineEntry {
		found := findingsFor(r, "pinned_model")
		if len(found) != 1 {
			t.Fatalf("findings = %+v", r.Findings)
		}
		return found[0].BaselineEntry
	}
	old := report("opus")
	raw, err := json.Marshal(old.CurrentBaseline())
	if err != nil {
		t.Fatal(err)
	}
	baseline, err := ParseBaseline(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !baseline.Allows(entry(old)) || baseline.Allows(entry(report("sonnet"))) {
		t.Fatalf("baseline = %+v", baseline)
	}
}
