package agentgov

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func linkFile(t *testing.T, root, target, rel string) {
	t.Helper()
	name := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
}

const limitedPolicy = "agents_policy: {mode: enforce, max_always_words: 200, max_guidance_words: 300}\nskills: [{id: a, source: repo, kind: invariant}]\n"

func TestNoPageEscapesAWordLimit(t *testing.T) {
	t.Parallel()
	hidden := func(gap string) string { return strings.Repeat("word"+gap, 5000) }
	for name, tc := range map[string]struct {
		code, subject string // the blocking finding
		incomplete    bool
		set           func(t *testing.T, root string)
	}{
		"AGENTS.md linked elsewhere": {"scan_incomplete", "AGENTS.md", true, func(t *testing.T, root string) {
			put(t, root, "docs/rules.md", words(5000))
			linkFile(t, root, "docs/rules.md", "AGENTS.md")
		}},
		"both files linked to each other": {"scan_incomplete", "AGENTS.md", true, func(t *testing.T, root string) {
			linkFile(t, root, "CLAUDE.md", "AGENTS.md")
			linkFile(t, root, "AGENTS.md", "CLAUDE.md")
		}},
		"AGENTS.md with zero-width spaces": {"hidden_text", "AGENTS.md", false, func(t *testing.T, root string) {
			put(t, root, "AGENTS.md", hidden("\u200b"))
		}},
		"AGENTS.md with NUL bytes": {"hidden_text", "AGENTS.md", false, func(t *testing.T, root string) {
			put(t, root, "AGENTS.md", hidden("\x00"))
		}},
		"CLAUDE.md with broken bytes": {"scan_incomplete", "CLAUDE.md", true, func(t *testing.T, root string) {
			put(t, root, "CLAUDE.md", hidden("\xff"))
		}},
		"AGENTS.md with joiners": {"reading_budget", "always_words", false, func(t *testing.T, root string) {
			put(t, root, "AGENTS.md", hidden("\u200d"))
		}},
		"AGENTS.md with blank letters": {"reading_budget", "always_words", false, func(t *testing.T, root string) {
			put(t, root, "AGENTS.md", hidden("\u3164"))
		}},
		"uppercase page": {"reading_budget", "guidance_words", false, func(t *testing.T, root string) {
			put(t, root, ".agents/skills/a/references/BIG.MD", words(5000))
		}},
		"page in a dot folder": {"reading_budget", "guidance_words", false, func(t *testing.T, root string) {
			put(t, root, ".agents/skills/a/.more/review.md", words(5000))
		}},
		"linked page": {"scan_incomplete", ".agents/skills/a/references/x.md", true, func(t *testing.T, root string) {
			put(t, root, "docs/rules.md", words(5000))
			linkFile(t, root, "../../../../docs/rules.md", ".agents/skills/a/references/x.md")
		}},
		"linked folder": {"scan_incomplete", ".agents/skills/a/more", true, func(t *testing.T, root string) {
			put(t, root, "docs/rules.md", words(5000))
			linkFile(t, root, "../../../docs", ".agents/skills/a/more")
		}},
		"too many empty pages": {"scan_incomplete", "", true, func(t *testing.T, root string) {
			for n := range maxSkillPages + 1 {
				put(t, root, fmt.Sprintf(".agents/skills/a/guides/%05d.md", n), "")
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			put(t, root, ".agents/skills/a/SKILL.md", skill("a", "Inspect contracts.", "", "Short.\n"))
			tc.set(t, root)
			r := Scan(worktree(t, root)).Evaluate(loadPolicy(t, root, limitedPolicy), nil, budgetDay, nil)
			found := false
			for _, f := range r.Findings {
				found = found || f.Code == tc.code && !f.Advisory && (tc.subject == "" || f.Subject == tc.subject)
			}
			if !found || r.Blocking == 0 || r.Incomplete != tc.incomplete {
				t.Fatalf("incomplete %v, blocking %d, findings %+v", r.Incomplete, r.Blocking, r.Findings)
			}
		})
	}
}

func TestLinkedInstructionsCountOnce(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "AGENTS.md", "\ufeffKeep 👩‍👩‍👧 and می‌خواهم here.\n")
	linkFile(t, root, "AGENTS.md", "CLAUDE.md")
	r := Scan(worktree(t, root)).Evaluate(loadPolicy(t, root, limitedPolicy+"agents: []\n"), nil, budgetDay, nil)
	if r.Reading.Instructions != 5 || r.Incomplete || len(findingsFor(r, "hidden_text"))+len(findingsFor(r, "scan_incomplete")) != 0 {
		t.Fatalf("%+v %+v", r.Reading, r.Findings)
	}
	if !has(r, "missing_definition", "skill:a") {
		t.Fatal("the fixture policy did not load")
	}
}

// Every length of backtick run opens a span that nothing closes.
func TestUnmatchedBacktickLengthsAreLinear(t *testing.T) {
	var distinct strings.Builder
	for n := 2; n <= 251; n++ {
		distinct.WriteString(strings.Repeat("`", n) + "x")
	}
	quickest := func(text string) time.Duration {
		best := time.Hour
		for range 3 {
			start := time.Now()
			codeSpans(text)
			maskExamples(text, false)
			inlineCrutches(text)
			best = min(best, time.Since(start))
		}
		return best
	}
	// Every failed lookup had to walk past these.
	tail := strings.Repeat("`a", 500_000)
	plain, hard := quickest("`` a"+tail), quickest(distinct.String()+tail)
	if hard > 6*plain+50*time.Millisecond {
		t.Fatalf("%v with 250 unmatched lengths, %v with one", hard, plain)
	}
	for text, want := range map[string]int{"`a` ``b` c``": 2, "\\``a` b`": 1, "``a` b": 0, "`a``b`": 1} {
		if got := codeSpans(text); len(got) != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}
