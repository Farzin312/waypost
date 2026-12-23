//go:build !windows

package verify

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/uiprovision"
)

func TestVerifyFallbackUIPathIsLocalOnly(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	bins := t.TempDir()
	for _, name := range []string{"git", "sh"} {
		tool, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("%s is unavailable: %v", name, err)
		}
		if err := os.Symlink(tool, filepath.Join(bins, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", bins)
	cache := t.TempDir()
	t.Setenv("WAYPOST_CACHE_DIR", cache)
	t.Setenv("WAYPOST_NO_AUTO_DOWNLOAD", "1")
	t.Setenv("WAYPOST_UI_SPEC", "")
	sum := sha256.Sum256([]byte("waypost-ui@0.1.0"))
	bin := filepath.Join("tools", uiprovision.Binary, fmt.Sprintf("%s-%x", "0.1.0", sum[:6]), "node_modules", ".bin", uiprovision.Binary)
	writeBoundaryFixture(t, cache, bin, "#!/bin/sh\necho 0.1.0\n")
	if err := os.Chmod(filepath.Join(cache, bin), 0o755); err != nil {
		t.Fatal(err)
	}
	gitBoundaryFixture(t, dir, "init", "-b", "main")
	writeBoundaryFixture(t, dir, config.ConfigFileName, `schema_version: '1'
checks:
  - id: ui-static
    command: 'command -v waypost-ui'
    requires_bin: waypost-ui
    required: true
`)
	writeBoundaryLock(t, dir)
	gitBoundaryFixture(t, dir, "add", ".")
	gitBoundaryFixture(t, dir, "commit", "-m", "base")
	gitBoundaryFixture(t, dir, "checkout", "-b", "candidate")
	gitBoundaryFixture(t, dir, "commit", "--allow-empty", "-m", "candidate")
	for _, tc := range []struct {
		options Options
		want    string
	}{
		{Options{Mode: "local", All: true}, StatusPass},
		{Options{Mode: "local", All: true, Offline: true}, StatusFail},
		{Options{Mode: "ci", All: true, Base: "main", Frozen: true}, StatusFail},
	} {
		r, err := Run(dir, tc.options)
		if err != nil || len(r.Checks) != 1 || r.Checks[0].Status != tc.want {
			t.Fatalf("verify(%+v) = %+v, %v", tc.options, r, err)
		}
	}
	if _, err := exec.LookPath("waypost-ui"); err == nil {
		t.Fatal("verify changed the process PATH")
	}
	// The command above succeeds for any executable on PATH. Verification
	// must reject a broken shim even when the check itself only looks it up.
	writeBoundaryFixture(t, bins, uiprovision.Binary, "#!/bin/sh\necho broken\n")
	if err := os.Chmod(filepath.Join(bins, uiprovision.Binary), 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := Run(dir, Options{Mode: "ci", All: true, Base: "main", Frozen: true})
	if err != nil || len(r.Checks) != 1 || r.Checks[0].Status != StatusFail {
		t.Fatalf("broken shim: %+v %v", r, err)
	}
}

// A release from before probe.sharpness reads past it, so its pass would hide a
// change that switches the picture check off.
func TestVerifyRefusesAToolThatCannotReadPictureSettings(t *testing.T) {
	dir, bins := t.TempDir(), t.TempDir()
	for _, name := range []string{"git", "sh"} {
		tool, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("%s is unavailable: %v", name, err)
		}
		if err := os.Symlink(tool, filepath.Join(bins, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bins)
	t.Setenv("WAYPOST_CACHE_DIR", t.TempDir())
	t.Setenv("WAYPOST_NO_AUTO_DOWNLOAD", "1")
	t.Setenv("WAYPOST_UI_SPEC", "")
	install := func(version string) {
		t.Helper()
		writeBoundaryFixture(t, bins, uiprovision.Binary, "#!/bin/sh\necho "+version+"\n")
		if err := os.Chmod(filepath.Join(bins, uiprovision.Binary), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	status := func(options Options) (string, string) {
		t.Helper()
		r, err := Run(dir, options)
		if err != nil || len(r.Checks) != 1 {
			t.Fatalf("verify(%+v) = %+v, %v", options, r, err)
		}
		return r.Checks[0].Status, r.Checks[0].Reason
	}
	contract := func(message, body string) {
		t.Helper()
		writeBoundaryFixture(t, dir, "apps/site/ui/contract.v1.yaml", body)
		gitBoundaryFixture(t, dir, "add", ".")
		gitBoundaryFixture(t, dir, "commit", "-m", message)
	}
	gitBoundaryFixture(t, dir, "init", "-b", "main")
	writeBoundaryFixture(t, dir, config.ConfigFileName, `schema_version: '1'
checks:
  - id: ui-static
    command: 'waypost-ui static'
    requires_bin: waypost-ui
    required: true
`)
	writeBoundaryLock(t, dir)
	contract("base", "framework: html\n")
	gitBoundaryFixture(t, dir, "checkout", "-b", "candidate")
	gitBoundaryFixture(t, dir, "commit", "--allow-empty", "-m", "candidate")
	ci := Options{Mode: "ci", All: true, Base: "main", Frozen: true}
	install("0.3.1")
	if got, why := status(ci); got != StatusPass {
		t.Fatalf("without picture settings: %s %s", got, why)
	}
	contract("off", "framework: html\nprobe: { sharpness: off }\n")
	for _, options := range []Options{ci, {Mode: "local", All: true}} {
		if got, why := status(options); got != StatusFail || !strings.Contains(why, "needs waypost-ui 0.4.0, and this is 0.3.1") {
			t.Fatalf("%s with picture settings: %s %s", options.Mode, got, why)
		}
	}
	install("0.4.0")
	if got, why := status(ci); got != StatusPass {
		t.Fatalf("current release: %s %s", got, why)
	}
	// Taking the settings out again is a change to them as well.
	gitBoundaryFixture(t, dir, "branch", "-f", "main", "candidate")
	contract("gone", "framework: html\n")
	install("0.3.1")
	if got, _ := status(ci); got != StatusFail {
		t.Fatalf("settings only on the base: %s", got)
	}
}
