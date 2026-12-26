package agentgov

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Farzin312/waypost/internal/config"
)

func deadLinks(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	for _, f := range findingsFor(evaluate(t, root, &config.Config{}), "dead_guidance_link") {
		if !f.Advisory || baselineCode(f.Code) {
			t.Errorf("a dead link must only advise: %+v", f)
		}
		out = append(out, f.Subject+" "+f.Message)
	}
	return out
}

func TestDeadGuidanceLinks(t *testing.T) {
	for name, tc := range map[string]struct {
		text string
		dead []string // targets
	}{
		"inline":             {"See [a](docs/gone.md).", []string{"docs/gone.md"}},
		"directory":          {"[a](docs/) and [b](docs) and [c](missing/)", []string{"missing/"}},
		"anchor and query":   {"[a](docs/a.md#part) [b](docs/gone.md#part) [c](#here) [d](docs/a.md?x=1)", []string{"docs/gone.md"}},
		"line number":        {"[a](docs/a.md:12) [b](docs/gone.go:12)", []string{"docs/gone.go"}},
		"image and title":    {"![a](docs/gone.png \"A title\")", []string{"docs/gone.png"}},
		"angle brackets":     {"[a](<docs/a b.md>) [b](<docs/gone b.md>)", []string{"docs/gone b.md"}},
		"escaped space":      {"[a](docs/a%20b.md) [b](docs/gone%20b.md)", []string{"docs/gone b.md"}},
		"parentheses":        {"[a](app/(auth)/page.tsx) [b](app/(gone)/page.tsx)", []string{"app/(gone)/page.tsx"}},
		"reference":          {"[a][x]\n\n[x]: docs/gone.md\n[y]: docs/a.md", []string{"docs/gone.md"}},
		"footnote":           {"text[^1]\n\n[^1]: docs/gone.md says so", nil},
		"not a definition":   {"[x]: docs/gone.md is where it used to live", nil},
		"other places":       {"[a](https://x.test/gone.md) [b](mailto:a@x.test) [c](tel:+1) [d](//x.test/a.md) [e](/abs/a.md) [f](~/a.md)", nil},
		"outside":            {"[a](../other/a.md)", nil},
		"placeholders":       {"[a](docs/<name>.md) [b](docs/{id}.md) [c](docs/NNNN-title.md) [d](path/to/file.md) [e](docs/*.md) [f](...)", nil},
		"plain word":         {"[a](url) [b](LICENSE)", nil},
		"fence":              {"```md\n[a](docs/gone.md)\n@docs/gone.md\n```\n~~~\n[a](docs/gone.md)\n~~~", nil},
		"code span":          {"Write `[a](docs/gone.md)` or `@docs/gone.md`.", nil},
		"code label":         {"[`a`](docs/gone.md)", []string{"docs/gone.md"}},
		"comment":            {"<!-- [a](docs/gone.md)\n\n- [b](docs/gone.md) --> [c](docs/lost.md)", []string{"docs/lost.md"}},
		"code after comment": {"<!-- note\n\n- more --> Write `[a](docs/gone.md)`, not [b](docs/lost.md).", []string{"docs/lost.md"}},
		"tick in a comment":  {"<!-- a ` tick --> [a](docs/gone.md) and `[b](docs/lost.md)`", []string{"docs/gone.md"}},
		"comment in code":    {"Write `<!--` first, then [a](docs/gone.md).", []string{"docs/gone.md"}},
		"escaped bracket":    {`\[a\](docs/gone.md)`, nil},
		"not a link":         {"list[0](some words here)", nil},
		"free text":          {"Read docs/gone.md and `docs/gone.md`.", nil},
		"below a symlink":    {"[a](linked/anything.md)", nil},
		"import":             {"@docs/a.md\n@docs/gone.md", []string{"docs/gone.md"}},
		"import in prose":    {"See @docs/gone.md, then @./lost.", []string{"docs/gone.md", "./lost"}},
		"not an import":      {"@scope/pkg\n@types/node me@x.test @someone @app.route @~/.claude/x.md @docs/lib", nil},
		"quoted and in list": {"> - [a](docs/gone.md)", []string{"docs/gone.md"}},
		"repeated":           {"[a](docs/gone.md)\n\n[b](docs/gone.md)", []string{"docs/gone.md"}},
	} {
		root := t.TempDir()
		for _, rel := range []string{"docs/a.md", "docs/a b.md", "app/(auth)/page.tsx"} {
			put(t, root, rel, "x\n")
		}
		link(t, root, "linked", "docs")
		put(t, root, "AGENTS.md", tc.text+"\n")
		got := deadLinks(t, root)
		if len(got) != len(tc.dead) {
			t.Errorf("%s: got %q, want %q", name, got, tc.dead)
			continue
		}
		for n, target := range tc.dead {
			if !strings.Contains(got[n], target+",") {
				t.Errorf("%s: got %q, want %q", name, got[n], target)
			}
		}
	}
}

func TestDeadLinksByPage(t *testing.T) {
	root := t.TempDir()
	put(t, root, "docs/a.md", "x\n")
	put(t, root, "GEMINI.md", "one\n\ntwo\n[a](gone-gemini.md)\n")
	put(t, root, "README.md", "[a](gone-readme.md)\n")
	put(t, root, ".agents/skills/demo/SKILL.md", skill("demo", "Do a thing. Use when needed.", "",
		"[a](references/gone.md) [b](gone-skill.md) [c](docs/a.md) [d](../../../docs/a.md) [e](../../../docs/gone.md)\n"))
	put(t, root, ".agents/skills/demo/references/more.md", "[a](../SKILL.md) [b](gone-reference.md)\n")
	put(t, root, ".agents/skills/demo/extra.md", "[a](gone-extra.md)\n")
	put(t, root, ".agents/skills/demo/assets/page.md", "[a](gone-asset.md)\n")
	got := strings.Join(deadLinks(t, root), "\n")
	for _, want := range []string{"GEMINI.md line 4 links to gone-gemini.md", "../../../docs/gone.md, which does not exist", "gone-skill.md, which does not exist",
		"docs/a.md, which exists only from the repository root", "gone-reference.md", "extra.md line 1 links to gone-extra.md"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	for _, other := range []string{"references/gone.md", "gone-readme.md", "gone-asset.md", "../SKILL.md"} {
		if strings.Contains(got, other) {
			t.Errorf("unexpected %q in\n%s", other, got)
		}
	}
}

func TestDeadLinksAreBoundedAndAreNotAnInventory(t *testing.T) {
	root := t.TempDir()
	var text strings.Builder
	for n := range maxAdvice + 5 {
		fmt.Fprintf(&text, "- [a](gone/%d.md)\n", n)
	}
	put(t, root, "AGENTS.md", text.String())
	got := deadLinks(t, root)
	if len(got) != maxAdvice+1 || !slices.ContainsFunc(got, func(s string) bool { return strings.HasPrefix(s, "guidance 5 more") }) {
		t.Errorf("%q", got)
	}
	if Scan(worktree(t, root)).HasInventory() {
		t.Error("a dead link in AGENTS.md must not switch governance on")
	}
}

func TestLongPagesStayFast(t *testing.T) {
	for _, text := range []string{strings.Repeat("](", 100_000), strings.Repeat("<!--x-->", 30_000), strings.Repeat("<!--`-->`", 30_000), strings.Repeat("[a](b/c.md)\n", 20_000), strings.Repeat("](((", 80_000)} {
		started := time.Now()
		guidanceLinks(text)
		if took := time.Since(started); took > 5*time.Second {
			t.Errorf("%.8q took %s", text, took)
		}
	}
}

// Each of these took half a second when a link looked back, or ahead, over the
// whole page.
func TestLinkSearchIsLinear(t *testing.T) {
	for name, text := range map[string]string{
		"late opening bracket": strings.Repeat("](", 250_000) + "[",
		"open angle bracket":   "[" + strings.Repeat("](<", 170_000),
	} {
		best := time.Hour
		for range 5 { // a busy machine should not decide the result
			started := time.Now()
			inlineTargets(text, func(int, string) { t.Errorf("%s is not a link", name) })
			best = min(best, time.Since(started))
		}
		if best > 300*time.Millisecond {
			t.Errorf("%s took %s", name, best)
		}
	}
	for length, want := range map[int]bool{maxDestination: true, maxDestination + 1: false} {
		if _, ok := linkDestination("<" + strings.Repeat("a", length) + ">)"); ok != want {
			t.Errorf("%d bytes: %t", length, ok)
		}
	}
}

func TestNextReviewCountsRetirements(t *testing.T) {
	cfg := &config.Config{Retirements: []config.Retirement{{ID: "a", ReviewAfter: "2027-03-01"}, {ID: "b"}, {ID: "c", ReviewAfter: "2026-01-01"}}}
	if got := NextReview(cfg, time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)); got != "2027-03-01" {
		t.Error(got)
	}
}
