package verify

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repoview"
)

func TestWordLimitsCannotBeLoosenedInCI(t *testing.T) {
	policy := func(mode, extra string) string {
		return "schema_version: '1'\npolicy: {require_frozen_lock_in_ci: true}\ncomponents: [{id: app, root: .}]\nagents_policy: {mode: " + mode + extra + "}\n"
	}
	for name, tc := range map[string]struct{ base, head, want string }{
		"raised":          {policy("enforce", ", max_always_words: 100"), policy("enforce", ", max_always_words: 200"), "raises agents_policy.max_always_words from 100 to 200"},
		"removed":         {policy("enforce", ", max_guidance_words: 100"), policy("enforce", ""), "removes agents_policy.max_guidance_words"},
		"raised, ratchet": {policy("ratchet", ", max_agent_words: 100"), policy("ratchet", ", max_agent_words: 101"), "raises agents_policy.max_agent_words from 100 to 101"},
		"skill words":     {policy("enforce", ", max_skill_words: 100"), policy("enforce", ", max_skill_words: 200"), "raises agents_policy.max_skill_words from 100 to 200"},
		"skill words off": {policy("enforce", ", max_skill_words: 100"), policy("enforce", ""), "removes agents_policy.max_skill_words"},
		"above a default": {policy("enforce", ""), policy("enforce", ", max_skills: 9"), "raises agents_policy.max_skills from 8 to 9"},
		"back to default": {policy("enforce", ", max_agents: 2"), policy("enforce", ""), "raises agents_policy.max_agents from 2 to 4"},
		"default written": {policy("enforce", ""), policy("enforce", ", max_skill_lines: 160"), ""},
		"lowered":         {policy("enforce", ", max_always_words: 100"), policy("enforce", ", max_always_words: 50"), ""},
		"added":           {policy("enforce", ""), policy("enforce", ", max_always_words: 50"), ""},
		"only a warning":  {policy("warn", ", max_always_words: 100"), policy("warn", ", max_always_words: 200"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			gitBoundaryFixture(t, dir, "init", "-b", "main")
			files := map[string]string{config.ConfigFileName: tc.base, "AGENTS.md": "Three short words.\n"}
			if strings.Contains(name, "ratchet") {
				files[config.DefaultAgentsBaselinePath] = `{"schema_version":"1","entries":[]}` + "\n"
			}
			commitTree(t, dir, files)
			commitTree(t, dir, map[string]string{config.ConfigFileName: tc.head})
			receipt, err := Run(dir, Options{Mode: "ci", Base: "HEAD^", Offline: true})
			if err != nil {
				t.Fatal(err)
			}
			failures := strings.Join(receipt.Policy.PreflightFailures, "\n")
			if tc.want == "" && receipt.Summary.Outcome == StatusFail || tc.want != "" && (receipt.Summary.Outcome != StatusFail || !strings.Contains(failures, tc.want)) {
				t.Fatalf("outcome %s, preflight %q, checks %+v", receipt.Summary.Outcome, failures, receipt.Checks)
			}
		})
	}
}

// A project over the limit it chooses today can still adopt it with a ratchet.
func TestAdoptingAWordLimitUnderARatchet(t *testing.T) {
	const base = "schema_version: '1'\npolicy: {require_frozen_lock_in_ci: true}\ncomponents: [{id: app, root: .}]\nagents_policy: {mode: ratchet%}\n"
	dir := t.TempDir()
	gitBoundaryFixture(t, dir, "init", "-b", "main")
	commitTree(t, dir, map[string]string{config.ConfigFileName: strings.Replace(base, "%", "", 1), "AGENTS.md": strings.Repeat("word ", 100),
		config.DefaultAgentsBaselinePath: `{"schema_version":"1","entries":[]}` + "\n"})
	record := func() {
		view, err := repoview.Working(dir)
		if err != nil {
			t.Fatal(err)
		}
		p, err := project.Load(view, config.LoadOptions{Mode: "ci", Offline: true}, compmap.BuildOptions{})
		if err != nil {
			t.Fatal(err)
		}
		report, _ := agentgov.Inspect(view, p.Config(), p.Map, time.Now().UTC())
		raw, err := report.CurrentBaseline().Encode()
		if err != nil {
			t.Fatal(err)
		}
		writeBoundaryFixture(t, dir, config.DefaultAgentsBaselinePath, string(raw))
	}
	outcome := func() string {
		receipt, err := Run(dir, Options{Mode: "ci", Base: "HEAD^", Offline: true})
		if err != nil {
			t.Fatal(err)
		}
		return receipt.Summary.Outcome + " " + strings.Join(receipt.Policy.PreflightFailures, "\n")
	}
	limited := strings.Replace(base, "%", ", max_always_words: 50", 1)
	writeBoundaryFixture(t, dir, config.ConfigFileName, limited)
	record()
	commitTree(t, dir, nil)
	if got := outcome(); strings.HasPrefix(got, StatusFail) {
		t.Fatalf("adopting a limit failed: %s", got)
	}
	writeBoundaryFixture(t, dir, "AGENTS.md", strings.Repeat("word ", 120))
	record()
	commitTree(t, dir, nil)
	if got := outcome(); !strings.HasPrefix(got, StatusFail) || !strings.Contains(got, "expands the trusted") {
		t.Fatalf("a rewritten baseline raised the limit: %s", got)
	}
}

// The first baseline under a new limit is trusted from then on, so it must not
// promise more words than the guidance had.
func TestAdoptedWordLimitCannotBeInflated(t *testing.T) {
	const head = "schema_version: '1'\npolicy: {require_frozen_lock_in_ci: true}\ncomponents: [{id: app, root: .}]\nagents: [{id: critic, kind: invariant, purpose: context-isolation}]\n"
	const limits = ", max_always_words: 50, max_agent_words: 10"
	entry := func(subject, detail string, measure int) agentgov.BaselineEntry {
		raw, _ := json.Marshal([]string{"reading_budget", subject, detail})
		return agentgov.BaselineEntry{Code: "reading_budget", Subject: subject, Fingerprint: fmt.Sprintf("%x", sha256.Sum256(raw)), Measure: measure}
	}
	const always, critic = 102, 18 // with the description of the agent
	for name, tc := range map[string]struct {
		base    string // agents_policy before
		entries []agentgov.BaselineEntry
		want    string
	}{
		"what there is":       {"agents_policy: {mode: ratchet}\n", []agentgov.BaselineEntry{entry("agent:critic", "words", critic), entry("always_words", "", always)}, ""},
		"inflated":            {"agents_policy: {mode: ratchet}\n", []agentgov.BaselineEntry{entry("agent:critic", "words", critic), entry("always_words", "", 999999999)}, "expands the trusted"},
		"one word more":       {"agents_policy: {mode: ratchet}\n", []agentgov.BaselineEntry{entry("agent:critic", "words", critic), entry("always_words", "", always+1)}, "expands the trusted"},
		"invented agent":      {"agents_policy: {mode: ratchet}\n", []agentgov.BaselineEntry{entry("agent:critic", "words", critic), entry("agent:ghost", "words", 5), entry("always_words", "", always)}, "expands the trusted"},
		"first ratchet":       {"agents_policy: {mode: warn}\n", []agentgov.BaselineEntry{entry("agent:critic", "words", critic), entry("always_words", "", always)}, ""},
		"inflated at first":   {"agents_policy: {mode: warn}\n", []agentgov.BaselineEntry{entry("agent:critic", "words", 999999999), entry("always_words", "", always)}, "more words than the guidance holds"},
		"inflated, no policy": {"", []agentgov.BaselineEntry{entry("agent:critic", "words", critic), entry("always_words", "", 999999999)}, "more words than the guidance holds"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			gitBoundaryFixture(t, dir, "init", "-b", "main")
			files := map[string]string{config.ConfigFileName: head + tc.base, "AGENTS.md": strings.Repeat("word ", 100),
				".agents/agents/critic.md": "---\nname: critic\ndescription: Independent look.\n---\n" + strings.Repeat("word ", 11)}
			if strings.Contains(tc.base, "ratchet") {
				files[config.DefaultAgentsBaselinePath] = `{"schema_version":"1","entries":[]}` + "\n"
			}
			commitTree(t, dir, files)
			raw, err := (&agentgov.Baseline{SchemaVersion: "1", Entries: tc.entries}).Encode()
			if err != nil {
				t.Fatal(err)
			}
			commitTree(t, dir, map[string]string{config.ConfigFileName: head + "agents_policy: {mode: ratchet" + limits + "}\n", config.DefaultAgentsBaselinePath: string(raw)})
			receipt, err := Run(dir, Options{Mode: "ci", Base: "HEAD^", Offline: true})
			if err != nil {
				t.Fatal(err)
			}
			failures := strings.Join(receipt.Policy.PreflightFailures, "\n")
			if tc.want == "" && receipt.Summary.Outcome == StatusFail || !strings.Contains(failures, tc.want) || tc.want != "" && receipt.Summary.Outcome != StatusFail {
				t.Fatalf("outcome %s, preflight %q, checks %+v", receipt.Summary.Outcome, failures, receipt.Checks)
			}
		})
	}
}

// A page that nobody can count fails CI even where the policy only warns.
func TestUnreadGuidanceFailsCI(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	gitBoundaryFixture(t, dir, "init", "-b", "main")
	commitTree(t, dir, map[string]string{config.ConfigFileName: "schema_version: '1'\npolicy: {require_frozen_lock_in_ci: true}\ncomponents: [{id: app, root: .}]\nagents_policy: {mode: warn, max_always_words: 50}\n",
		"rules.md": strings.Repeat("word ", 5000), "AGENTS.md": "Short.\n"})
	if err := os.Remove(filepath.Join(dir, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("rules.md", filepath.Join(dir, "AGENTS.md")); err != nil {
		t.Skip(err)
	}
	commitTree(t, dir, nil)
	receipt, err := Run(dir, Options{Mode: "ci", Base: "HEAD^", Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	if failures := strings.Join(receipt.Policy.PreflightFailures, "\n"); receipt.Summary.Outcome != StatusFail || !strings.Contains(failures, "could not be scanned completely") {
		t.Fatalf("outcome %s, preflight %q", receipt.Summary.Outcome, failures)
	}
}
