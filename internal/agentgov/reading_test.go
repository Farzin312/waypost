package agentgov

import (
	"strings"
	"testing"
	"time"
)

func findingsFor(r Report, code string) (out []Finding) {
	for _, f := range r.Findings {
		if f.Code == code {
			out = append(out, f)
		}
	}
	return out
}

func TestReadingCountsWordsThatLinesHide(t *testing.T) {
	root := t.TempDir()
	const policy = "agents_policy: {mode: enforce%s}\nskills: [{id: long, source: repo, kind: invariant}, {id: short, source: repo, kind: invariant}]\nagents: [{id: critic, kind: invariant, purpose: context-isolation}]\n"
	cfg := loadPolicy(t, root, strings.Replace(policy, "%s", "", 1))
	const shared = "Keep the ledger beside the sheet so that every reader who opens either one can find the other without asking anybody."
	put(t, root, "AGENTS.md", "# Rules\n\nThree more words\n")
	put(t, root, ".agents/skills/long/SKILL.md", skill("long", "Inspect contracts.", "", strings.Repeat("word ", 2100)+"\nSee [detail](references/detail.md). "+shared+"\n"))
	put(t, root, ".agents/skills/long/references/detail.md", strings.Repeat("word ", 2600)+"\n")
	put(t, root, ".agents/skills/long/references/lost.md", "Nobody opens this.\n")
	put(t, root, ".agents/skills/short/SKILL.md", skill("short", "Inspect sheets.", "", "Short. "+strings.ReplaceAll(shared, "sheet", "[sheet](../long/references/detail.md)")+"\n"))
	put(t, root, ".agents/agents/critic.md", skill("critic", "Independent look.", "", "One two three.\n"))

	r := Scan(worktree(t, root)).Evaluate(cfg, nil, time.Now(), nil)
	if r.Reading.Instructions != 5 || r.Reading.Descriptions != 6 || r.Reading.Skills < 2100 || r.Reading.References != 2603 || r.Reading.Agents == 0 {
		t.Fatalf("reading = %+v", r.Reading)
	}
	if got := findingsFor(r, "reading_size"); len(got) != 2 {
		t.Fatalf("want the long skill and its long reference, got %+v", got)
	}
	if got := findingsFor(r, "unlinked_reference"); len(got) != 1 || !strings.Contains(got[0].Message, "lost.md") {
		t.Fatalf("unlinked = %+v", got)
	}
	// Its link points elsewhere, but it is the same sentence.
	put(t, root, ".agents/skills/short/SKILL.md", skill("short", "Inspect sheets.", "", "Short. "+shared+"\n"))
	r = Scan(worktree(t, root)).Evaluate(cfg, nil, time.Now(), nil)
	if got := findingsFor(r, "repeated_text"); len(got) != 1 || got[0].Measure != 2 {
		t.Fatalf("repeated = %+v", got)
	}
	if r.Blocking != 0 {
		t.Fatalf("advice must not block: %+v", r.Findings)
	}

	limited := loadPolicy(t, root, strings.Replace(policy, "%s", ", max_skill_words: 2000", 1))
	r = Scan(worktree(t, root)).Evaluate(limited, nil, time.Now(), nil)
	if r.Blocking != 1 || !has(r, "definition_size", "skill:long") {
		t.Fatalf("a chosen limit must block: %+v", r.Findings)
	}
}

func TestGrowthListsLargestChangeFirst(t *testing.T) {
	root := t.TempDir()
	write := func(a, b int) *Inventory {
		put(t, root, ".agents/skills/a/SKILL.md", skill("a", "Inspect contracts.", "", strings.Repeat("word ", a)))
		put(t, root, ".agents/skills/b/SKILL.md", skill("b", "Inspect sheets.", "", strings.Repeat("word ", b)))
		return Scan(worktree(t, root))
	}
	base := write(100, 100)
	if g := base.GrowthSince(base); g.Words != 0 || len(g.Pages) != 0 {
		t.Fatalf("unchanged tree grew: %+v", g)
	}
	g := write(110, 60).GrowthSince(base)
	if g.Words != -30 || len(g.Pages) != 2 || g.Pages[0].Words != -40 || g.Pages[1].Words != 10 {
		t.Fatalf("growth = %+v", g)
	}
}
