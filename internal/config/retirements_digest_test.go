package config

import (
	"os"
	"path/filepath"
	"testing"
)

const digestFixture = `schema_version: "1"
name: digest
extends: "builtin:base@1.6.0"
policy: {trust_paths: [AGENTS.md], max_context_items: 9}
rules:
  - {id: one-source, kind: invariant, summary: "Edit the source."}
components:
  - {id: api, root: api, checks: [test], depends_on: [web]}
  - {id: web, root: web}
checks:
  - {id: test, command: "go test ./...", required: true, timeout_seconds: 60}
agents_policy: {mode: warn}
guard_policy: {mode: warn}
disable_rules: [unused]
`

// The digest was computed by v0.14.0. A field without omitempty changes it, and
// every existing .waypost.lock would then fail.
func TestDigestIsUnchangedWithoutRetirements(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ConfigFileName), []byte(digestFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	resolved, err := Load(dir, LoadOptions{Mode: "ci", Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	const v014 = "3b97c90760be78dadfb709680480078c9fc2e60fe7f51880b406264f7d0f9a2c"
	if resolved.PolicyDigest != v014 {
		t.Fatalf("policy digest changed to %s, want %s", resolved.PolicyDigest, v014)
	}
}
