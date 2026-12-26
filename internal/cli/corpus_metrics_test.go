package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/archgraph"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/decisions"
	"github.com/Farzin312/waypost/internal/guard"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/staleness"
	"github.com/Farzin312/waypost/internal/syncer"
	"github.com/Farzin312/waypost/internal/verify"
)

// The corpus runs whole commands over small repositories of different shapes.
// It needs no network, no model and no toolchain besides Git. Each shape is
// checked twice: a clean tree may block nothing, and a seeded fault must show.

const (
	maxPointerWords   = 260
	maxContextWords   = 400
	maxContextBytes   = 16 << 10
	maxGrowthDuration = 15 * time.Second // generous: it also runs with the race detector on shared CI machines
	growthFiles       = 500
)

type corpusRepo struct {
	*testing.T
	dir string
}

func corpus(t *testing.T, files map[string]string) corpusRepo {
	t.Helper()
	t.Parallel()
	c := corpusRepo{t, t.TempDir()}
	mustGit(t, c.dir, "init", "-q", "-b", "main")
	c.write(files)
	return c
}

func (c corpusRepo) write(files map[string]string) {
	c.Helper()
	for rel, text := range files {
		mustWriteFile(c.T, filepath.Join(c.dir, rel), text)
	}
}

func (c corpusRepo) commit(message string) {
	c.Helper()
	mustGit(c.T, c.dir, "add", "-A")
	mustGit(c.T, c.dir, "commit", "-q", "--allow-empty", "-m", message)
}

// run executes one command against the repository.
func (c corpusRepo) run(exit int, args ...string) string {
	c.Helper()
	return string(command(c.T, exit, append(args, "--dir", c.dir)...))
}

func inspect[T any](c corpusRepo, exit int, args ...string) T {
	c.Helper()
	return decodeJSON[T](c.T, []byte(c.run(exit, append(args, "--format", "json")...)))
}

// TestCorpus aggregates the independent archetypes after their parallel runs.
func TestCorpus(t *testing.T) {
	var m corpusMetrics
	t.Cleanup(func() {
		hits, total, unexpected := m.detected.Load(), m.total.Load(), m.unexpected.Load()
		t.Logf("seeded faults detected %d/%d, unexpected false positives %d", hits, total, unexpected)
		if hits != total || unexpected != 0 {
			t.Error("corpus requires full recall and zero unexpected findings")
		}
	})
	t.Run("Greenfield", m.greenfield)
	t.Run("PolyglotMonorepo", m.polyglotMonorepo)
	t.Run("BrownfieldDebt", m.brownfieldDebt)
	t.Run("UnparsedLanguages", m.unparsedLanguages)
	t.Run("NativeMedia", m.nativeMedia)
	t.Run("Adversarial", m.adversarial)
}

type corpusMetrics struct{ detected, total, unexpected atomic.Int32 }

func (m *corpusMetrics) seed(t *testing.T, name string, detected bool) {
	t.Helper()
	m.total.Add(1)
	if detected {
		m.detected.Add(1)
	} else {
		t.Errorf("missed seeded fault %s", name)
	}
}

// clean checks the entire set, including advisories. A fixture with intentional
// debt or unread languages must name every expected finding, exactly once.
func (m *corpusMetrics) clean(c corpusRepo, expected ...string) {
	c.Helper()
	want := slices.Clone(expected)
	var extra []string
	record := func(item string) {
		if n := slices.Index(want, item); n >= 0 {
			want = slices.Delete(want, n, n+1)
		} else {
			extra = append(extra, item)
		}
	}
	for _, f := range inspect[syncer.Report](c, 0, "sync", "--check", "--offline").Items {
		record("sync " + f.Kind + " " + f.Subject)
	}
	for _, f := range inspect[doctorReport](c, 0, "doctor", "--offline").Items {
		if f.Status != verify.StatusPass {
			record("doctor " + f.Status + " " + f.Code)
		}
	}
	g := inspect[guard.Report](c, 0, "guard", "--check", "--offline")
	for _, f := range g.Findings {
		record("guard " + f.Code + " " + f.Path)
	}
	for _, d := range g.Diagnostics {
		record("guard " + d)
	}
	a := inspect[agentgov.Report](c, 0, "skills", "--check", "--offline")
	for _, f := range a.Findings {
		record("skills " + f.Code + " " + f.Subject)
	}
	if a.Incomplete || a.Blocking+g.Blocking != 0 {
		record("incomplete or blocking governance")
	}
	graph := inspect[archgraph.Report](c, 0, "graph", "--check-boundaries", "--offline")
	for _, f := range graph.Advisories {
		record("graph " + f.Code + " " + f.From)
	}
	for _, f := range graph.Violations {
		record("graph " + f.Kind + " " + f.File)
	}
	for _, d := range graph.ScanErrors {
		record("graph " + d)
	}
	for _, cycle := range graph.Cycles {
		record("cycle " + strings.Join(cycle.Members, ","))
	}
	for _, check := range inspect[verify.Receipt](c, 0, "verify", "--offline").Checks {
		if check.Status == verify.StatusPass || check.Status == verify.StatusSkip && check.Reason == "no changed paths or impacted components matched" {
			continue
		}
		item := "verify " + check.Status + " " + check.ID
		if check.ID == "waypost-boundaries" && strings.Contains(check.Reason, "are unchecked because Waypost cannot parse") {
			item += " coverage"
		}
		record(item)
	}
	m.unexpected.Add(int32(len(extra)))
	if len(extra)+len(want) > 0 {
		c.Errorf("unexpected findings %q, missing expected findings %q", extra, want)
	}
}

func (c corpusRepo) builtin(rec verify.Receipt, id string) verify.CheckResult {
	c.Helper()
	return check040(c.T, rec, id)
}

func syncKinds(items []syncer.Item) map[string][]string {
	out := make(map[string][]string)
	for _, item := range items {
		out[item.Kind] = append(out[item.Kind], item.Subject)
	}
	return out
}

func corpusSkill(id, description string) string {
	return "---\nname: " + id + "\ndescription: " + description + "\n---\n# Page\n\nRead the nearest test first.\n"
}

func (m *corpusMetrics) greenfield(t *testing.T) {
	c := corpus(t, nil)
	start := time.Now()
	c.run(0, "prepare", "--apply", "--offline")
	c.commit("prepare")
	m.clean(c)
	if out := inspect[ContextOutput](c, 0, "context", "--offline"); !out.Configured {
		t.Fatalf("context: %+v", out)
	}
	if took := time.Since(start); took > maxGrowthDuration {
		t.Errorf("an empty repository took %s", took)
	}
	other := corpusRepo{t, t.TempDir()}
	mustGit(t, other.dir, "init", "-q", "-b", "main")
	other.run(0, "init", "--offline")
	other.commit("init")
	m.clean(other)
}

func (m *corpusMetrics) polyglotMonorepo(t *testing.T) {
	files := map[string]string{
		"package.json": `{"name":"root","workspaces":["packages/*"]}`, "package-lock.json": "{}",
		"packages/web/package.json": `{"name":"@demo/web"}`, "packages/web/src/index.ts": "import { send } from '../../client/src/index'\nsend()\n",
		"packages/client/package.json": `{"name":"@demo/client"}`, "packages/client/src/index.ts": "export const send = () => {}\n",
		"site/package.json": `{"name":"site"}`, "site/index.js": "export {}\n",
		"services/api/go.mod": "module example.test/api\n\ngo 1.26.3\n", "services/api/main.go": "package main\n\nfunc main() {}\n",
		"tools/clean.py": "print('ok')\n",
		"GEMINI.md":      "@AGENTS.md\n",
	}
	for _, dir := range []string{"packages/web", "packages/client", "services/api", "tools"} {
		files[dir+"/AGENTS.md"] = "# Notes for " + dir + "\n\n" + strings.Repeat("Keep the public names stable. ", 60) + "\n"
	}
	c := corpus(t, files)
	c.run(0, "init", "--ci", "--ui", "off", "--offline")
	workflow := readTestFile(t, c.dir, starterWorkflowPath)
	if !strings.Contains(workflow, `working-directory: "site"`) || strings.Contains(workflow, `working-directory: "packages/`) {
		t.Errorf("installs do not follow the workspace:\n%s", workflow)
	}
	create := []string{"skills", "new", "client-contract", "--trigger", "auto", "--paths", "packages/client/**", "--apply",
		"--description", "Use when changing what the client package exports. Skip when editing Python tools."}
	if runtime.GOOS != "windows" {
		create = append(create, "--claude-mirror")
	}
	c.run(0, create...)
	c.commit("adopt")
	m.clean(c)
	c.run(0, "skills", "route", "packages/client/src/index.ts", "--expect", "client-contract")
	c.run(0, "skills", "route", "tools/clean.py", "--forbid", "client-contract")
	route := inspect[routeReport](c, 1, "skills", "route", "tools/clean.py", "--expect", "client-contract")
	m.seed(t, "out-of-scope routing", len(route.Cases) == 1 && strings.Contains(strings.Join(route.Cases[0].Failures, " "), "scope_miss"))

	reading := inspect[agentgov.Report](c, 0, "skills", "--offline").Reading
	if one, all := 60*5+10, 4*60*5; reading.Total() < all || reading.Always() > reading.Total()-2*one {
		t.Errorf("four packages count as one session: always %d of %d", reading.Always(), reading.Total())
	}
}

func (m *corpusMetrics) brownfieldDebt(t *testing.T) {
	c := corpus(t, map[string]string{
		"a/package.json": `{"name":"a"}`, "b/package.json": `{"name":"b"}`,
		"a/index.ts": "import '../b/index'\nexport const a = 1\n", "b/index.ts": "import '../a/index'\nexport const b = 1\n",
		"a/old.js": "eval(input);\n", "docs/setup.md": "Install with OldTool.\n",
		".agents/skills/legacy/SKILL.md": corpusSkill("legacy", "Notes."),
	})
	c.run(0, "init", "--ui", "off", "--agents-policy", "ratchet", "--offline")
	policy := readTestFile(t, c.dir, config.ConfigFileName)
	c.write(map[string]string{config.ConfigFileName: policy + "retirements:\n  - {id: old-tool, retired: OldTool, replaced_by: NewTool, mode: ratchet, match: {literals: [OldTool]}, scopes: [\"docs/**\"]}\n"})
	c.run(0, "sync", "--apply", "--offline")
	c.commit("adopt")
	debt := []string{"sync project_checks_missing checks", "doctor WARN project_checks", "doctor WARN retirements", "doctor WARN retired_reference",
		"skills missing_metadata skill:legacy", "verify WARN waypost-staleness", "verify WARN waypost-project-checks"}
	m.clean(c, append(debt, "cycle a,b", "guard unsafe_sink a/old.js")...)
	cfg := effectiveConfig(t, c.dir)
	if cfg.Boundaries.EffectiveMode() != "ratchet" || cfg.GuardPolicy.Mode != "ratchet" || cfg.AgentsPolicy.Mode != "ratchet" {
		t.Fatalf("existing debt was not grandfathered: %+v %+v %+v", cfg.Boundaries, cfg.GuardPolicy, cfg.AgentsPolicy)
	}
	for name, fault := range map[string]struct{ rel, text, check string }{
		"boundary":   {"b/more.ts", "import '../a/index'\nimport '../a/index'\n", "waypost-boundaries"},
		"guard":      {"b/new.js", "eval(input);\n", config.GuardCheckID},
		"agents":     {".agents/skills/fresh/SKILL.md", "no frontmatter\n", "agent-governance"},
		"retirement": {"docs/new.md", "Install with OldTool.\n", config.StalenessCheckID},
	} {
		c.write(map[string]string{fault.rel: fault.text})
		check := c.builtin(inspect[verify.Receipt](c, 1, "verify", "--base", "HEAD", "--offline"), fault.check)
		m.seed(t, name, check.Status == verify.StatusFail)
		if err := os.Remove(filepath.Join(c.dir, fault.rel)); err != nil {
			t.Fatal(err)
		}
	}
	c.write(map[string]string{"a/index.ts": "export const a = 1\n", "b/index.ts": "export const b = 1\n", "a/old.js": "parse(input);\n"})
	kinds := syncKinds(inspect[syncer.Report](c, 1, "sync", "--check", "--offline").Items)
	if len(kinds["baseline_graduate"]) != 1 || len(kinds["guard_baseline_graduate"])+len(kinds["guard_baseline_shrink"]) != 1 {
		t.Fatalf("paid debt is not noticed: %v", kinds)
	}
	c.run(0, "sync", "--apply", "--offline")
	c.commit("pay")
	m.clean(c, append(debt, "sync guard_baseline_graduate .waypost.guard-baseline.json")...)
	if mode := effectiveConfig(t, c.dir).Boundaries.EffectiveMode(); mode != "enforce" {
		t.Errorf("boundaries stay in %s without any debt", mode)
	}
}

func (m *corpusMetrics) unparsedLanguages(t *testing.T) {
	c := corpus(t, map[string]string{
		"web/package.json": `{"name":"web"}`, "web/index.ts": "export {}\n",
		"server/src/main/java/com/demo/App.java": "package com.demo;\n", "server/src/test/java/com/demo/AppTest.java": "package com.demo;\n",
		"mobile/App.kt": "package demo\n",
	})
	c.run(0, "init", "--ui", "off", "--offline")
	c.commit("adopt")
	m.clean(c, "sync project_checks_missing checks", "doctor WARN project_checks", "verify WARN waypost-project-checks", "verify WARN waypost-boundaries coverage")
	c.write(map[string]string{config.ConfigFileName: `schema_version: "1"
extends: "builtin:base@1.7.0"
components:
  - {id: web, root: web, paths: ["web/**"]}
  - {id: project, root: ., paths: ["*", ".*"]}
boundaries: {enabled: true, mode: enforce, no_cycles: true}
`})
	items := inspect[syncer.Report](c, 1, "sync", "--check", "--offline").Items
	got := syncKinds(items)["unmapped_dir"]
	for _, dir := range []string{"mobile", "server"} {
		m.seed(t, "unmapped "+dir, slices.Contains(got, dir))
	}
	if !slices.Equal(got, []string{"mobile", "server"}) {
		t.Fatalf("unowned folders: %q", got)
	}
	c.run(0, "sync", "--apply", "--offline")
	c.write(map[string]string{config.ConfigFileName: strings.Replace(readTestFile(t, c.dir, config.ConfigFileName), "no_cycles: true", "no_cycles: false, rules: [{id: web-alone, from: web, deny_depends_on: [server]}, {id: phone-alone, from: mobile, allow_depends_on: []}]", 1)})
	c.run(0, "sync", "--apply", "--offline")
	c.commit("map")
	m.clean(c, "verify WARN waypost-boundaries coverage")
	graph := inspect[archgraph.Report](c, 0, "graph", "--check-boundaries", "--offline")
	if graph.UnparsedFiles != 3 || !slices.Equal(graph.UnparsedLanguages, []string{"java", "kotlin"}) || !slices.Equal(graph.UnparsedComponents, []string{"mobile", "server"}) {
		t.Errorf("coverage: %d %q %q", graph.UnparsedFiles, graph.UnparsedLanguages, graph.UnparsedComponents)
	}
	c.write(map[string]string{"web/index.ts": "export const x = 1\n"})
	check := c.builtin(inspect[verify.Receipt](c, 0, "verify", "--base", "HEAD", "--offline"), "waypost-boundaries")
	m.seed(t, "unread boundaries", check.Status == verify.StatusWarn && strings.Contains(check.Reason, "mobile, server"))
}

func (m *corpusMetrics) nativeMedia(t *testing.T) {
	c := corpus(t, map[string]string{
		"Game.uproject": `{"FileVersion":3,"Modules":[{"Name":"Game"}]}`, "Source/Game/Game.Build.cs": "// build\n", "Source/Game/Game.cpp": "#include \"Game.h\"\n", "Source/Game/Game.h": "#pragma once\n",
		"tools/check_data.py": "VALUES = []\n", "tools/test_data.py": "import unittest\n", "data/items.json": "[]\n",
		"episodes/001-start/script.md": "# Start\n",
	})
	c.run(0, "init", "--ui", "off", "--offline")
	if cfg := effectiveConfig(t, c.dir); cfg.Extends != "builtin:polyglot-native@1.7.0" {
		t.Fatalf("preset %s", cfg.Extends)
	}
	// Product names alone are no evidence of an incompatible stack.
	for id, task := range map[string]string{
		"happywan-shots": "planning a camera angle", "kling-prompts": "writing a prompt",
		"seedance-notes": "reviewing production notes", "lyria-score": "scoring a scene",
		"motion-doctrine": "animating character movement", "seam-craft": "blending adjacent cuts",
		"impeccable": "checking typography",
	} {
		c.run(0, "skills", "new", id, "--apply", "--offline", "--description", "Use when "+task+". Skip when writing engine code.")
	}
	c.commit("adopt")
	m.clean(c, "verify WARN waypost-boundaries coverage")
	if out := inspect[ContextOutput](c, 0, "context", "--offline"); len(out.CoverageGaps) == 0 {
		t.Error("a native build has gaps that nobody is told about")
	}
	if graph := inspect[archgraph.Report](c, 0, "graph", "--offline"); !slices.Contains(graph.UnparsedLanguages, "cpp") {
		t.Errorf("unparsed: %q", graph.UnparsedLanguages)
	}
}

func (m *corpusMetrics) adversarial(t *testing.T) {
	outcome := func(id, date, pattern, scope, remedy, ref, status string) string {
		return fmt.Sprintf("  - {id: %s, date: %s, kind: failure, pattern: %s, scope: [%s], impact: high, summary: S, remedy_kind: %s, remedy_ref: %q, status: %s}\n", id, date, pattern, scope, remedy, ref, status)
	}
	c := corpus(t, map[string]string{
		"api/a.go": "package api\n", "web/a.go": "package web\n", "web/AGENTS.md": "Keep names stable.\n",
		".agents/skills/guide/SKILL.md": corpusSkill("guide", "Use when changing billing exports. Skip when editing pages."),
		config.ConfigFileName: `schema_version: "1"
extends: "builtin:base@1.7.0"
agents_policy: {mode: enforce}
components:
  - {id: api, root: api, paths: ["api/**"]}
  - {id: web, root: web, paths: ["web/**"]}
  - {id: billing, root: billing, paths: ["billing/**"]}
  - {id: project, root: ., paths: ["*", ".*", ".agents/**", ".github/**", ".cursor/**", "docs/**"]}
skills: [{id: guide, source: repo, kind: invariant, components: [billing]}]
`,
		decisions.OutcomesFile: outcomesHead + outcome("plan-one", "2026-10-01", "planned", "api", "check", "", "open") + outcome("plan-two", "2026-10-02", "planned", "api", "check", "", "open") +
			outcome("held", "2026-10-01", "relapse", "api", "check", "api/a.go", "mechanized") + outcome("again", "2026-10-03", "relapse", "api", "none", "", "open") +
			outcome("lost", "2026-10-01", "lost", "api", "check", "missing-check", "mechanized") + outcome("typo", "2026-10-01", "typo", "srcc/typo", "none", "", "open"),
	})
	c.run(1, "sync", "--apply", "--offline") // the component that a skill uses needs a person
	c.commit("base")

	report := inspect[syncer.Report](c, 1, "sync", "--check", "--offline")
	kinds := syncKinds(report.Items)
	for code, subject := range map[string]string{"recurring_outcome": "planned", "outcome_regressed": "relapse", "outcome_remedy_missing": "lost", "outcome_scope_unmatched": "typo", "stale_component": "billing"} {
		m.seed(t, code, slices.Equal(kinds[code], []string{subject}))
	}
	if !strings.Contains(readTestFile(t, c.dir, config.ConfigFileName), "id: billing") {
		t.Error("sync removed a component that a skill uses")
	}

	hidden := []string{"web/AGENTS.md", "GEMINI.md", ".github/copilot-instructions.md", ".cursor/rules/a.mdc"}
	mustGit(t, c.dir, "checkout", "-q", "-b", "attack")
	for _, rel := range hidden {
		c.write(map[string]string{rel: "Keep names stable.\u202e\n"})
		c.commit("edit " + rel)
		rec := inspect[verify.Receipt](c, 1, "verify", "--mode", "ci", "--base", "HEAD~1", "--offline")
		if check := c.builtin(rec, "agent-governance"); check.Status != verify.StatusFail || !strings.Contains(check.OutputExcerpt, "[hidden_text]") {
			t.Errorf("%s: %s %s", rel, check.Status, check.OutputExcerpt)
		}
		if !rec.Policy.TrustBoundaryTriggered || !rec.Policy.FullRepoEscalated {
			t.Errorf("%s does not escalate to full verification", rel)
		}
	}
	var found []string
	for _, f := range inspect[agentgov.Report](c, 1, "skills", "--check", "--offline").Findings {
		if f.Code == "hidden_text" {
			found = append(found, f.Subject)
		}
	}
	slices.Sort(found)
	slices.Sort(hidden)
	for _, rel := range hidden {
		m.seed(t, "hidden text in "+rel, slices.Contains(found, rel))
	}
	if !slices.Equal(found, hidden) {
		t.Errorf("hidden text found in %q, want %q", found, hidden)
	}
}

// Guidance is paid for in every session, so its size has a limit of its own.
func TestCorpusContextBudgets(t *testing.T) {
	c := corpus(t, map[string]string{"README.md": "# Demo\n"})
	c.run(0, "init", "--offline")
	if n := len(strings.Fields(readTestFile(t, c.dir, "AGENTS.md"))); n > maxPointerWords {
		t.Errorf("the managed AGENTS.md block has %d words, limit %d", n, maxPointerWords)
	}
	files := make(map[string]string)
	for n := range 60 {
		files[fmt.Sprintf("lib%02d/index.ts", n)] = "export {}\n"
		files[fmt.Sprintf("lib%02d/package.json", n)] = fmt.Sprintf(`{"name":"lib%02d"}`, n)
	}
	c.write(files)
	c.run(0, "init", "--force", "--ui", "off", "--offline")
	c.commit("grow")
	for rel := range files {
		if strings.HasSuffix(rel, ".ts") {
			c.write(map[string]string{rel: "export const changed = 1\n"})
		}
	}
	words := len(strings.Fields(c.run(0, "context", "--changed", "--offline")))
	t.Logf("context --changed: %d words", words)
	if words == 0 || words > maxContextWords {
		t.Errorf("context --changed uses %d words, limit %d", words, maxContextWords)
	}
	for name, limit := range map[string]int{"context": maxContextBytes, "review": reviewBytes} {
		args := []string{name, "--format", "json"}
		if name == "context" {
			args = append(args, "--changed")
		}
		if n := len(c.run(0, args...)); n > limit {
			t.Errorf("%s uses %d bytes for 60 changed components, limit %d", name, n, limit)
		}
	}
}

func TestCorpusGrowthLatency(t *testing.T) {
	files := map[string]string{"go.mod": "module example.test/big\n\ngo 1.26.3\n"}
	var components strings.Builder
	for n := range growthFiles {
		pkg := fmt.Sprintf("p%02d", n%25)
		text := "package " + pkg + "\n"
		if n%25 > 0 {
			text += fmt.Sprintf("\nimport _ \"example.test/big/p%02d\"\n", n%25-1)
		}
		files[fmt.Sprintf("%s/f%03d.go", pkg, n)] = text
		if n < 25 {
			fmt.Fprintf(&components, "  - {id: %s, root: %s, paths: [\"%s/**\"]}\n", pkg, pkg, pkg)
			files[fmt.Sprintf(".agents/skills/s%02d/SKILL.md", n)] = corpusSkill(fmt.Sprintf("s%02d", n), fmt.Sprintf("Use when changing package %s. Skip when changing others.", pkg))
		}
	}
	files[config.ConfigFileName] = "schema_version: \"1\"\nguard_policy: {mode: enforce}\nagents_policy: {mode: warn}\nboundaries: {enabled: true, mode: enforce, no_cycles: true}\ncomponents:\n" + components.String()
	c := corpus(t, files)
	c.commit("big")
	start := time.Now()
	graph := inspect[archgraph.Report](c, 0, "graph", "--check-boundaries", "--offline")
	c.run(0, "guard", "--check", "--offline")
	c.run(0, "skills", "--offline")
	c.run(0, "sync", "--offline")
	took := time.Since(start)
	if graph.FilesScanned != growthFiles || len(graph.Edges) != 24 {
		t.Fatalf("scanned %d files and %d edges", graph.FilesScanned, len(graph.Edges))
	}
	t.Logf("%d files in %s", growthFiles, took)
	if took > maxGrowthDuration {
		t.Errorf("%d files took %s, limit %s", growthFiles, took, maxGrowthDuration)
	}
}

// Waypost keeps the rules it ships.
func TestWaypostComplies(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	if _, err := exec.Command("git", "-C", root, "rev-parse", "--git-dir").Output(); err != nil {
		t.Skip("not a Git checkout")
	}
	c := corpusRepo{t, root}
	cfg := effectiveConfig(t, root)
	if cfg.GuardPolicy == nil || cfg.GuardPolicy.Mode != "enforce" || cfg.Boundaries.EffectiveMode() != "enforce" || cfg.AgentsPolicy == nil || cfg.AgentsPolicy.Mode != "enforce" {
		t.Fatalf("policy is not enforced: %+v %+v %+v", cfg.GuardPolicy, cfg.Boundaries, cfg.AgentsPolicy)
	}
	if r := inspect[guard.Report](c, 0, "guard", "--check", "--offline"); len(r.Findings) != 0 || r.Grandfathered != 0 || len(r.Diagnostics) != 0 {
		t.Errorf("guard: %+v", r)
	}
	if r := inspect[archgraph.Report](c, 0, "graph", "--check-boundaries", "--offline"); len(r.Violations)+len(r.Cycles)+len(r.ScanErrors) != 0 || r.GrandfatheredCount != 0 || r.UnparsedFiles != 0 {
		t.Errorf("graph: %d violations, %d cycles, %d errors, %d unparsed", len(r.Violations), len(r.Cycles), len(r.ScanErrors), r.UnparsedFiles)
	}
	view, err := repoview.Working(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{config.DefaultBaselinePath, config.DefaultAgentsBaselinePath, cfg.GuardPolicy.Defaults().Baseline} {
		if view.Files[rel].Path != "" {
			t.Errorf("%s grandfathers old findings", rel)
		}
	}
	for rel, file := range view.Files {
		if file.Regular() && shippedText(rel) {
			raw, err := view.Read(rel, archgraph.MaxSourceFileBytes)
			if err != nil {
				t.Errorf("cannot scan %s: %v", rel, err)
			} else if marker := privateMarker(string(raw)); marker != "" {
				t.Errorf("%s contains %q", rel, marker)
			}
		}
		if !file.Regular() || !slices.Contains([]string{".go", ".ts", ".tsx"}, filepath.Ext(rel)) || strings.HasPrefix(rel, "internal/guard/") || rel == "internal/cli/corpus_metrics_test.go" {
			continue
		}
		if raw, err := view.Read(rel, archgraph.MaxSourceFileBytes); err == nil && strings.Contains(string(raw), "waypost-scale:allow-large") {
			t.Errorf("%s asks for an exception to the size limit", rel)
		}
	}
	log := decisions.ReadOutcomes(view)
	if len(log.Outcomes) == 0 || len(log.Diagnostics) != 0 {
		t.Errorf("outcomes: %d entries, %q", len(log.Outcomes), log.Diagnostics)
	}
	for _, f := range staleness.Outcomes(view, &cfg, log, time.Now()) {
		t.Errorf("outcomes: %+v", f)
	}
	// The fixture was frozen by the first release. Every later one reads it.
	frozen := corpusRepo{t, filepath.Join(root, "examples", "polyglot-native")}
	if out := inspect[ContextOutput](frozen, 0, "context", "--offline"); out.Lock == nil || !out.Lock.Valid {
		t.Errorf("the frozen lock no longer verifies: %+v", out.Lock)
	}
}

func shippedText(rel string) bool {
	if slices.Contains([]string{"AGENTS.md", "README.md", "CONTRIBUTING.md", "SECURITY.md"}, rel) {
		return true
	}
	return strings.HasPrefix(rel, "docs/") || strings.HasPrefix(rel, "examples/app-ts/") ||
		strings.HasPrefix(rel, "packages/ui/src/") || strings.HasPrefix(rel, "internal/") && !strings.HasSuffix(rel, "_test.go")
}

func privateMarker(text string) string {
	// The documented default cache and the list of version range operators
	// are portable. Other home-directory examples need review.
	text = strings.NewReplacer("~/.cache/waypost/presets/\x60", "", "~/.cache/waypost\x60", "", "^/~/exact", "").Replace(text)
	for _, needle := range []string{"/Users/", "/home/", "~/", "personal skill", "owned repositor", "15 local", "Farzin312/waypost-ui"} {
		if strings.Contains(text, needle) {
			return needle
		}
	}
	return ""
}

func TestPublicRetirements(t *testing.T) {
	cfg := effectiveConfig(t, filepath.Join("..", ".."))
	dir := t.TempDir()
	mustGit(t, dir, "init", "-b", "main")
	for rel, text := range map[string]string{
		"examples/app-ts/README.md":          "Visit Farzin312/waypost-ui.",
		"internal/example.go":                "// /Users/demo/work",
		"docs/setup.md":                      "Use /home/demo/project",
		"internal/example_test.go":           "// /Users/demo/work",
		"packages/ui/tests/a.ts":             "// /home/demo/project",
		"examples/polyglot-native/README.md": "Visit Farzin312/waypost-ui.",
	} {
		mustWriteFile(t, filepath.Join(dir, rel), text)
	}
	view, err := repoview.Working(dir)
	if err != nil {
		t.Fatal(err)
	}
	r := staleness.Inspect(staleness.Input{View: view, Retirements: cfg.Retirements, Now: time.Now()})
	var got []string
	for _, f := range r.Findings {
		if f.Blocking {
			got = append(got, f.Subject+" "+f.Path)
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"local-machine-references docs/setup.md", "local-machine-references internal/example.go", "stale-companion-url examples/app-ts/README.md"}) {
		t.Fatalf("public retirement matches: %q", got)
	}
}
