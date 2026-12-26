package verify

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/config"
)

// A first baseline is trusted from the next change on, so it can record neither
// invented debt nor debt that its own change brings in.
func TestFirstBaselineRecordsOnlyOldDebt(t *testing.T) {
	const head = "schema_version: '1'\npolicy: {require_frozen_lock_in_ci: true}\ncomponents: [{id: app, root: .}]\n"
	const ratchet = "agents_policy: {mode: ratchet, max_always_words: 4}\n"
	entry := func(code, subject, detail string, measure int) agentgov.BaselineEntry {
		raw, _ := json.Marshal([]string{code, subject, detail})
		return agentgov.BaselineEntry{Code: code, Subject: subject, Fingerprint: fmt.Sprintf("%x", sha256.Sum256(raw)), Measure: measure}
	}
	always := func(n int) agentgov.BaselineEntry { return entry("reading_budget", "always_words", "", n) }
	const invented, grown = "that are not there", "more words than the base has"
	for name, tc := range map[string]struct {
		before        string // agents_policy; "none" for a repository without any commit before
		words, next   int
		entries       []agentgov.BaselineEntry
		want          string
		bootstrapping bool
	}{
		"old debt":               {"agents_policy: {mode: warn}\n", 5, 5, []agentgov.BaselineEntry{always(5)}, "", false},
		"grown in the change":    {"agents_policy: {mode: warn}\n", 5, 500, []agentgov.BaselineEntry{always(500)}, grown, false},
		"grown, no policy yet":   {"", 5, 500, []agentgov.BaselineEntry{always(500)}, grown, false},
		"invented skill":         {"agents_policy: {mode: warn}\n", 5, 5, []agentgov.BaselineEntry{entry("definition_size", "skill:future", "", 999999999), always(5)}, invented, false},
		"invented inventory":     {"agents_policy: {mode: warn}\n", 5, 5, []agentgov.BaselineEntry{entry("inventory_budget", "skills", "", 999999999), always(5)}, invented, false},
		"bootstrap":              {"none", 0, 5, []agentgov.BaselineEntry{always(5)}, "", true},
		"bootstrap, inflated":    {"none", 0, 5, []agentgov.BaselineEntry{always(999999999)}, invented, true},
		"bootstrap, grown later": {"no policy", 5, 500, []agentgov.BaselineEntry{always(500)}, grown, true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			gitBoundaryFixture(t, dir, "init", "-b", "main")
			opts := Options{Mode: "ci", Base: "HEAD^", Offline: true, AllowBootstrap: tc.bootstrapping}
			guide := func(n int) string { return strings.Repeat("word ", n) + "\n" }
			switch tc.before {
			case "none":
				opts.Base = ""
			case "no policy":
				writeBoundaryFixture(t, dir, "AGENTS.md", guide(tc.words))
				gitBoundaryFixture(t, dir, "add", "-A")
				gitBoundaryFixture(t, dir, "commit", "-qm", "before")
			default:
				commitTree(t, dir, map[string]string{config.ConfigFileName: head + tc.before, "AGENTS.md": guide(tc.words)})
			}
			raw, err := (&agentgov.Baseline{SchemaVersion: "1", Entries: tc.entries}).Encode()
			if err != nil {
				t.Fatal(err)
			}
			commitTree(t, dir, map[string]string{config.ConfigFileName: head + ratchet, "AGENTS.md": guide(tc.next), config.DefaultAgentsBaselinePath: string(raw)})
			receipt, err := Run(dir, opts)
			if err != nil {
				t.Fatal(err)
			}
			failures := strings.Join(receipt.Policy.PreflightFailures, "\n")
			if tc.want == "" && receipt.Summary.Outcome == StatusFail || tc.want != "" && receipt.Summary.Outcome != StatusFail || !strings.Contains(failures, tc.want) {
				t.Fatalf("outcome %s, preflight %q, checks %+v", receipt.Summary.Outcome, failures, receipt.Checks)
			}
		})
	}
}
