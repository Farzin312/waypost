package syncer

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/config"
)

func TestSyncNamesComponentsWithUntestedFixes(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.test", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	syncWrite(t, dir, config.ConfigFileName, "schema_version: '1'\ncomponents:\n  - {id: map, root: src/map, paths: ['src/map/**']}\n  - {id: auth, root: src/auth, paths: ['src/auth/**']}\n")
	commit := func(subject string, n int, files ...string) {
		t.Helper()
		for i := range n {
			for _, rel := range files {
				syncWrite(t, dir, rel, fmt.Sprintf("// %s %d\n", subject, i))
			}
			git("add", ".")
			git("commit", "-q", "-m", subject)
		}
	}
	advice := func() []string {
		t.Helper()
		report, err := Run(dir, Options{Offline: true})
		if err != nil {
			t.Fatal(err)
		}
		return subjectsOf(report, "untested_fixes")
	}
	commit("fix(map): labels", untestedFixCount-1, "src/map/view.ts")
	commit("feat: fixtures", 3, "src/map/view.ts")
	commit("fix: token", untestedFixCount+2, "src/auth/token.ts", "src/auth/token.test.ts")
	if got := advice(); len(got) != 0 {
		t.Fatalf("advice below the threshold or with tests: %q", got)
	}
	commit("Fix map zoom", 1, "src/map/view.ts", "docs/map.md")
	if got := advice(); strings.Join(got, ",") != "map" {
		t.Fatalf("advice = %q, want map", got)
	}
}
