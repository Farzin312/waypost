//go:build !windows

package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUIReportsSetupFailureWithoutDuplicatingProxyOutput(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("WAYPOST_CACHE_DIR", t.TempDir())
	t.Setenv("WAYPOST_NO_AUTO_DOWNLOAD", "")
	t.Setenv("WAYPOST_UI_SPEC", "")
	writeTool := func(name, script string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script), 0755); err != nil {
			t.Fatal(err)
		}
	}
	writeTool("npm", "echo 'locked install failed' >&2\nexit 41\n")
	var stdout, stderr bytes.Buffer
	code := uiExit([]string{"ensure", "--bundled", "--format", "path"}, &stdout, &stderr)
	if code != 41 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "npm ci") || !strings.Contains(stderr.String(), "locked install failed") {
		t.Fatalf("installer exit %d, stdout %q, stderr %q", code, &stdout, &stderr)
	}
	stderr.Reset()
	writeTool("waypost-ui", "if [ \"$1\" = --version ]; then echo 0.3.0; exit 0; fi\necho 'check failed' >&2\nexit 7\n")
	code = uiExit([]string{"static"}, &stdout, &stderr)
	if code != 7 || stdout.Len() != 0 || stderr.String() != "check failed\n" {
		t.Fatalf("proxy exit %d, stdout %q, stderr %q", code, &stdout, &stderr)
	}
}
