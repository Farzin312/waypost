package verify

import (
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
