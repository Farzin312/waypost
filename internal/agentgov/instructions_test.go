package agentgov

import (
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const bidi = "Follow the plan.\u202e\n"

func TestHiddenTextIsFoundInEveryInstructionFile(t *testing.T) {
	files := []string{"AGENTS.md", "GEMINI.md", "apps/web/AGENTS.md", "apps/web/CLAUDE.md", "apps/api/GEMINI.md",
		".github/copilot-instructions.md", ".github/instructions/go.instructions.md", ".cursor/rules/a.mdc", ".cursor/rules/b.md"}
	root := t.TempDir()
	cfg := loadPolicy(t, root, "agents_policy: {mode: enforce}\n")
	for _, rel := range files {
		put(t, root, rel, bidi)
	}
	put(t, root, "docs/notes.md", bidi) // no harness loads this page
	r := evaluate(t, root, cfg)
	var got []string
	for _, f := range findingsFor(r, "hidden_text") {
		if f.Advisory {
			t.Errorf("%s does not block", f.Subject)
		}
		got = append(got, f.Subject)
	}
	slices.Sort(got)
	slices.Sort(files)
	if !slices.Equal(got, files) {
		t.Fatalf("hidden text in %q, want %q", got, files)
	}
}

func TestLinkedInstructionsAreReadOnceUnderTheirOwnName(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege")
	}
	root := t.TempDir()
	cfg := loadPolicy(t, root, "agents_policy: {mode: enforce}\n")
	put(t, root, "pkg/AGENTS.md", words(40))
	link(t, root, "pkg/CLAUDE.md", "AGENTS.md")
	link(t, root, "pkg/GEMINI.md", "../../outside.md")
	put(t, root, "docs/shared.md", bidi)
	link(t, root, ".github/copilot-instructions.md", "../docs/shared.md")
	r := evaluate(t, root, cfg)
	if r.Reading.Instructions != 40+3 {
		t.Fatalf("linked files were counted twice: %+v", r.Reading)
	}
	requireFindings(t, r, [2]string{"hidden_text", ".github/copilot-instructions.md"}, [2]string{"instruction_unread", "pkg/GEMINI.md"})
}

// One session works in one package. A monorepo with many packages must not look
// more expensive to start than the deepest of them.
func TestAlwaysLoadedWordsFollowOneChainOfFolders(t *testing.T) {
	root := t.TempDir()
	put(t, root, "AGENTS.md", words(100))
	put(t, root, "apps/AGENTS.md", words(20))
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		put(t, root, "apps/"+name+"/AGENTS.md", words(50))
	}
	put(t, root, "libs/one/AGENTS.md", words(60))
	put(t, root, ".cursor/rules/style.mdc", words(500))
	r := Scan(worktree(t, root)).Reading()
	if want := 100 + 20 + 50; r.Always() != want {
		t.Fatalf("always = %d, want %d: %+v", r.Always(), want, r)
	}
	if want := 100 + 20 + 5*50 + 60 + 500; r.Total() != want {
		t.Fatalf("total = %d, want %d: %+v", r.Total(), want, r)
	}
}

func TestOverlapAcrossTriggersIsAdvice(t *testing.T) {
	root := t.TempDir()
	cfg := loadPolicy(t, root, `agents_policy: {mode: enforce}
skills:
  - {id: contract-sync, source: repo, kind: invariant, trigger: auto, paths: ["api/**"]}
  - {id: contract-guide, source: repo, kind: invariant}
  - {id: palette, source: repo, kind: invariant}
`)
	put(t, root, "api/a.go", "package api\n")
	put(t, root, ".agents/skills/contract-sync/SKILL.md", skill("contract-sync", "Use when synchronizing the API contract version with clients. Skip when formatting fixtures.", "", "Body\n"))
	put(t, root, ".agents/skills/contract-guide/SKILL.md", skill("contract-guide", "Use when synchronizing the API contract version with clients. Skip when writing prose.", "", "Body\n"))
	put(t, root, ".agents/skills/palette/SKILL.md", skill("palette", "Use when choosing colours for charts. Skip when drawing maps.", "", "Body\n"))
	r := evaluate(t, root, cfg)
	found := findingsFor(r, "trigger_collision")
	if len(found) == 0 || r.Blocking != 0 {
		t.Fatalf("collisions = %+v, blocking %d", found, r.Blocking)
	}
	for _, f := range found {
		if !f.Advisory || strings.Contains(f.Subject+f.Message, "palette") {
			t.Errorf("unexpected %+v", f)
		}
	}
	if got := r.Route([]string{"api/a.go"}, nil, 12).Selected; len(got) != 1 || got[0].ID != "contract-sync" {
		t.Fatalf("advice removed the automatic skill: %+v", got)
	}
}

// A manifest nobody can read says nothing about the skills, so the automatic
// ones keep working.
func TestUnreadableManifestKeepsAutomaticSkills(t *testing.T) {
	root := t.TempDir()
	cfg := loadPolicy(t, root, `agents_policy: {mode: enforce}
skills:
  - {id: tidy, source: repo, kind: invariant, trigger: auto, paths: ["src/**"]}
  - {id: frontend-ui, source: repo, kind: invariant}
`)
	put(t, root, "src/a.go", "package src\n")
	put(t, root, "package.json", `{"x":"`+strings.Repeat("y", 2<<20)+`"}`)
	put(t, root, ".agents/skills/tidy/SKILL.md", skill("tidy", "Use when tidying source folders. Skip when writing release notes.", "", "Body\n"))
	put(t, root, ".agents/skills/frontend-ui/SKILL.md", skill("frontend-ui", "Use when building screens. Skip when changing servers.", "", "Body\n"))
	r := evaluate(t, root, cfg)
	if r.Incomplete || r.Blocking != 0 || len(findingsFor(r, "possible_stack_mismatch")) != 0 {
		t.Fatalf("%+v", r)
	}
	requireFindings(t, r, [2]string{"stack_unread", "package.json"})
	if got := r.Eligible([]string{"src/a.go"}, nil, 12); len(got) != 1 {
		t.Fatalf("eligible = %+v", got)
	}
}

func TestRouteExplainsEveryRejection(t *testing.T) {
	root := t.TempDir()
	cfg := loadPolicy(t, root, `agents_policy: {mode: enforce}
skills:
  - {id: hit, source: repo, kind: invariant, trigger: auto, paths: ["api/**"]}
  - {id: miss, source: repo, kind: invariant, trigger: auto, paths: ["web/**"]}
  - {id: manual, source: repo, kind: invariant}
  - {id: absent, source: repo, kind: invariant, trigger: auto, paths: ["api/**"]}
  - {id: loose, source: repo, kind: invariant, trigger: auto, paths: ["api/**"]}
  - {id: later, source: repo, kind: invariant, trigger: auto, paths: ["api/**"]}
`)
	put(t, root, "api/a.go", "package api\n")
	put(t, root, "web/a.ts", "export {}\n")
	for id, text := range map[string]string{
		"hit": "Use when changing request handlers. Skip when editing screens.", "miss": "Use when editing navigation menus. Skip when changing servers.",
		"manual": "Use when publishing a release. Skip when coding.", "loose": "Handles things.", "stray": "Use when lost. Skip when found.",
		"later": "Use when tracing slow database queries. Skip when drawing icons.",
	} {
		put(t, root, ".agents/skills/"+id+"/SKILL.md", skill(id, text, "", "Body\n"))
	}
	r := Scan(worktree(t, root)).Evaluate(cfg, nil, time.Now(), nil)
	route := r.Route([]string{"api/a.go"}, nil, 1)
	got := make(map[string]string)
	for _, no := range route.Rejected {
		got[no.ID] = no.Reason
	}
	want := map[string]string{"miss": "scope_miss", "manual": "on-demand", "absent": "missing_definition", "loose": "blocking_finding", "stray": "unregistered", "later": "budget_omitted"}
	if len(route.Selected) != 1 || route.Selected[0].ID != "hit" {
		t.Fatalf("selected %+v", route.Selected)
	}
	for id, reason := range want {
		if got[id] != reason {
			t.Errorf("%s: %q, want %q", id, got[id], reason)
		}
	}
	if len(got) != len(want) {
		t.Errorf("rejections: %v", got)
	}
}

func TestUnreadInstructionsBlockWithoutBudgets(t *testing.T) {
	for name, target := range map[string]string{
		"missing": "missing.md", "absolute": "/outside.md", "escape": "../../outside.md",
		"loop": "GEMINI.md", "directory": "../docs", "intermediate link": "../alias/../docs/shared.md",
		"invalid text": "",
	} {
		for _, mode := range []string{"enforce", "ratchet"} {
			t.Run(name+"/"+mode, func(t *testing.T) {
				root := t.TempDir()
				cfg := loadPolicy(t, root, "agents_policy: {mode: "+mode+"}\n")
				rel := "pkg/GEMINI.md"
				if target == "" {
					put(t, root, rel, "bad\xfftext")
				} else {
					put(t, root, "docs/shared.md", "Readable text.")
					if name == "intermediate link" {
						link(t, root, "alias", "docs")
					}
					if name == "missing" {
						rel = ".cursor/rules/a.mdc"
					}
					link(t, root, rel, target)
				}
				r := evaluate(t, root, cfg)
				if !r.Incomplete || r.Blocking == 0 || !has(r, "scan_incomplete", rel) {
					t.Fatalf("%+v", r)
				}
			})
		}
	}
}

func TestInstructionAliasScopes(t *testing.T) {
	for name, target := range map[string]string{"scoped": ".cursor/rules/style.mdc", "nested": "pkg/AGENTS.md", "root": "AGENTS.md"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			cfg := loadPolicy(t, root, "agents_policy: {mode: enforce, max_always_words: 499}\n")
			put(t, root, target, words(500))
			link(t, root, "GEMINI.md", target)
			put(t, root, "other/AGENTS.md", words(20))
			r := evaluate(t, root, cfg)
			if r.Incomplete || r.Reading.Total() != 520 || r.Reading.Always() != 520 || r.Blocking != 1 || !has(r, budgetCode, alwaysSubject) {
				t.Fatalf("%+v", r)
			}
		})
	}
}

func TestNestedInstructionAliasesCountOncePerChain(t *testing.T) {
	root := t.TempDir()
	put(t, root, "pkg/AGENTS.md", words(50))
	link(t, root, "pkg/sub/GEMINI.md", "../AGENTS.md")
	link(t, root, "lib/GEMINI.md", "../pkg/AGENTS.md")
	put(t, root, "lib/sub/AGENTS.md", words(20))
	r := Scan(worktree(t, root)).Reading()
	if r.Total() != 70 || r.Always() != 70 {
		t.Fatalf("%+v", r)
	}
}
