package verify

import (
	"strings"
	"testing"
)

const mixedPolicy = `schema_version: "1"
policy: {require_frozen_lock_in_ci: false}
boundaries: {enabled: true, mode: enforce, no_cycles: %CYCLES%}
components:
  - {id: web, root: web, paths: ["web/**"]}
  - {id: server, root: server, paths: ["server/**"]}
`

// Zero violations among files that nobody parsed is not a pass.
func TestUnparsedBoundariesWarn(t *testing.T) {
	for name, tc := range map[string]struct {
		policy, server, status string
	}{
		"unread and governed":   {"true", "Main.java", StatusWarn},
		"unread but ungoverned": {"false", "Main.java", StatusPass},
		"mixed cycles":          {"true", "Main.java", StatusWarn},
		"mixed declared":        {"false, enforce_declared_deps: true", "Main.java", StatusWarn},
		"mixed rule":            {"false, rules: [{id: isolated, from: server, deny_depends_on: [web]}]", "Main.java", StatusWarn},
		"read":                  {"true", "main.go", StatusPass},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			gitBoundaryFixture(t, dir, "init", "-q", "-b", "main")
			writeBoundaryFixture(t, dir, ".waypost.yaml", strings.Replace(mixedPolicy, "%CYCLES%", tc.policy, 1))
			writeBoundaryFixture(t, dir, "web/a.ts", "export {}\n")
			writeBoundaryFixture(t, dir, "server/"+tc.server, "package server\n")
			if strings.HasPrefix(name, "mixed") {
				writeBoundaryFixture(t, dir, "server/helper.go", "package server\n")
			}
			gitBoundaryFixture(t, dir, "add", ".")
			gitBoundaryFixture(t, dir, "commit", "-q", "-m", "base")
			writeBoundaryFixture(t, dir, "web/a.ts", "export const a = 1\n")
			for _, mode := range []string{"local", "ci"} {
				if mode == "ci" {
					gitBoundaryFixture(t, dir, "commit", "-q", "-am", "change")
				}
				base := "HEAD"
				if mode == "ci" {
					base = "HEAD~1"
				}
				rec, err := Run(dir, Options{Mode: mode, Base: base, Offline: true})
				if err != nil {
					t.Fatal(err)
				}
				check := onlyBoundaryCheck(t, rec)
				if check.Status != tc.status || rec.Summary.Outcome != tc.status {
					t.Fatalf("%s: %s (%s), outcome %s", mode, check.Status, check.Reason, rec.Summary.Outcome)
				}
				if unread := strings.HasSuffix(tc.server, ".java"); strings.Contains(check.Reason, "1 java file(s) not parsed") != unread {
					t.Fatalf("%s: reason %q", mode, check.Reason)
				}
				if tc.status == StatusWarn && !strings.Contains(check.Reason, "boundaries of server are unchecked because Waypost cannot parse java") {
					t.Fatalf("%s: reason %q", mode, check.Reason)
				}
			}
		})
	}
}
