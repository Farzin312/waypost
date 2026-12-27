package cli

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func preflightRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q", "-b", "main")
	mustWriteFile(t, filepath.Join(dir, ".waypost.yaml"), `schema_version: "1"
policy: {require_frozen_lock_in_ci: true}
components: [{id: app, root: .}]
checks: [{id: unit, command: "echo unit > ran.txt"}]
`)
	var out, errs bytes.Buffer
	if code := Run([]string{"sync", "--apply", "--offline", "--dir", dir}, &out, &errs); code != 0 {
		t.Fatalf("sync: %d %s%s", code, &out, &errs)
	}
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-q", "-m", "base")
	mustGit(t, dir, "checkout", "-q", "-b", "candidate")
	mustWriteFile(t, filepath.Join(dir, "a.txt"), "a\n")
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-q", "-m", "change")
	return dir
}

func TestVerifyPreflightFlags(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"no base":      {nil, "--preflight requires --base REF"},
		"empty base":   {[]string{"--base", ""}, "--preflight requires --base REF"},
		"mode":         {[]string{"--base", "main", "--mode", "ci"}, "--mode"},
		"default mode": {[]string{"--base", "main", "--mode", "local"}, "--mode"},
		"receipt":      {[]string{"--base", "main", "--receipt", "r.json"}, "--receipt"},
		"markdown":     {[]string{"--base", "main", "--markdown", "r.md"}, "--markdown"},
		"providers":    {[]string{"--base", "main", "--providers"}, "--providers"},
		"jobs":         {[]string{"--base", "main", "--jobs", "2"}, "--jobs"},
		"bootstrap":    {[]string{"--base", "main", "--allow-bootstrap"}, "--allow-bootstrap"},
		"format":       {[]string{"--base", "main", "--format", "yaml"}, "format must be text or json"},
	} {
		t.Run(name, func(t *testing.T) {
			var out, errs bytes.Buffer
			code := Run(append([]string{"verify", "--preflight", "--dir", t.TempDir()}, tc.args...), &out, &errs)
			if code != 2 || !strings.Contains(errs.String(), tc.want) || out.Len() != 0 {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, &out, &errs)
			}
		})
	}
}

func TestVerifyPreflightOutput(t *testing.T) {
	dir := preflightRepo(t)
	run := func(args ...string) (int, string) {
		t.Helper()
		var out, errs bytes.Buffer
		code := Run(append([]string{"verify", "--preflight", "--base", "main", "--frozen", "--offline", "--dir", dir}, args...), &out, &errs)
		if errs.Len() != 0 {
			t.Fatalf("stderr: %s", &errs)
		}
		return code, out.String()
	}

	code, text := run()
	for _, want := range []string{"preflight: CLEAR", "0 project checks ran", "not a verification receipt", "The change is not verified",
		"[both] echo unit > ran.txt", "waypost sync --check --offline --ref HEAD"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	if code != 0 || strings.Contains(text, "PASS") {
		t.Fatalf("exit %d:\n%s", code, text)
	}

	code, raw := run("--format", "json")
	var fields map[string]any
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		t.Fatal(err)
	}
	if code != 0 || fields["kind"] != "waypost-floor-preflight" || fields["verdict"] != "clear" || fields["project_checks_executed"] != float64(0) {
		t.Fatalf("exit %d: %s", code, raw)
	}
	for _, banned := range []string{"receipt_version", "authority", "summary", "PASS"} {
		if strings.Contains(raw, banned) {
			t.Errorf("JSON contains %q: %s", banned, raw)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "ran.txt")); !os.IsNotExist(err) {
		t.Fatalf("preflight ran a project command: %v", err)
	}

	mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), "x\n")
	if code, text = run(); code != 1 || !strings.Contains(text, "preflight: INCOMPLETE") {
		t.Fatalf("dirty worktree: exit %d\n%s", code, text)
	}
	mustGit(t, dir, "add", ".")
	mustWriteFile(t, filepath.Join(dir, ".waypost.yaml"), `schema_version: "1"
policy: {require_frozen_lock_in_ci: true, enforce_base_floor_in_ci: false}
components: [{id: app, root: .}]
checks: [{id: unit, command: "echo \e[31munit"}]
`)
	mustGit(t, dir, "commit", "-q", "-am", "weaken the floor without its lock")
	// The escape in the command must not reach the terminal.
	if code, text = run(); code != 1 || !strings.Contains(text, "preflight: BLOCKED") || !strings.Contains(text, "enforce_base_floor_in_ci") ||
		!strings.Contains(text, "(modified: base and head define it differently)") || strings.Contains(text, "\x1b") {
		t.Fatalf("weakened floor: exit %d\n%s", code, text)
	}
}

// An empty, unquoted $BASE leaves --base to take --preflight as its value. That
// must stop instead of becoming a real run.
func TestVerifyPreflightTakenAsAValueRunsNothing(t *testing.T) {
	dir := preflightRepo(t)
	marker := filepath.Join(dir, "ran.txt")
	t.Chdir(t.TempDir()) // a regression would write a receipt named --preflight here
	// Work state lives under .git, so every file counts.
	files := func() string {
		t.Helper()
		var b strings.Builder
		if err := filepath.WalkDir(dir, func(name string, _ fs.DirEntry, err error) error {
			b.WriteString(name + "\n")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	before := files()
	for name, args := range map[string][]string{
		"base":            {"--base", "--preflight"},
		"one dash":        {"--base", "-preflight"},
		"joined":          {"--base=--preflight"},
		"explicit true":   {"--base", "--preflight=true"},
		"more flags":      {"--base", "--preflight", "--format", "json"},
		"another flag":    {"--receipt", "--preflight"},
		"repeated, taken": {"--preflight", "--base", "--preflight"},
		"markdown":        {"--markdown", "--preflight", "--base", "main"},
	} {
		t.Run(name, func(t *testing.T) {
			var out, errs bytes.Buffer
			code := runVerify(append([]string{"--dir", dir}, args...), &out, &errs)
			if code != 2 || out.Len() != 0 || !strings.Contains(errs.String(), "--preflight was consumed") || !strings.Contains(errs.String(), "--base REF requires a value") {
				t.Errorf("exit %d, stdout %q, stderr %q", code, &out, &errs)
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("a project command ran: %v", err)
			}
		})
	}
	if after := files(); after != before {
		t.Fatalf("the refused runs wrote files:\n%s\nbefore:\n%s", after, before)
	}

	// The same repository does run its command without the mistake, and an
	// explicit false is a real choice.
	var out, errs bytes.Buffer
	if code := runVerify([]string{"--dir", dir, "--base", "main", "--preflight=false", "--offline"}, &out, &errs); code != 0 {
		t.Fatalf("control: exit %d %s%s", code, &out, &errs)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("control did not run the command: %v", err)
	}
}
