package config

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// This fixture holds every optional field of v0.15 that has a neighbour added
// since. The digest was computed by the v0.15.0 release.
const digestFixtureV015 = `schema_version: "1"
name: digest
extends: "builtin:base@1.6.0"
policy: {trust_paths: [AGENTS.md], max_context_items: 9}
rules:
  - {id: one-source, kind: invariant, summary: "Edit the source."}
  - {id: old-model, kind: crutch, summary: "Repeat the question.", review_after: "2030-01-01"}
components:
  - {id: api, root: api, checks: [test], depends_on: [web]}
  - {id: web, root: web}
checks:
  - {id: test, command: "go test ./...", required: true, timeout_seconds: 60}
skills:
  - {id: guide, source: repo, kind: invariant, trigger: on-demand}
agents_policy: {mode: warn, max_skill_words: 1500}
guard_policy: {mode: warn}
agents:
  - {id: critic, kind: crutch, purpose: context-isolation, review_after: "2030-01-01"}
disable_rules: [unused]
retirements:
  - {id: old-kit, retired: "The old kit", replaced_by: "the new kit", decision: "0002", match: {literals: ["old kit"]}, mode: ratchet, review_after: "2030-01-01"}
disable_retirements: [unused]
`

func resolvePolicy(t *testing.T, policy string) (*ResolvedConfig, error) {
	t.Helper()
	return Load(t.TempDir(), LoadOptions{Mode: "ci", Offline: true, HasRootBytes: true, OverrideRootRaw: []byte(policy)})
}

func TestDigestIsUnchangedWithoutTheNewFields(t *testing.T) {
	for name, tc := range map[string]struct{ policy, want string }{
		"v0.14": {digestFixture, "3b97c90760be78dadfb709680480078c9fc2e60fe7f51880b406264f7d0f9a2c"},
		"v0.15": {digestFixtureV015, "b27dd23e26ce1f2a9614b7783e6f8622bfe4ac197837d2dd5a75cba4e904fadb"},
	} {
		resolved, err := resolvePolicy(t, tc.policy)
		if err != nil {
			t.Fatal(err)
		}
		if resolved.PolicyDigest != tc.want {
			t.Errorf("%s digest changed to %s, want %s", name, resolved.PolicyDigest, tc.want)
		}
		raw, err := json.Marshal(resolved.Effective)
		if err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"max_always_words", "max_guidance_words", "max_agent_words", "why_needed", "drop_when", "lifecycle"} {
			if strings.Contains(string(raw), field) {
				t.Errorf("%s: unset %s is written to the policy", name, field)
			}
		}
	}
}

func TestEachNewFieldIsPartOfTheDigest(t *testing.T) {
	seen := map[string]string{}
	for _, edit := range []struct{ name, old, new string }{
		{"none", "", ""},
		{"max_always_words", "max_skill_words: 1500", "max_skill_words: 1500, max_always_words: 2000"},
		{"max_guidance_words", "max_skill_words: 1500", "max_skill_words: 1500, max_guidance_words: 2000"},
		{"max_agent_words", "max_skill_words: 1500", "max_skill_words: 1500, max_agent_words: 2000"},
		{"rule why_needed", `summary: "Repeat the question."`, `summary: "Repeat the question.", why_needed: it drifts`},
		{"rule drop_when", `summary: "Repeat the question."`, `summary: "Repeat the question.", drop_when: it holds`},
		{"skill why_needed", "trigger: on-demand", "trigger: on-demand, why_needed: it drifts"},
		{"skill drop_when", "trigger: on-demand", "trigger: on-demand, drop_when: it holds"},
		{"agent why_needed", "purpose: context-isolation", "purpose: context-isolation, why_needed: it drifts"},
		{"agent drop_when", "purpose: context-isolation", "purpose: context-isolation, drop_when: it holds"},
		{"lifecycle", "root: web}", "root: web, lifecycle: {stage: archive, archive_tag: v1, review_after: 2030-01-01, keep_reason: a, delete_when: b, decision: \"0003\"}}"},
	} {
		policy := digestFixtureV015
		if edit.old != "" {
			policy = strings.Replace(policy, edit.old, edit.new, 1)
		}
		resolved, err := resolvePolicy(t, policy)
		if err != nil {
			t.Fatalf("%s: %v", edit.name, err)
		}
		if prior, ok := seen[resolved.PolicyDigest]; ok {
			t.Errorf("%s has the digest of %s", edit.name, prior)
		}
		seen[resolved.PolicyDigest] = edit.name
	}
}

func TestNewFieldsAreValidated(t *testing.T) {
	long := strings.Repeat("é", 241)
	component := func(lifecycle string) string {
		return "components: [{id: old, root: old, lifecycle: {" + lifecycle + "}}]\n"
	}
	for name, tc := range map[string]struct{ policy, want string }{
		"zero always":     {"agents_policy: {max_always_words: 0}\n", "max_always_words"},
		"text guidance":   {"agents_policy: {max_guidance_words: many}\n", "max_guidance_words"},
		"null agent":      {"agents_policy: {max_agent_words: null}\n", "max_agent_words"},
		"rule reason":     {"rules: [{id: a, kind: crutch, summary: b, why_needed: " + long + "}]\n", "why_needed is 241"},
		"rule exit":       {"rules: [{id: a, kind: crutch, summary: b, drop_when: " + long + "}]\n", "drop_when is 241"},
		"skill exit":      {"skills: [{id: a, source: repo, drop_when: " + long + "}]\n", "drop_when is 241"},
		"skill type":      {"skills: [{id: a, source: repo, drop_when: 4}]\n", "drop_when"},
		"agent reason":    {"agents: [{id: a, kind: crutch, purpose: context-isolation, why_needed: " + long + "}]\n", "why_needed is 241"},
		"stage":           {component("stage: retired"), "invalid stage"},
		"date":            {component("stage: archive, review_after: 2026-02-31"), "invalid review_after"},
		"unknown key":     {component("stage: archive, delete: true"), "delete"},
		"option as tag":   {component("archive_tag: --delete"), "archive_tag"},
		"command in tag":  {component("archive_tag: \"a;rm\""), "archive_tag"},
		"range as tag":    {component("archive_tag: a..b"), "archive_tag"},
		"keep reason":     {component("keep_reason: " + long), "keep_reason is 241"},
		"delete when":     {component("delete_when: " + long), "delete_when is 241"},
		"escaping record": {component("decision: ../secret.md"), "decision"},
	} {
		if _, err := resolvePolicy(t, "schema_version: \"1\"\n"+tc.policy); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	if _, err := resolvePolicy(t, "schema_version: \"1\"\n"+component("stage: archive, archive_tag: archive/web-frozen-pre-ch8, review_after: 2026-01-01")); err != nil {
		t.Errorf("a normal lifecycle: %v", err)
	}
}

func TestLifecycleDefaults(t *testing.T) {
	var none *ComponentLifecycle
	now := time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC)
	if none.EffectiveStage() != StageActive || none.Legacy() || none.Disposable() || none.ReviewDue(now) {
		t.Error("a component without a lifecycle is active")
	}
	if l := (&ComponentLifecycle{Stage: StageMigrationEvidence}); !l.Legacy() || l.Disposable() {
		t.Error("migration evidence is legacy but never disposable")
	}
	for date, due := range map[string]bool{"2026-05-01": true, "2026-05-02": false, "": false} {
		if (&ComponentLifecycle{ReviewAfter: date}).ReviewDue(now) != due {
			t.Errorf("%q due on 2 May: want %t", date, due)
		}
	}
}

func TestWordLimitsAreInheritedAndCompared(t *testing.T) {
	limits := func(mode string, always, guidance, agent int) *AgentsPolicyConfig {
		p := &AgentsPolicyConfig{Mode: mode}
		for field, n := range map[**int]int{&p.MaxAlwaysWords: always, &p.MaxGuidanceWords: guidance, &p.MaxAgentWords: agent} {
			if n > 0 {
				*field = new(n)
			}
		}
		return p
	}
	merged := mergeAgentsPolicy(limits("enforce", 100, 200, 300), limits("", 0, 150, 0))
	if merged.Mode != "enforce" || *merged.MaxAlwaysWords != 100 || *merged.MaxGuidanceWords != 150 || *merged.MaxAgentWords != 300 {
		t.Fatalf("merged = %+v", merged)
	}
	if d := limits("", 0, 0, 0).withDefaults(); d.MaxAlwaysWords != nil || d.MaxGuidanceWords != nil || d.MaxAgentWords != nil {
		t.Fatal("the word limits must stay unset")
	}
	for name, tc := range map[string]struct {
		base, head *AgentsPolicyConfig
		want       int
	}{
		"same":            {limits("enforce", 100, 200, 300), limits("enforce", 100, 200, 300), 0},
		"lowered":         {limits("ratchet", 100, 200, 300), limits("ratchet", 90, 190, 290), 0},
		"added":           {limits("enforce", 0, 0, 0), limits("enforce", 9, 9, 9), 0},
		"raised":          {limits("enforce", 100, 200, 300), limits("enforce", 101, 201, 301), 3},
		"removed":         {limits("ratchet", 100, 200, 300), limits("ratchet", 0, 200, 0), 2},
		"policy removed":  {limits("enforce", 100, 0, 0), nil, 1},
		"warn is no gate": {limits("warn", 100, 200, 300), nil, 0},
		"no base":         {nil, limits("enforce", 1, 1, 1), 0},
	} {
		if got := tc.base.LoosenedWordLimits(tc.base, tc.head); len(got) != tc.want {
			t.Errorf("%s: %v, want %d", name, got, tc.want)
		}
	}
	// The base lowered its limits, or added them, after this branch began.
	head := limits("enforce", 100, 200, 0)
	for name, started := range map[string]*AgentsPolicyConfig{"older limits": limits("enforce", 100, 200, 0), "no limits yet": limits("enforce", 0, 0, 0), "no policy yet": nil} {
		if got := limits("enforce", 90, 190, 290).LoosenedWordLimits(started, head); len(got) != 0 {
			t.Errorf("%s: an old branch is blamed: %v", name, got)
		}
	}
}
