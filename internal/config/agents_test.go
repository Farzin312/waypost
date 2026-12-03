package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGovernanceInheritanceAndExplicitZero(t *testing.T) {
	dir := t.TempDir()
	for name, contents := range map[string]string{
		"parent.yaml": `schema_version: "1"
agents_policy: {mode: ratchet, baseline: "policy/debt.json", max_skills: 16, max_skill_lines: 200, canonical_skills_dir: ".agents/skills"}
skills:
  - {id: review, source: repo, kind: invariant, trigger: auto, paths: ["src/**"]}
agents:
  - {id: inventory, kind: crutch, purpose: tool-restriction, read_only: true, review_after: "2027-06-01"}
`,
		".waypost.yaml": `schema_version: "1"
extends: parent.yaml
agents_policy: {max_skills: 0, max_auto_entries: 0}
skills:
  - {id: review, source: repo, kind: invariant}
agents:
  - {id: inventory, kind: invariant, purpose: context-isolation}
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p, err := Load(dir, LoadOptions{Mode: "ci"})
	if err != nil {
		t.Fatal(err)
	}
	c := p.Effective
	a := c.AgentsPolicy
	if a.Mode != "ratchet" || a.Baseline != "policy/debt.json" || *a.MaxSkills != 0 || *a.MaxAutoEntries != 0 ||
		*a.MaxSkillLines != 200 || *a.MaxAgents != 4 || *a.MaxDescriptionChars != 320 || a.CanonicalSkillsDir != ".agents/skills" {
		t.Fatalf("merged policy = %+v", a)
	}
	if len(c.Agents) != 1 || c.Agents[0].ReadOnly || c.Agents[0].Trigger != "on-demand" || c.Agents[0].ReviewAfter != "" ||
		len(c.Skills) != 1 || c.Skills[0].Trigger != "" || len(c.Skills[0].Paths) != 0 {
		t.Fatalf("entry replacement agents=%+v skills=%+v", c.Agents, c.Skills)
	}
	for _, mode := range []string{"{}", "{mode: ratchet}"} {
		res, err := Load(dir, LoadOptions{Mode: "ci", OverrideRootRaw: []byte("schema_version: '1'\nagents_policy: " + mode + "\n")})
		if err != nil {
			t.Fatal(err)
		}
		got := res.Effective.AgentsPolicy
		if *got.MaxSkills != 8 || *got.MaxAgents != 4 || *got.MaxAutoEntries != 4 || *got.MaxSkillLines != 160 ||
			mode == "{}" && (got.Mode != "warn" || got.Baseline != "") ||
			mode != "{}" && (got.Mode != "ratchet" || got.Baseline != DefaultAgentsBaselinePath) {
			t.Fatalf("defaults for %s = %+v", mode, got)
		}
	}
}

func TestGovernanceConfigRejectsUnsafeInputs(t *testing.T) {
	for _, yaml := range []string{
		"agents_policy: {mode: off}",
		"agents_policy: {unknown: true}",
		"agents_policy: {max_agents: -1}",
		"agents_policy: {max_skills: '1'}",
		"agents_policy: {max_skill_lines: 0}",
		"agents_policy: {max_skill_lines: 501}",
		"agents_policy: {max_description_chars: 1025}",
		"agents_policy: {max_auto_entries: 17}",
		"agents_policy: {canonical_skills_dir: .claude/skills}",
		"agents_policy: {canonical_agents_dir: custom/agents}",
		"agents_policy: {baseline: ../bad}",
		"agents_policy: {baseline: .GIT/debt}",
		"agents: [{id: bad_name, kind: invariant, purpose: context-isolation}]",
		"agents: [{id: test, kind: invariant, purpose: wrong}]",
		"agents: [{id: test, kind: invariant, purpose: context-isolation, review_after: '2025-02-29'}]",
		"agents: [{id: test, kind: invariant, purpose: context-isolation, paths: [x, x]}]",
		"skills: [{id: test, source: repo, trigger: automatic}]",
		"skills: [{id: test, source: repo, paths: [12]}]",
		"agents: [{id: test, kind: invariant, purpose: context-isolation, read_only: yes}]",
		"checks: [{id: foo, command: test, report: ../outside.json}]",
		"checks: [{id: foo, command: test, report: .git/external.json}]",
		"checks: [{id: foo, command: test, report: .waypost/another.json}]",
		"checks: [{id: foo, command: test, report: .waypost.agents-baseline.json}]",
		"checks: [{id: foo, command: test, report: .GITHUB/WORKFLOWS/report.json}]",
		"checks: [{id: foo, command: test, report: false}]",
	} {
		if _, err := ParseBytes([]byte("schema_version: '1'\n"+yaml+"\n"), "test"); err == nil {
			t.Errorf("accepted %s", yaml)
		}
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "directory.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Load(dir, LoadOptions{OverrideRootRaw: []byte("schema_version: '1'\nagents_policy: {mode: ratchet, baseline: directory.json}\n")})
	if err == nil || !strings.Contains(err.Error(), "regular") {
		t.Fatalf("expected a regular baseline file, got %v", err)
	}
}
