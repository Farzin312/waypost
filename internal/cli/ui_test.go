//go:build !windows

package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/uiprovision"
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

// An installed waypost-ui from before 0.4.0 knows nothing about pictures. The
// bundled one takes over, and where that is impossible the gap is said aloud.
func TestUIProbeMeasuresPicturesWithAnOlderInstall(t *testing.T) {
	bin, cache := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("WAYPOST_CACHE_DIR", cache)
	t.Setenv("WAYPOST_NO_AUTO_DOWNLOAD", "1")
	t.Setenv("WAYPOST_UI_SPEC", "")
	tool := func(path, version string) {
		t.Helper()
		mustWriteFile(t, path, "#!/bin/sh\n[ \"$1\" = --version ] && echo "+version+" && exit 0\necho "+version+" \"$@\"\n")
		if err := os.Chmod(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	probe := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		code := uiExit(append([]string{"probe"}, args...), &stdout, &stderr)
		return code, stdout.String(), stderr.String()
	}
	installed := filepath.Join(bin, "waypost-ui")
	tool(installed, "0.3.1")
	if code, out, note := probe("--url", "x"); code != 0 || out != "0.3.1 probe --url x\n" || !strings.Contains(note, "pictures were not measured") {
		t.Fatalf("no bundle: %d %q %q", code, out, note)
	}
	for _, args := range [][]string{{"--only", "sharpness"}, {"--only=sharpness"}, {"--screens", "390x844@3"}} {
		if code, out, note := probe(args...); code == 0 || out != "" || !strings.Contains(note, "needs waypost-ui 0.4.0") {
			t.Fatalf("%v without a bundle: %d %q %q", args, code, out, note)
		}
	}
	tool(installed, "0.4.0")
	if code, out, note := probe("--only", "sharpness"); code != 0 || out != "0.4.0 probe --only sharpness\n" || note != "" {
		t.Fatalf("current install: %d %q %q", code, out, note)
	}
	// An older static run would accept any picture setting, even one that switches the check off.
	tool(installed, "0.3.1")
	repo := t.TempDir()
	static := func(contract string) (int, string) {
		t.Helper()
		mustWriteFile(t, filepath.Join(repo, "ui/contract.v1.yaml"), contract)
		var stdout, stderr bytes.Buffer
		return uiExit([]string{"static", "--dir", repo}, &stdout, &stderr), stdout.String() + stderr.String()
	}
	if code, out := static("framework: html\n"); code != 0 || !strings.HasPrefix(out, "0.3.1 static") {
		t.Fatalf("static without picture settings: %d %q", code, out)
	}
	if code, out := static("probe: { sharpness: off }\n"); code == 0 || !strings.Contains(out, "needs waypost-ui 0.4.0") {
		t.Fatalf("static with picture settings: %d %q", code, out)
	}
	tool(installed, "0.3.1")
	t.Setenv("WAYPOST_UI_SPEC", "waypost-ui@0.3.1")
	if _, err := pictureTool(uiprovision.Result{Path: installed, Version: "0.3.1"}, true, []string{"--only"}, nil); err != nil {
		t.Fatalf("an explicit choice of tool was overruled: %v", err)
	}
}
