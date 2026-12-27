package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Farzin312/waypost/internal/outdated"
)

func TestOutdatedOfflineCLI(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, ".waypost.yaml"), `schema_version: '1'
extends: builtin:base@1.1.0
rules:
  - {id: past, kind: crutch, summary: Review, review_after: '2000-01-01'}
`)
	mustWriteFile(t, filepath.Join(dir, "package.json"), "{}")
	var out, stderr bytes.Buffer
	if code := Run([]string{"outdated", "--dir", dir, "--offline", "--format", "json"}, &out, &stderr); code != 0 {
		t.Fatalf("offline exit %d: %s", code, &stderr)
	}
	var report outdated.Report
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.SchemaVersion != "1" || !report.Offline || len(report.StalePresets) != 1 ||
		len(report.ExpiredCrutches) != 1 || report.OutdatedPackages == nil || report.ToolNotes == nil {
		t.Fatalf("unexpected offline report: %s", &out)
	}
	out.Reset()
	if code := Run([]string{"outdated", "--dir", dir, "--offline"}, &out, &stderr); code != 0 ||
		!strings.Contains(out.String(), "past review date passed") || !strings.Contains(out.String(), "builtin:base@1.7.0") {
		t.Fatalf("text report exit %d: stdout=%s stderr=%s", code, &out, &stderr)
	}
	if code := Run([]string{"outdated", "--dir", dir, "--format", "xml"}, &out, &stderr); code != 1 {
		t.Fatalf("invalid format exit %d", code)
	}
}

func TestOutdatedTextShowsLifecycleFindings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	run := func(policy string) string {
		mustWriteFile(t, filepath.Join(dir, ".waypost.yaml"), "schema_version: '1'\n"+policy)
		return string(command(t, 0, "outdated", "--dir", dir, "--offline"))
	}
	if out := run(""); !strings.Contains(out, "No findings.") {
		t.Fatal(out)
	}
	soon := time.Now().UTC().AddDate(0, 0, 7).Format(time.DateOnly)
	if out := run("rules: [{id: near, kind: crutch, summary: Review, review_after: '" + soon + "'}]\n"); !strings.Contains(out, "rule near review due by "+soon) || strings.Contains(out, "No findings.") {
		t.Fatal(out)
	}
	out := run("agents: [{id: critic, kind: invariant, purpose: context-isolation, superseded_by: ['check:guard']}]\nchecks: [{id: guard, command: 'echo ok'}]\n")
	if !strings.Contains(out, "agent critic superseded by check:guard") || !strings.Contains(out, "waypost skills retire critic --agent") || strings.Contains(out, "--apply") || strings.Contains(out, "No findings.") {
		t.Fatal(out)
	}
}

func TestOutdatedOnlineAcceptsNPMExitOneWithUpdates(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a fake POSIX npm executable")
	}
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "package.json"), "{}")
	bin := t.TempDir()
	npm := filepath.Join(bin, "npm")
	mustWriteFile(t, npm, `#!/bin/sh
[ "$#" -eq 2 ] && [ "$1" = outdated ] && [ "$2" = --json ] || exit 2
touch "$WAYPOST_TEST_NPM_MARKER"
printf '%s\n' '{"library":[{"current":"2.0.0","latest":"2.1.0"},{"current":"1.0.0","latest":"2.1.0"}],"other":{"current":"1.0.0","latest":"1.0.1"}}'
exit 1
`)
	if err := os.Chmod(npm, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(bin, "ran-npm")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("WAYPOST_TEST_NPM_MARKER", marker)
	run := func(want int, sub string, args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		if code := Run(append([]string{sub, "--dir", dir}, args...), &out, &stderr); code != want {
			t.Fatalf("%s exit %d, want %d: stdout=%s stderr=%s", sub, code, want, &out, &stderr)
		}
		return out.String()
	}
	run(0, "init")
	run(0, "context")
	run(0, "sync", "--check")
	run(0, "verify", "--all")
	run(0, "outdated", "--offline")
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("native tool ran outside an explicit online check: %v", err)
	}
	raw := run(0, "outdated", "--format", "json")
	var report outdated.Report
	if err := json.Unmarshal([]byte(raw), &report); err != nil || report.Offline ||
		len(report.OutdatedPackages) != 3 || report.OutdatedPackages[0].Kind != "major" ||
		report.OutdatedPackages[1].Kind != "minor" || report.OutdatedPackages[2].Kind != "patch" {
		t.Fatalf("online report: %s, %v", raw, err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, npm, "#!/bin/sh\nprintf '%s\\n' '{\"error\":{\"code\":\"EACCES\"}}'\nexit 1\n")
	run(1, "outdated", "--format", "json")
}
