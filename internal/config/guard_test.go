package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGuardPolicyDefaultsPathsAndDigest(t *testing.T) {
	dir := t.TempDir()
	const yaml = "schema_version: '1'\n"
	load := func(body string) (*ResolvedConfig, error) {
		return Load(dir, LoadOptions{Mode: "ci", HasRootBytes: true, OverrideRootRaw: []byte(yaml + body)})
	}
	r, err := load("guard_policy: {}\n")
	if err != nil || r.Effective.GuardPolicy.Mode != "warn" || len(r.Effective.GuardPolicy.MigrationGlobs()) != 5 {
		t.Fatalf("default guard config: %+v, %v", r, err)
	}
	want, err := load("guard_policy: {mode: ratchet}\n")
	if err != nil || want.Effective.GuardPolicy.Baseline != DefaultGuardBaselinePath {
		t.Fatalf("default ratchet config: %+v, %v", want, err)
	}
	explicit, err := load("guard_policy: {mode: ratchet, baseline: .waypost.guard-baseline.json}\n")
	if err != nil || explicit.PolicyDigest != want.PolicyDigest {
		t.Fatalf("equivalent defaults should preserve digest: %+v, %v", explicit, err)
	}
	inherited, err := load("guard_policy: {database: {}}\n")
	if err != nil {
		t.Fatal(err)
	}
	disabled, err := load("guard_policy: {database: {migration_paths: []}}\n")
	if err != nil || len(disabled.Effective.GuardPolicy.MigrationGlobs()) != 0 || disabled.PolicyDigest == inherited.PolicyDigest {
		t.Fatalf("empty custom migration paths were not locked: %+v, %v", disabled, err)
	}
	for _, tc := range []struct {
		body string
		want bool
	}{
		{"{}", true},
		{"{security: {enabled: false}}", false},
		{"{env_hygiene: false}", false},
		{"{security: {enabled: false}, env_hygiene: true}", true},
	} {
		resolved, err := load("guard_policy: " + tc.body + "\n")
		if err != nil || resolved.Effective.GuardPolicy.EnvHygieneEnabled() != tc.want {
			t.Errorf("guard_policy %s: %+v, %v", tc.body, resolved, err)
		}
	}
	for _, body := range []string{
		"guard_policy: {mode: off}\n",
		"guard_policy: {baseline: .git/settings}\n",
		"guard_policy: {baseline: ../guard.json}\n",
		"guard_policy: {ignore_paths: ['../outside/**']}\n",
		"guard_policy: {scalability: {max_file_lines: 0}}\n",
		"guard_policy: {env_hygiene: invalid}\n",
	} {
		if _, err := load(body); err == nil {
			t.Errorf("accepted %q", body)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, DefaultGuardBaselinePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := load("guard_policy: {mode: ratchet}\n"); err == nil {
		t.Fatal("accepted directory as baseline")
	}
}
