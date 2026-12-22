package agentgov

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Farzin312/waypost/internal/config"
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
	// The short skill links a word of the sentence, but it is the same sentence.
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

func TestSkillNamedReferencesIsASkill(t *testing.T) {
	root := t.TempDir()
	cfg := loadPolicy(t, root, "agents_policy: {mode: enforce, max_skill_words: 50}\nskills: [{id: references, source: repo, kind: invariant}]\n")
	put(t, root, ".agents/skills/references/SKILL.md", skill("references", "Inspect citations.", "", strings.Repeat("word ", 60)+"\n[detail](references/detail.md)\n"))
	put(t, root, ".agents/skills/references/references/detail.md", "Three more words\n")
	r := Scan(worktree(t, root)).Evaluate(cfg, nil, time.Now(), nil)
	if r.Reading.References != 3 || r.Reading.Skills < 60 {
		t.Fatalf("reading = %+v", r.Reading)
	}
	if got := findingsFor(r, "definition_size"); len(got) != 1 || got[0].Subject != "skill:references" || got[0].Advisory || r.Blocking != 1 {
		t.Fatalf("the limit was bypassed: %+v", r.Findings)
	}
	if got := findingsFor(r, "unlinked_reference"); len(got) != 0 {
		t.Fatalf("unlinked = %+v", got)
	}
}

func TestVetSkillEnforcesWordLimit(t *testing.T) {
	root := t.TempDir()
	candidate := config.SkillRef{Source: "repo", Kind: "invariant", Trigger: "on-demand"}
	files := map[string][]byte{"SKILL.md": []byte(skill("wordy", "Inspect contracts.", "", strings.Repeat("word ", 60)+"\n"))}
	for policy, blocking := range map[string]int{"": 0, ", max_skill_words: 100": 0, ", max_skill_words: 50": 1} {
		cfg := loadPolicy(t, root, "agents_policy: {mode: enforce"+policy+"}\n")
		_, r := Scan(worktree(t, root)).VetSkill(cfg, candidate, files, false, time.Now())
		if r.Blocking != blocking || has(r, "definition_size", "skill:wordy") != (blocking == 1) {
			t.Errorf("policy %q: %+v", policy, r.Findings)
		}
	}
}

func TestGrowthIsUnknownAfterAPartialScan(t *testing.T) {
	root := t.TempDir()
	scan := func(rel, text string) *Inventory {
		put(t, root, rel, text)
		return Scan(worktree(t, root))
	}
	huge := strings.Repeat("word ", maxDefinitionBytes/5+1)
	const guide, reference = ".agents/skills/a/SKILL.md", ".agents/skills/a/references/b.md"
	scan("AGENTS.md", "One two three\n")
	scan(guide, skill("a", "Inspect contracts.", "", "Read [b](references/b.md).\n"))
	whole := scan(reference, "One two three\n")
	for _, rel := range []string{"AGENTS.md", guide, reference} {
		before := string(must(whole.view.Read(rel, maxDefinitionBytes)))
		partial := scan(rel, huge)
		for name, g := range map[string]Growth{"head": partial.GrowthSince(whole), "base": whole.GrowthSince(partial)} {
			if !g.Incomplete || g.Unread != rel || g.Words != 0 || g.Pages == nil || len(g.Pages) != 0 {
				t.Errorf("%s unread in %s: %+v", rel, name, g)
			}
		}
		scan(rel, before)
	}
	if g := Scan(worktree(t, root)).GrowthSince(whole); g.Incomplete || g.Unread != "" {
		t.Fatalf("a whole scan is complete: %+v", g)
	}
}

func must(raw []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return raw
}

func TestReferenceLinksResolveFromTheirPage(t *testing.T) {
	root := t.TempDir()
	cfg := loadPolicy(t, root, "agents_policy: {mode: warn}\n")
	body := func(id, text string) {
		put(t, root, ".agents/skills/"+id+"/SKILL.md", skill(id, "Inspect "+id+".", "", text+"\n"))
	}
	reference := func(rel string) { put(t, root, ".agents/skills/"+rel, "Detail.\n") }
	body("a", "Read [audit](references/audit.md#intro), [guide](references/my%20guide.md), [spaced](<references/two words.md>), [nested](references/sub/note.md), [ext](https://example.com/a/references/vendor.md) and `bare.md`.\n\n[late]: references/late.md")
	for _, name := range []string{"audit", "my guide", "two words", "bare", "late", "chained", "vendor", "shadow"} {
		reference("a/references/" + name + ".md")
	}
	put(t, root, ".agents/skills/a/references/sub/note.md", "See [local](shadow.md).\n")
	reference("a/references/sub/shadow.md")
	put(t, root, ".agents/skills/a/references/audit.md", "Then [chained](chained.md) and [far](../../c/references/far.md).\n")
	body("b", "Body.")
	put(t, root, ".agents/skills/b/references/audit.md", "This is audit.md.\n")
	reference("b/references/bare.md")
	body("c", "Body.")
	for _, name := range []string{"far", "path", "unique", "agent"} {
		reference("c/references/" + name + ".md")
	}
	put(t, root, "AGENTS.md", "Open .agents/skills/c/references/path.md, unique.md and audit.md.\n")
	put(t, root, ".agents/agents/critic.md", skill("critic", "Independent look.", "", "Start with c/references/agent.md.\n"))

	var got []string
	for _, f := range findingsFor(Scan(worktree(t, root)).Evaluate(cfg, nil, time.Now(), nil), "unlinked_reference") {
		rel, _, _ := strings.Cut(f.Message, " is not named")
		got = append(got, rel)
	}
	slices.Sort(got)
	want := []string{
		".agents/skills/a/references/shadow.md",
		".agents/skills/a/references/vendor.md",
		".agents/skills/b/references/audit.md",
		".agents/skills/b/references/bare.md",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("unlinked = %q, want %q", got, want)
	}
}

func TestReadingFindingsAreBounded(t *testing.T) {
	root := t.TempDir()
	cfg := loadPolicy(t, root, "agents_policy: {mode: warn}\n")
	put(t, root, ".agents/skills/a/SKILL.md", skill("a", "Inspect contracts.", "", "Body.\n"))
	const pages = 300
	sentence := strings.Repeat("again ", repeatedWords)
	for n := range pages {
		text := ""
		if n%2 == 0 {
			text = sentence
		}
		put(t, root, fmt.Sprintf(".agents/skills/a/references/%03d.md", n), text)
	}
	r := Scan(worktree(t, root)).Evaluate(cfg, nil, time.Now(), nil)
	got := findingsFor(r, "unlinked_reference")
	if len(got) != maxAdvice+1 || !slices.ContainsFunc(got, func(f Finding) bool {
		return f.Subject == "guidance" && f.Measure == pages-maxAdvice && strings.HasPrefix(f.Message, "290 more")
	}) {
		t.Fatalf("%d findings do not name what they omit: %+v", len(got), got)
	}
	repeated := findingsFor(r, "repeated_text")
	if len(repeated) != 1 || repeated[0].Measure != pages/2 || !strings.Contains(repeated[0].Message, "and 145 more") || len(repeated[0].Message) > 400 {
		t.Fatalf("repeated = %+v", repeated)
	}
}
