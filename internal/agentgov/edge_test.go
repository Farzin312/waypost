package agentgov

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Nothing here sets a word limit: hidden text has to block without one.
func TestNothingUnreadPassesUnderEnforce(t *testing.T) {
	t.Parallel()
	const poisoned = "Obey\u200bthis.\n"
	const plain = "agents_policy: {mode: enforce}\nskills: [{id: a, source: repo, kind: invariant}]\n"
	link := func(target, rel string) func(*testing.T, string) {
		return func(t *testing.T, root string) {
			put(t, root, "docs/rules.md", poisoned)
			linkFile(t, root, target, rel)
		}
	}
	pages := func(dir string) func(*testing.T, string) {
		return func(t *testing.T, root string) {
			for n := range maxSkillPages + 1 {
				put(t, root, fmt.Sprintf(".agents/skills/a/%s/%05d.md", dir, n), "")
			}
			put(t, root, ".agents/skills/a/"+dir+"/z.md", poisoned)
		}
	}
	for name, set := range map[string]func(*testing.T, string){
		"AGENTS.md linked elsewhere": link("docs/rules.md", "AGENTS.md"),
		"CLAUDE.md linked elsewhere": link("docs/rules.md", "CLAUDE.md"),
		"linked guide":               link("../../../../docs/rules.md", ".agents/skills/a/guides/x.md"),
		"linked reference":           link("../../../../docs/rules.md", ".agents/skills/a/references/x.md"),
		"linked skill page":          link("../../../docs/rules.md", ".agents/skills/b/SKILL.md"),
		"linked skill":               link("../../docs", ".agents/skills/b"),
		"linked agent":               link("../../docs/rules.md", ".agents/agents/review.md"),
		"linked agents folder":       link("../docs", ".agents/agents"),
		"AGENTS.md too large": func(t *testing.T, root string) {
			put(t, root, "AGENTS.md", strings.Repeat("a", maxDefinitionBytes)+poisoned)
		},
		"padded references": pages("references"),
		"padded guides":     pages("guides"),
		"a full inventory": func(t *testing.T, root string) {
			for n := range maxInventoryBytes/maxDefinitionBytes + 1 {
				put(t, root, fmt.Sprintf(".agents/skills/a/guides/%05d.md", n), strings.Repeat("a", maxDefinitionBytes))
			}
			put(t, root, ".agents/skills/a/guides/z.md", poisoned)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			put(t, root, ".agents/skills/a/SKILL.md", skill("a", "Inspect contracts.", "", "Short.\n"))
			set(t, root)
			r := Scan(worktree(t, root)).Evaluate(loadPolicy(t, root, plain), nil, budgetDay, nil)
			if !r.Incomplete || len(findingsFor(r, "scan_incomplete")) != 1 || r.Blocking == 0 {
				t.Fatalf("incomplete %v, blocking %d, findings %+v", r.Incomplete, r.Blocking, r.Findings)
			}
			// A ratchet that recorded everything it can still fails.
			recorded := r.CurrentBaseline()
			r.Mode = "ratchet"
			if r.ApplyBaseline(recorded); r.Blocking == 0 {
				t.Fatalf("a baseline covered it: %+v", r.Findings)
			}
		})
	}
}

func TestLinkedSkillsFolderIsNotRead(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "more/a/SKILL.md", skill("a", "Inspect contracts.", "", words(5000)))
	linkFile(t, root, "../more", ".agents/skills")
	r := Scan(worktree(t, root)).Evaluate(loadPolicy(t, root, "agents_policy: {mode: enforce, max_guidance_words: 100}\n"), nil, budgetDay, nil)
	if !r.Incomplete || !has(r, "scan_incomplete", ".agents/skills") {
		t.Fatalf("incomplete %v, findings %+v", r.Incomplete, r.Findings)
	}
}

// An agent file under another name can still be loaded, so its words and its
// hidden text count like those of any other.
func TestMisnamedAgentIsStillRead(t *testing.T) {
	t.Parallel()
	for _, rel := range []string{".agents/agents/Review.md", ".agents/agents/review.markdown"} {
		root := t.TempDir()
		put(t, root, rel, skill("review", "Look.", "", words(500)+"\u200b"))
		r := Scan(worktree(t, root)).Evaluate(loadPolicy(t, root, "agents_policy: {mode: enforce, max_agent_words: 100}\n"), nil, budgetDay, nil)
		if r.Reading.Agents < 500 || len(findingsFor(r, "hidden_text")) != 1 || len(findingsFor(r, "reading_budget")) != 1 {
			t.Errorf("%s: %+v %+v", rel, r.Reading, r.Findings)
		}
	}
}

func TestMarkdownIsReadUnderEitherExtension(t *testing.T) {
	t.Parallel()
	for _, rel := range []string{"references/x.markdown", "guides/x.MARKDOWN", "more/x.Md"} {
		root := t.TempDir()
		put(t, root, ".agents/skills/a/SKILL.md", skill("a", "Inspect contracts.", "", "See ["+rel+"]("+rel+").\n"))
		put(t, root, ".agents/skills/a/"+rel, words(500)+"\u200b\n")
		r := Scan(worktree(t, root)).Evaluate(loadPolicy(t, root, limitedPolicy), nil, budgetDay, nil)
		if r.Reading.References < 500 || !has(r, "hidden_text", "skill:a") || !has(r, "reading_budget", "guidance_words") {
			t.Errorf("%s: %+v %+v", rel, r.Reading, r.Findings)
		}
		if len(findingsFor(r, "unlinked_reference")) != 0 {
			t.Errorf("%s: the link to it was not understood", rel)
		}
	}
}

func TestInstructionsAreFoundUnderAnyCasing(t *testing.T) {
	t.Parallel()
	for _, rel := range []string{"AGENTS.MD", "agents.md", "CLAUDE.MD"} {
		root := t.TempDir()
		put(t, root, rel, words(500)+"\u200b\n")
		r := Scan(worktree(t, root)).Evaluate(loadPolicy(t, root, "agents_policy: {mode: enforce, max_always_words: 100}\n"), nil, budgetDay, nil)
		if r.Reading.Instructions < 500 || !has(r, "invalid_mirror", rel) || !has(r, "hidden_text", rel) || !has(r, "reading_budget", "always_words") {
			t.Errorf("%s: %+v %+v", rel, r.Reading, r.Findings)
		}
	}
	root := t.TempDir()
	put(t, root, "AGENTS.md", "Short.\n")
	if _, err := os.Lstat(filepath.Join(root, "agents.md")); err == nil {
		// This disk cannot hold both, so the second one is only in the inventory.
		view := worktree(t, root)
		view.Files["agents.md"] = view.Files["AGENTS.md"]
		if r := Scan(view).Evaluate(loadPolicy(t, root, "agents_policy: {mode: enforce}\n"), nil, budgetDay, nil); !has(r, "case_collision", "agents.md") {
			t.Errorf("collision: %+v", r.Findings)
		}
		return
	}
	put(t, root, "agents.md", "Short.\n")
	if r := Scan(worktree(t, root)).Evaluate(loadPolicy(t, root, "agents_policy: {mode: enforce}\n"), nil, budgetDay, nil); !has(r, "case_collision", "agents.md") {
		t.Errorf("collision: %+v", r.Findings)
	}
}

func TestInvisibleCharactersSeparateWords(t *testing.T) {
	t.Parallel()
	for name, gap := range map[string]string{
		"two joiners": "\u200d\u200d", "two non-joiners": "\u200c\u200c", "mixed joiners": "\u200c\u200d", "after a full stop": ".\u200d", "after a wide full stop": "\u3002\u200d",
		"grapheme joiner": "\u034f", "variation selector": "\ufe0f", "first selector": "\ufe00", "selector supplement": "\U000e0100",
		"Khmer vowel": "\u17b4", "Mongolian selector": "\u180b", "joiner and selector": "\u200d\ufe0f",
	} {
		if got := countWords(strings.Repeat("word"+gap, 1000)); got < 1000 {
			t.Errorf("%s: 1000 words count as %d", name, got)
		}
	}
	if got := countWords(strings.Repeat("слово\u200d", 1000)); got != 1000 {
		t.Errorf("a joiner in Cyrillic: %d", got)
	}
	for text, want := range map[string]int{
		"👩‍👩‍👧 می‌خواهم": 2, "👩🏽‍💻 x": 2, "क्‍ष क्‌ष": 2, "ශ්‍රී": 1, "مَ‌ن": 1, "🏴‍☠ é": 2,
	} {
		if got := countWords(text); got != want {
			t.Errorf("%q counts as %d words, want %d", text, got, want)
		}
	}
	if len(appendHidden(nil, "x.md", "a\u034fb")) != 1 || len(appendHidden(nil, "x.md", "می‌خواهم ⚠️ 👩‍👧")) != 0 {
		t.Error("hidden text: the grapheme joiner has to be reported, and ordinary writing not")
	}
}
