package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/config"
)

func newFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	mustGit(t, dir, "init", "-b", "main")
	for _, rel := range []string{"api/a.go", "web/a.go"} {
		mustWriteFile(t, filepath.Join(dir, rel), "package a\n")
	}
	frozenFixture(t, dir, `# keep this comment
agents_policy: {mode: enforce}
components:
  - {id: api, root: api, paths: ["api/**"]}
  - {id: web, root: web, paths: ["web/**"]}
`)
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-qm", "base")
	return dir
}

func TestSkillNewPreviewsThenCreates(t *testing.T) {
	dir := newFixture(t)
	before := snapshot(t, dir)
	args := []string{"skills", "new", "api-errors", "--dir", dir, "--trigger", "auto", "--paths", "api/**", "--components", "web",
		"--description", "Use when changing how handlers report errors. Skip when editing page layout.", "--claude-mirror"}
	preview := string(command(t, 0, args...))
	for _, want := range []string{"DRY-RUN skill api-errors", ".agents/skills/api-errors/SKILL.md", "Skip when editing page layout", "trigger: auto", "Preview only"} {
		if !strings.Contains(preview, want) {
			t.Errorf("preview lacks %q:\n%s", want, preview)
		}
	}
	sameTree(t, dir, before)
	if runtime.GOOS == "windows" {
		args = slices.DeleteFunc(args, func(arg string) bool { return arg == "--claude-mirror" })
	}
	if r := decodeJSON[newDefinitionReport](t, command(t, 0, append(args, "--apply", "--format", "json")...)); r.Status != "CREATED" || !r.LockRefreshed || len(r.Findings) != 0 {
		t.Fatalf("%+v", r)
	}
	entries, err := os.ReadDir(filepath.Join(dir, ".agents/skills/api-errors"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("the folder holds more than its page: %v %v", entries, err)
	}
	if runtime.GOOS != "windows" {
		if target, err := os.Readlink(filepath.Join(dir, ".claude/skills/api-errors")); err != nil || target != "../../.agents/skills/api-errors" {
			t.Fatalf("mirror %q, %v", target, err)
		}
	}
	cfg := effectiveConfig(t, dir)
	n := slices.IndexFunc(cfg.Skills, func(s config.SkillRef) bool { return s.ID == "api-errors" })
	if n < 0 || cfg.Skills[n].Kind != "invariant" || cfg.Skills[n].Trigger != "auto" || !slices.Equal(cfg.Skills[n].Components, []string{"web"}) {
		t.Fatalf("registration: %+v", cfg.Skills)
	}
	if !strings.Contains(readTestFile(t, dir, config.ConfigFileName), "# keep this comment") {
		t.Fatal("rewrote the policy file")
	}
	mustGit(t, dir, "add", "-A")
	command(t, 0, "sync", "--check", "--offline", "--dir", dir)
	command(t, 0, "skills", "--check", "--offline", "--dir", dir)
	if out := string(command(t, 0, "skills", "route", "api/a.go", "--expect", "api-errors", "--dir", dir)); !strings.Contains(out, "selected  skill:api-errors") {
		t.Fatalf("a new automatic skill is not routed: %s", out)
	}
	created := snapshot(t, dir)
	command(t, 1, "skills", "new", "api-errors", "--dir", dir, "--apply")
	sameTree(t, dir, created)
}

func TestSkillNewCreatesAgentsAndCrutches(t *testing.T) {
	dir := newFixture(t)
	command(t, 0, "skills", "new", "--agent", "log-reader", "--read-only", "--dir", dir, "--apply")
	command(t, 0, "skills", "new", "slow-build", "--kind", "crutch", "--review-after", "2999-01-31", "--drop-when", "The build takes a minute.", "--dir", dir, "--apply")
	if text := readTestFile(t, dir, ".agents/agents/log-reader.md"); !strings.Contains(text, "tools: [Read, Grep, Glob]") || !strings.Contains(text, "Use when") || !strings.Contains(text, "Skip when") {
		t.Fatalf("agent:\n%s", text)
	}
	cfg := effectiveConfig(t, dir)
	if len(cfg.Agents) != 1 || cfg.Agents[0].Purpose != "context-isolation" || !cfg.Agents[0].ReadOnly || cfg.Agents[0].Trigger == "auto" {
		t.Fatalf("agents: %+v", cfg.Agents)
	}
	if s := cfg.Skills[len(cfg.Skills)-1]; s.ID != "slow-build" || s.ReviewAfter != "2999-01-31" || s.DropWhen != "The build takes a minute." {
		t.Fatalf("crutch: %+v", s)
	}
	mustGit(t, dir, "add", "-A")
	command(t, 0, "skills", "--check", "--offline", "--dir", dir)
}

func TestSkillNewRefusesWithoutWriting(t *testing.T) {
	dir := newFixture(t)
	before := snapshot(t, dir)
	for name, args := range map[string][]string{
		"capitals": {"Api"}, "path": {"../api"}, "no id": {}, "two ids": {"one", "two"}, "undated crutch": {"x", "--kind", "crutch"},
		"past crutch": {"x", "--kind", "crutch", "--review-after", "2020-01-01"}, "bad date": {"x", "--review-after", "soon"},
		"bad kind": {"x", "--kind", "rule"}, "bad purpose": {"x", "--agent", "--purpose", "speed"}, "purpose of a skill": {"x", "--purpose", "tool-restriction"},
		"auto without scope":  {"x", "--trigger", "auto", "--description", "Use when changing api handlers. Skip when changing web pages."},
		"auto without bounds": {"x", "--trigger", "auto", "--paths", "api/**", "--description", "Handles things."}, "escaping glob": {"x", "--paths", "../**"},
	} {
		t.Run(name, func(t *testing.T) {
			command(t, 2, append([]string{"skills", "new", "--dir", dir, "--apply"}, args...)...)
		})
	}
	command(t, 1, "skills", "new", "x", "--components", "nobody", "--dir", dir, "--apply")
	sameTree(t, dir, before)
	mustWriteFile(t, filepath.Join(dir, ".waypost.lock"), "not a lock\n")
	broken := snapshot(t, dir)
	command(t, 1, "skills", "new", "x", "--dir", dir, "--apply")
	sameTree(t, dir, broken)
}

func TestSkillsRouteIsACheck(t *testing.T) {
	dir := newFixture(t)
	command(t, 0, "skills", "new", "api-errors", "--dir", dir, "--trigger", "auto", "--paths", "api/**",
		"--description", "Use when changing how handlers report errors. Skip when editing page layout.", "--apply")
	command(t, 0, "skills", "new", "page-copy", "--dir", dir, "--apply")
	route := func(exit int, args ...string) routeReport {
		t.Helper()
		return decodeJSON[routeReport](t, command(t, exit, append(append([]string{"skills", "route", "--dir", dir, "--offline"}, args...), "--format", "json")...))
	}
	r := route(0, "api/a.go", "--expect", "api-errors", "--forbid", "page-copy")
	if r.Status != "PASS" || len(r.Cases) != 1 || len(r.Cases[0].Selected) != 1 || len(r.Cases[0].Rejected) != 1 || r.Cases[0].Rejected[0].Reason != "on-demand" {
		t.Fatalf("%+v", r)
	}
	if r = route(1, "web/a.go", "--expect", "api-errors"); !strings.Contains(strings.Join(r.Cases[0].Failures, "\n"), "scope_miss") {
		t.Fatalf("%+v", r)
	}
	route(1, "api/a.go", "--forbid", "skill:api-errors")
	route(1, "api/a.go", "--expect", "nobody")
	if r = route(0, "api/a.go", "--forbid", "nobody"); len(r.Warnings) == 0 {
		t.Fatal("a forbidden id that does not exist proves nothing")
	}
	// The route is what an agent gets, not a second opinion about it.
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-qm", "skills")
	mustWriteFile(t, filepath.Join(dir, "api/a.go"), "package a\n\nvar x = 1\n")
	if changed := decodeJSON[ContextChanged](t, command(t, 0, "context", "--changed", "--dir", dir, "--format", "json")); len(changed.AutoEntries) != 1 || changed.AutoEntries[0].ID != "api-errors" {
		t.Fatalf("context lists %+v", changed.AutoEntries)
	}

	fixture := filepath.Join(dir, "routes.yaml")
	mustWriteFile(t, fixture, "cases:\n  - {name: handlers, paths: [api/a.go], expect: [api-errors]}\n  - {name: pages, paths: [web/a.go], forbid: [api-errors]}\n")
	if r = route(0, "--from", "routes.yaml"); len(r.Cases) != 2 {
		t.Fatalf("%+v", r)
	}
	mustWriteFile(t, fixture, "cases:\n  - {name: handlers, paths: [web/a.go], expect: [api-errors]}\n")
	route(1, "--from", "routes.yaml")
	for name, text := range map[string]string{"multiple documents": "cases: [{paths: [api/a.go], expect: [api-errors]}]\n---\ncases: [{paths: [web/a.go], expect: [api-errors]}]", "asserts nothing": "cases: [{paths: [a]}]", "no cases": "cases: []", "unknown key": "cases: [{paths: [a], expects: [b]}]", "outside": "cases: [{paths: [../a], expect: [b]}]"} {
		t.Run(name, func(t *testing.T) {
			mustWriteFile(t, fixture, text+"\n")
			command(t, 2, "skills", "route", "--dir", dir, "--from", "routes.yaml")
		})
	}
	command(t, 2, "skills", "route", "--dir", dir)
	command(t, 2, "skills", "route", "--dir", dir, "--from", "../routes.yaml")
}

func TestSkillsRouteWithoutPolicy(t *testing.T) {
	dir := newFixture(t)
	frozenFixture(t, dir, `skills:
  - {id: handlers, source: repo, kind: invariant, trigger: auto, paths: ["api/**"]}
`)
	mustWriteFile(t, filepath.Join(dir, ".agents/skills/handlers/SKILL.md"), corpusSkill("handlers", "Use when editing request handlers. Skip when styling pages."))
	mustWriteFile(t, filepath.Join(dir, "api/a.go"), "package a\nvar x = 1\n")
	if c := decodeJSON[ContextChanged](t, command(t, 0, "context", "--changed", "--dir", dir, "--format", "json")); len(c.AutoEntries) != 0 {
		t.Fatalf("context selected %+v", c.AutoEntries)
	}
	for flag, exit := range map[string]int{"--expect": 1, "--forbid": 0} {
		t.Run(flag, func(t *testing.T) {
			r := decodeJSON[routeReport](t, command(t, exit, "skills", "route", "api/a.go", flag, "handlers", "--dir", dir, "--format", "json"))
			c := r.Cases[0]
			if len(c.Selected) != 0 || len(c.Rejected) != 1 || c.Rejected[0].Reason != "policy_disabled" || !strings.Contains(c.Rejected[0].Detail, "agents_policy") {
				t.Fatalf("%+v", c)
			}
		})
	}
}

func TestSkillNewRefusesReadingOverrun(t *testing.T) {
	for _, limit := range []string{"max_agent_words", "max_guidance_words", "max_always_words"} {
		t.Run(limit, func(t *testing.T) {
			dir := newFixture(t)
			frozenFixture(t, dir, "agents_policy: {mode: enforce, "+limit+": 1}\n")
			before := snapshot(t, dir)
			args := []string{"skills", "new", "log-reader", "--dir", dir, "--apply", "--format", "json"}
			if limit == "max_agent_words" {
				args = append(args, "--agent")
			}
			r := decodeJSON[newDefinitionReport](t, command(t, 1, args...))
			if len(r.Findings) != 1 || r.Findings[0].Code != "reading_budget" || r.Findings[0].Advisory {
				t.Fatalf("%+v", r)
			}
			sameTree(t, dir, before)
		})
	}
	t.Run("warn mode allows creation with advisory", func(t *testing.T) {
		dir := newFixture(t)
		frozenFixture(t, dir, "agents_policy: {mode: warn, max_guidance_words: 1}\n")
		r := decodeJSON[newDefinitionReport](t, command(t, 0, "skills", "new", "log-reader", "--dir", dir, "--apply", "--format", "json"))
		if r.Status != "CREATED" || len(r.Findings) != 1 || r.Findings[0].Code != "reading_budget" || !r.Findings[0].Advisory {
			t.Fatalf("%+v", r)
		}
	})
}
