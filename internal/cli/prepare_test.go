package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/uiprovision"
	"github.com/Farzin312/waypost/internal/version"
)

func TestPrepareEmptyAndLateUI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shim")
	}
	dir, bin := t.TempDir(), t.TempDir()
	t.Setenv("WAYPOST_UI_SPEC", "")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	shim := filepath.Join(bin, "waypost-ui")
	mustWriteFile(t, shim, `#!/bin/sh
set -eu
case "$1" in
 --version) echo 0.3.0;;
 init)
  mkdir -p ui design
  [ -f ui/contract.v1.yaml ] || echo 'schema_version: "1"' > ui/contract.v1.yaml
  case "$*" in *--with-design-docs*) [ -f design/shape.md ] || echo "$*" > design/shape.md ;; esac
  case "$*" in *--story*) touch design/story.md ;; esac;;
 proto) printf '%s\n' "$2" "$3";;
 *) exit 2;;
esac
`)
	if err := os.Chmod(shim, 0755); err != nil {
		t.Fatal(err)
	}
	args := []string{"prepare", "--format", "json", "--dir", dir}
	check := func(extra ...string) map[string]any {
		t.Helper()
		raw := command(t, 0, append(slices.Clone(args), extra...)...)
		var p map[string]any
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err, string(raw))
		}
		return p
	}
	if p := check("--story"); p["ui"] != false || p["story"] != true || p["phase"] != "new" {
		t.Fatal(p)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("dry run wrote %v: %v", files, err)
	}
	if p := check("--apply", "--ci"); p["ui"] != false {
		t.Fatal(p)
	}
	read := func(name string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	if !strings.Contains(read("AGENTS.md"), "waypost prepare --apply") {
		t.Fatal("missing entrypoint")
	}
	old := strings.Replace(read(starterWorkflowPath), "waypost@v"+version.CLIVersion, "waypost@v0.6.0", 1)
	mustWriteFile(t, filepath.Join(dir, starterWorkflowPath), old)
	check("--apply")
	if read(starterWorkflowPath) != old {
		t.Fatal("changed a working pin without a workflow transition")
	}
	mustWriteFile(t, filepath.Join(dir, "package.json"), `{"dependencies":{"next":"15"}}`)
	if p := check(); p["ui"] != true || p["wired"] != false {
		t.Fatal(p)
	}
	if p := check("--apply", "--story"); p["wired"] != true {
		t.Fatal(p)
	}
	cfg := effectiveConfig(t, dir)
	if !slices.Contains(cfg.Policy.TrustPaths, agentgov.UIContractPath) || !slices.ContainsFunc(cfg.Checks, agentgov.IsUICheck) || !strings.Contains(read("design/shape.md"), "--story") || !strings.Contains(read(starterWorkflowPath), "waypost@v"+version.CLIVersion+"\n") || !strings.Contains(read(starterWorkflowPath), "ui ensure --bundled") {
		t.Fatal("incomplete setup")
	}
	currentUI := read(starterWorkflowPath)
	for _, pair := range []struct{ pin, ui string }{
		{"0.6.0", "0.3.0"},
		{"0.6.1", "0.3.0"},
		{"0.6.2", "0.3.1"},
		{"0.6.3", "0.3.1"},
		{"0.7.0", "0.3.1"},
		{"0.8.0", "0.3.1"},
		{"0.9.0", "0.3.1"},
		{"0.10.0", "0.3.1"},
		{"0.11.0", "0.3.1"},
		{"0.12.0", "0.3.1"},
		{"0.13.0", "0.4.0"},
		{"0.14.0", "0.4.0"},
		{"0.15.0", "0.4.0"},
		{"0.16.0", "0.4.0"},
		{"0.16.1", "0.4.0"},
		{"0.17.0", "0.4.0"},
		{"0.23.4", "0.9.12"},
		{"2.0.0", "1.0.0"},
	} {
		pin := pair.pin
		previous := strings.Replace(currentUI, "waypost@v"+version.CLIVersion, "waypost@v"+pin, 1)
		withUI := func(ui string) string {
			return strings.Replace(previous, `= "`+uiprovision.PinnedVersion+`"`, `= "`+ui+`"`, 1)
		}
		for _, broken := range []string{"latest", "0.4", "", "0.4.0-rc.1", "0.04.0"} {
			if sameStarter([]byte(withUI(broken)), []byte(currentUI)) {
				t.Fatalf("accepted the UI pin %q for %s", broken, pin)
			}
		}
		previous = withUI(pair.ui)
		if !sameStarter([]byte(previous), []byte(currentUI)) || sameStarter([]byte(previous+"# custom\n"), []byte(currentUI)) {
			t.Fatalf("starter detection lost the exact %s workflow", pin)
		}
		mustWriteFile(t, filepath.Join(dir, starterWorkflowPath), previous)
		check("--apply")
		if read(starterWorkflowPath) != previous {
			t.Fatalf("rewrote working %s pins without a new tooling need", pin)
		}
	}
	custom := old + "# project change\n"
	mustWriteFile(t, filepath.Join(dir, starterWorkflowPath), custom)
	check("--apply")
	if read(starterWorkflowPath) != custom {
		t.Fatal("rewrote custom v0.6.0 CI")
	}
	raw := read(config.ConfigFileName)
	mustWriteFile(t, filepath.Join(dir, "design/shape.md"), "custom")
	check("--apply", "--story")
	if read(config.ConfigFileName) != raw || read("design/shape.md") != "custom" {
		t.Fatal("repeated apply rewrote user choices")
	}
	if got := string(command(t, 0, "ui", "proto", "new", "test with spaces")); got != "new\ntest with spaces\n" {
		t.Fatalf("proxy: %q", got)
	}
}

func TestPrepareRespectsPolicyAndOffline(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "index.html"), "")
	command(t, 0, "init", "--ui", "off", "--dir", dir)
	command(t, 0, "prepare", "--apply", "--dir", dir)
	if _, err := os.Stat(filepath.Join(dir, "ui")); !os.IsNotExist(err) {
		t.Fatal("opt-out ignored")
	}
	command(t, 1, "prepare", "--apply", "--ui", "on", "--dir", dir)
	dir = t.TempDir()
	frozenFixture(t, dir, "name: original\n")
	mustWriteFile(t, filepath.Join(dir, ".waypost.yaml"), "schema_version: '1'\nname: drift\n")
	command(t, 1, "prepare", "--apply", "--ui", "on", "--dir", dir)
	if _, err := os.Stat(filepath.Join(dir, "ui")); !os.IsNotExist(err) {
		t.Fatal("changed stale project")
	}
}

func TestPrepareReassessesGovernanceAndCI(t *testing.T) {
	dir := t.TempDir()
	frozenFixture(t, dir, "agents_policy: {mode: warn}\nskills: [{id: old, source: repo, kind: crutch, review_after: '2000-01-01'}]\nchecks: [{id: custom, command: 'exit 2', requires_bin: nonexistent-waypost-test-utility}]\n")
	const custom = "name: Specific\njobs: {}\n"
	mustWriteFile(t, filepath.Join(dir, starterWorkflowPath), custom)
	const agents = "Local\n" + agentsBeginMarker + "\n- Keep my release checks\n" + agentsEndMarker + "\n"
	mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), agents)
	for range 2 {
		raw := command(t, 0, "prepare", "--apply", "--ci", "--dir", dir, "--format", "json")
		var plan preparation
		if err := json.Unmarshal(raw, &plan); err != nil || plan.CI != "custom" || !strings.Contains(string(raw), "expired_crutch") || !slices.Contains(plan.Tools, "nonexistent-waypost-test-utility") {
			t.Fatal(err, string(raw))
		}
	}
	got, _ := os.ReadFile(filepath.Join(dir, starterWorkflowPath))
	if string(got) != custom {
		t.Fatal("modified custom CI")
	}
	got, _ = os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	if !strings.Contains(string(got), "Keep my release checks") || strings.Count(string(got), "waypost prepare --apply") != 1 {
		t.Fatal(string(got))
	}
}

func TestPrepareScope(t *testing.T) {
	dir := t.TempDir()
	frozenFixture(t, dir, "")
	mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), preparationPointer)
	p, err := preflightSnapshot(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if preparationTrigger(p, []string{"README.md"}, nil) != "" || preparationTrigger(p, nil, []string{"api", "web", "shared"}) == "" {
		t.Fatal("wrong phase selection")
	}
	mustWriteFile(t, filepath.Join(dir, "package.json"), `{"dependencies":{"phaser":"1"}}`)
	raw := command(t, 0, "prepare", "--dir", dir, "--format", "json")
	if !strings.Contains(string(raw), "frame budget") || !strings.Contains(string(raw), "ui_unwired") {
		t.Fatal(string(raw))
	}
}

func TestPrepareCreativeScopes(t *testing.T) {
	t.Setenv("WAYPOST_UI_SPEC", "not-an-install")
	t.Setenv("WAYPOST_NO_AUTO_DOWNLOAD", "1")
	t.Setenv("WAYPOST_CACHE_DIR", t.TempDir())
	dir := t.TempDir()
	prepare := func(extra ...string) preparation {
		t.Helper()
		var p preparation
		raw := command(t, 0, append([]string{"prepare", "--dir", dir, "--format", "json", "--offline"}, extra...)...)
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err, string(raw))
		}
		return p
	}
	p := prepare("--video", "--episode", "one-lump", "--story")
	if p.UI || !p.Video || p.Episode != "episodes/one-lump.md" || len(p.Tools) > 0 || strings.Contains(strings.Join(p.Steps, " "), "migrations") {
		t.Fatal(p)
	}
	for _, slug := range []string{"../escape", "one/second", "..", "a.md"} {
		command(t, 1, "prepare", "--apply", "--dir", dir, "--episode", slug)
	}
	command(t, 1, "prepare", "--apply", "--offline", "--ui", "on", "--dir", dir)
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("failed setup wrote %v: %v", files, err)
	}
	p = prepare("--apply", "--episode", "one-lump", "--story")
	if !p.Applied || p.Wired || len(p.Warnings) == 0 {
		t.Fatal(p)
	}
	file := filepath.Join(dir, p.Episode)
	body, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(body), "Script or paper edit") {
		t.Fatal(string(body), err)
	}
	if resume := prepare("--apply"); !resume.Video || resume.Episode != p.Episode {
		t.Fatal(resume)
	}
	mustWriteFile(t, file, "# Original script")
	prepare("--apply", "--episode", "one-lump")
	prepare("--apply", "--episode", "second")
	if raw, _ := os.ReadFile(file); string(raw) != "# Original script" {
		t.Fatal("rewrote existing script")
	}
	if resume := prepare("--apply"); !resume.Video || resume.Episode != "" {
		t.Fatal(resume)
	}
	for _, name := range []string{"ui", "design", "episodes/first.md", ".github"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("unexpected %s: %v", name, err)
		}
	}

	dir = t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "asset.mp4"), "")
	mustWriteFile(t, filepath.Join(dir, "scene.blend"), "")
	if p := prepare(); p.Video || p.Story || p.UI {
		t.Fatal(p)
	}
	p = prepare("--story", "--ui", "off", "--apply")
	if !p.Story || p.UI || p.Video {
		t.Fatal(p)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, storyPath)); err != nil || !strings.Contains(string(raw), "Beats") {
		t.Fatal(string(raw), err)
	}
}

func TestPrepareRemotionAndAPI(t *testing.T) {
	for _, tc := range []struct {
		deps, signal string
		video        bool
	}{
		{`"react":"19","react-dom":"19","remotion":"4","@remotion/cli":"4"`, "Remotion", true},
		{`"express":"5","pg":"8"`, "Postgres", false},
	} {
		dir := t.TempDir()
		mustWriteFile(t, filepath.Join(dir, "package.json"), `{"dependencies":{`+tc.deps+`}}`)
		var p preparation
		raw := command(t, 0, "prepare", "--apply", "--offline", "--dir", dir, "--format", "json")
		if err := json.Unmarshal(raw, &p); err != nil || p.Video != tc.video || p.UI || p.Wired || !strings.Contains(string(raw), tc.signal) {
			t.Fatal(err, string(raw))
		}
	}
}

func TestProxyExitAndOfflinePrepare(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shim")
	}
	dir, bin := t.TempDir(), t.TempDir()
	t.Setenv("WAYPOST_UI_SPEC", "")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	shim := filepath.Join(bin, "waypost-ui")
	mustWriteFile(t, shim, `#!/bin/sh
set -e
if test "$1" = --version; then echo 0.3.0; exit; fi
if test "$1" != init || test -f refuse; then echo "unsafe target" >&2; exit 2; fi
mkdir -p ui design
touch ui/contract.v1.yaml design/shape.md
echo called >> calls
`)
	if err := os.Chmod(shim, 0755); err != nil {
		t.Fatal(err)
	}
	var out, diagnostic strings.Builder
	if code := Run([]string{"ui", "static"}, &out, &diagnostic); code != 2 || diagnostic.String() != "unsafe target\n" {
		t.Fatal(code, diagnostic.String())
	}
	mustWriteFile(t, filepath.Join(dir, "refuse"), "")
	diagnostic.Reset()
	args := []string{"prepare", "--offline", "--apply", "--ui", "on", "--dir", dir}
	if code := Run(args, &out, &diagnostic); code != 1 || !strings.Contains(diagnostic.String(), "unsafe target") {
		t.Fatal(code, diagnostic.String())
	}
	if _, err := os.Stat(filepath.Join(dir, ".waypost.yaml")); !os.IsNotExist(err) {
		t.Fatal("partial policy", err)
	}
	if err := os.Remove(filepath.Join(dir, "refuse")); err != nil {
		t.Fatal(err)
	}
	raw := command(t, 0, args...)
	if body, _ := os.ReadFile(filepath.Join(dir, "calls")); string(body) != "called\n" || strings.Contains(string(raw), "contract is missing") {
		t.Fatal(string(body), string(raw))
	}
}

func TestPrepareStaysInTheProject(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	command(t, 1, "prepare", "--apply", "--dir", home)
	root := filepath.Join(home, "adopted")
	child := filepath.Join(root, "src")
	if err := os.MkdirAll(child, 0755); err != nil {
		t.Fatal(err)
	}
	command(t, 0, "prepare", "--apply", "--dir", root)
	command(t, 1, "prepare", "--apply", "--dir", child)
	for _, dir := range []string{home, child} {
		for _, rel := range []string{".waypost.yaml", "AGENTS.md", ".waypost.lock"} {
			if _, err := os.Lstat(filepath.Join(dir, rel)); !os.IsNotExist(err) {
				t.Fatal(dir, rel, err)
			}
		}
	}
	mustGit(t, child, "init", "-b", "main")
	command(t, 0, "prepare", "--apply", "--dir", child)
}

func TestPrepareChecksEditabilityBeforeScaffolding(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shim")
	}
	bin := t.TempDir()
	t.Setenv("WAYPOST_UI_SPEC", "")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	shim := filepath.Join(bin, "waypost-ui")
	mustWriteFile(t, shim, `#!/bin/sh
if [ "$1" = --version ]; then echo 0.3.0; exit; fi
mkdir -p ui design
touch ui/contract.v1.yaml design/shape.md
`)
	if err := os.Chmod(shim, 0755); err != nil {
		t.Fatal(err)
	}
	for _, issue := range []string{"markers", "alias", "manifest", "first-manifest"} {
		dir := t.TempDir()
		switch issue {
		case "alias":
			frozenFixture(t, dir, "checks: &shared []\n")
		case "manifest", "first-manifest":
			if issue == "manifest" {
				frozenFixture(t, dir, "")
			}
			mustWriteFile(t, filepath.Join(dir, "package.json"), "{")
		default:
			mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), agentsBeginMarker)
		}
		command(t, 1, "prepare", "--dir", dir, "--apply", "--offline", "--ui", "on")
		for _, rel := range []string{"ui", "design"} {
			if _, err := os.Stat(filepath.Join(dir, rel)); !os.IsNotExist(err) {
				t.Fatal("created", rel)
			}
		}
		if issue == "markers" || issue == "first-manifest" {
			if _, err := os.Stat(filepath.Join(dir, ".waypost.yaml")); !os.IsNotExist(err) {
				t.Fatal("wrote policy")
			}
		}
	}
	dir := t.TempDir()
	mustGit(t, dir, "init", "-b", "main")
	mustWriteFile(t, filepath.Join(dir, "go.mod"), "module example.org/app\n\ngo 1.26\n")
	command(t, 0, "prepare", "--dir", dir, "--apply", "--offline", "--ci")
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-m", "backend")
	mustGit(t, dir, "checkout", "-b", "feature")
	mustWriteFile(t, filepath.Join(dir, "package.json"), `{"dependencies":{"next":"15"}}`)
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-m", "new interface")
	command(t, 0, "prepare", "--dir", dir, "--apply", "--offline")
	raw, err := os.ReadFile(filepath.Join(dir, starterWorkflowPath))
	if err != nil || !strings.Contains(string(raw), "ui ensure --bundled") || !strings.Contains(string(raw), "setup-go") {
		t.Fatal(err, string(raw))
	}
}

func TestPrepareVideoTextStaysFocused(t *testing.T) {
	dir := t.TempDir()
	preview := string(command(t, 0, "prepare", "--offline", "--dir", dir, "--episode", "rain"))
	if !strings.Contains(preview, "episodes/rain.md") || !strings.Contains(preview, "blank") ||
		strings.Contains(preview, "UI false") || strings.Contains(preview, "GitHub CI missing") {
		t.Fatal(preview)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("preview wrote files: %v, %v", files, err)
	}
}

func TestPrepareRefreshesOnlyExactGeneratedAdvice(t *testing.T) {
	const old = "- In this project only, choose flags from the brief and run `waypost prepare --apply` once before a new build, major phase, first UI or tooling change. Use `--ui on` for a planned interface, `--story` for narrative, `--episode slug` for video and `--ci` for new GitHub CI. Review tools, skills and checks with `waypost doctor`. Skip setup for routine fixes, questions and planning."
	for _, line := range []string{old, old + " Also keep my test target."} {
		dir := t.TempDir()
		frozenFixture(t, dir, "")
		file := filepath.Join(dir, "AGENTS.md")
		content := "Local instructions\n" + agentsBeginMarker + "\n" + line + "\n- Custom choice\n" + agentsEndMarker + "\n"
		mustWriteFile(t, file, content)
		for range 2 {
			command(t, 0, "prepare", "--apply", "--offline", "--dir", dir)
		}
		if line == old {
			content = strings.Replace(content, old, preparationPointer, 1)
		}
		content = strings.Replace(content, agentsEndMarker, councilPointer+"\n"+reviewPointer+"\n"+agentsEndMarker, 1)
		if got, err := os.ReadFile(file); err != nil || string(got) != content {
			t.Fatalf("entry point: %s, %v", got, err)
		}
	}
}

func TestPrepareUpgradesLegacyWorkspaceInstall(t *testing.T) {
	dir := t.TempDir()
	mustGit(t, dir, "init", "-b", "main")
	for rel, raw := range map[string]string{
		"package.json": `{"workspaces":["packages/*"]}`, "package-lock.json": "{}",
		"packages/member/package.json": "{}", "site/package.json": "{}",
	} {
		mustWriteFile(t, filepath.Join(dir, rel), raw)
	}
	args := []string{"prepare", "--apply", "--offline", "--ui", "off", "--ci", "--dir", dir}
	command(t, 0, args...)
	current := readTestFile(t, dir, starterWorkflowPath)
	const install = "      - run: npm install --no-package-lock\n        working-directory: \"site\"\n"
	if !strings.Contains(current, install) {
		t.Fatalf("missing standalone install:\n%s", current)
	}
	old := strings.Replace(strings.Replace(current, install, "", 1), "waypost@v"+version.CLIVersion, "waypost@v0.16.1", 1)
	for _, custom := range []string{"# custom\n", ""} {
		mustWriteFile(t, filepath.Join(dir, starterWorkflowPath), old+custom)
		command(t, 0, args...)
		want := current
		if custom != "" {
			want = old + custom
		}
		if got := readTestFile(t, dir, starterWorkflowPath); got != want {
			t.Fatalf("custom %q: got workflow:\n%s", custom, got)
		}
	}
}
