//go:build !windows

package verify

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
	sum := sha256.Sum256([]byte(uiprovision.PinnedSpec))
	bin := filepath.Join("tools", uiprovision.Binary, fmt.Sprintf("%s-%x", uiprovision.PinnedVersion, sum[:6]), "node_modules", ".bin", uiprovision.Binary)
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
