package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/repoview"
)

func entrypointWarnings(t *testing.T, files, links map[string]string) []string {
	t.Helper()
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, ".waypost.yaml"), "schema_version: \"1\"\n")
	for rel, text := range files {
		mustWriteFile(t, filepath.Join(dir, rel), text)
	}
	for rel, target := range links {
		if err := os.Symlink(target, filepath.Join(dir, rel)); err != nil {
			t.Skip("symlinks unavailable:", err)
		}
	}
	view, err := repoview.Working(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := projectInstructionWarnings(view)
	for rel, text := range files {
		if raw, err := os.ReadFile(filepath.Join(dir, rel)); err != nil || string(raw) != text {
			t.Fatalf("diagnostics changed %s: %q %v", rel, raw, err)
		}
	}
	return got
}

func TestProjectInstructionWarnings(t *testing.T) {
	const ready = "# Local\n\n" + agentsBeginMarker + "\n" + preparationPointer + "\n" + agentsEndMarker + "\n"
	outside := filepath.Join(t.TempDir(), "private.md")
	mustWriteFile(t, outside, "SECRET waypost prepare @AGENTS.md\n")
	const unlinked = "does not load AGENTS.md"
	var manyImports string
	for i := range maxInstructionFiles + 1 {
		manyImports += fmt.Sprintf("@docs/%d.md\n", i)
	}
	for _, tc := range []struct {
		name         string
		files, links map[string]string
		want         []string
	}{
		{name: "optional files absent", files: map[string]string{"AGENTS.md": ready}},
		{name: "missing agents", want: []string{"waypost prepare --apply"}},
		{name: "old managed block", files: map[string]string{"AGENTS.md": agentsBeginMarker + "\n- Custom\n" + agentsEndMarker}, want: []string{"keep existing instructions"}},
		{name: "commented entry", files: map[string]string{"AGENTS.md": "<!-- waypost prepare -->\n"}, want: []string{"AGENTS.md has no"}},
		{name: "custom entry", files: map[string]string{"AGENTS.md": "Before a phase:\n```sh\ngo run ./cmd/waypost prepare\n```\n"}},
		{name: "broken markers", files: map[string]string{"AGENTS.md": agentsBeginMarker + "\n"}, want: []string{"Keep one waypost:begin"}},
		{name: "imports", files: map[string]string{"AGENTS.md": ready, "CLAUDE.md": "# Mine\n@AGENTS.md\n", "GEMINI.md": "Use @./AGENTS.md.\r\n"}},
		{name: "links", files: map[string]string{"AGENTS.md": ready, "CLAUDE.md": "[rules](./AGENTS.md#waypost-contract)\n", "GEMINI.md": "[rules]: AGENTS.md\n"}, want: []string{"CLAUDE.md " + unlinked, "GEMINI.md " + unlinked}},
		{name: "directions", files: map[string]string{"AGENTS.md": ready, "CLAUDE.md": "- Read `AGENTS.md` first.\n", "GEMINI.md": "Follow the instructions in AGENTS.md.\n"}, want: []string{"CLAUDE.md " + unlinked, "GEMINI.md " + unlinked}},
		{name: "claude project subdir", files: map[string]string{"AGENTS.md": ready, ".claude/CLAUDE.md": "# Local\n"}, want: []string{".claude/CLAUDE.md does not load AGENTS.md. Add a line with @../AGENTS.md"}},
		{name: "claude local only", files: map[string]string{"AGENTS.md": ready, "CLAUDE.local.md": "Mine\n"}, want: []string{"CLAUDE.local.md " + unlinked}},
		{name: "claude local import", files: map[string]string{"AGENTS.md": ready, "CLAUDE.md": "Mine\n", "CLAUDE.local.md": "@AGENTS.md\n"}},
		{name: "one claude warning", files: map[string]string{"AGENTS.md": ready, "CLAUDE.md": "Mine\n", ".claude/CLAUDE.md": "@AGENTS.md\n", "CLAUDE.local.md": "Mine\n"}, want: []string{"CLAUDE.md " + unlinked}},
		{name: "gemini string setting", files: map[string]string{"AGENTS.md": ready, "GEMINI.md": "Mine", ".gemini/settings.json": `{"context":{"fileName":"AGENTS.md"}}`}},
		{name: "gemini custom import", files: map[string]string{"AGENTS.md": ready, "GEMINI.md": "Mine", "CONTEXT.md": "@AGENTS.md", ".gemini/settings.json": `{"context":{"fileName":["CONTEXT.md"]}}`}},
		{name: "gemini custom file", files: map[string]string{"AGENTS.md": ready, "GEMINI.md": "@AGENTS.md", ".gemini/settings.json": `{"context":{"fileName":"SECRET.md"}}`}, want: []string{"Gemini context.fileName"}},
		{name: "gemini invalid list", files: map[string]string{"AGENTS.md": ready, "GEMINI.md": "Mine", ".gemini/settings.json": `{"context":{"fileName":["AGENTS.md",1]}}`}, want: []string{"GEMINI.md " + unlinked}},
		{name: "gemini invalid json", files: map[string]string{"AGENTS.md": ready, "GEMINI.md": "Mine", ".gemini/settings.json": `{"context":{"fileName":"AGENTS.md"}`}, want: []string{"GEMINI.md " + unlinked}},
		{name: "gemini unrelated setting", files: map[string]string{"AGENTS.md": ready, "GEMINI.md": "Mine", ".gemini/settings.json": `{"unrelated":"AGENTS.md"}`}, want: []string{"GEMINI.md does not load"}},
		{name: "nested import", files: map[string]string{"AGENTS.md": ready, "CLAUDE.md": "@docs/agents.md\n", "docs/agents.md": "@../CLAUDE.md\n@../AGENTS.md\n"}},
		{name: "import after packages", files: map[string]string{"AGENTS.md": ready, "CLAUDE.md": strings.Repeat("Use @scope/package.\n", 40) + "@AGENTS.md\n"}},
		{name: "import after files", files: map[string]string{"AGENTS.md": ready, "CLAUDE.md": manyImports + "@AGENTS.md\n"}},
		{name: "four hops", files: map[string]string{"AGENTS.md": ready, "CLAUDE.md": "@a.md", "a.md": "@b.md", "b.md": "@c.md", "c.md": "@AGENTS.md"}},
		{name: "five hops", files: map[string]string{"AGENTS.md": ready, "CLAUDE.md": "@a.md", "a.md": "@b.md", "b.md": "@c.md", "c.md": "@d.md", "d.md": "@AGENTS.md"}, want: []string{"CLAUDE.md " + unlinked}},
		{name: "other file types", files: map[string]string{"AGENTS.md": ready, "CLAUDE.md": "@notes.txt\n", "notes.txt": "@AGENTS.md\n"}, want: []string{"CLAUDE.md " + unlinked}},
		{name: "code", files: map[string]string{"AGENTS.md": ready, "CLAUDE.md": "Type `see @AGENTS.md` or `` `@AGENTS.md` ``.\n````md\n```\n@AGENTS.md\n```\n````\n~~~\n@AGENTS.md\n"}, want: []string{"CLAUDE.md " + unlinked}},
		{name: "import after code", files: map[string]string{"AGENTS.md": ready, "CLAUDE.md": "```sh\nmake\n```\nUse `make` and @AGENTS.md\n"}},
		{name: "large file", files: map[string]string{"AGENTS.md": ready, "CLAUDE.md": strings.Repeat("x", maxInstructionBytes) + "\n@AGENTS.md\n"}, want: []string{"CLAUDE.md is not a readable file"}},
		{name: "mirror", files: map[string]string{"AGENTS.md": ready, "CLAUDE.md": strings.ReplaceAll(ready, "\n", "\r\n")}},
		{name: "mirror without entry", files: map[string]string{"AGENTS.md": "Rules\n", "CLAUDE.md": "Rules\n"}, want: []string{"AGENTS.md has no", "CLAUDE.md " + unlinked}},
		{name: "own entry", files: map[string]string{"AGENTS.md": ready, "CLAUDE.md": "Run waypost prepare before a phase.\n"}},
		{name: "project equivalents", files: map[string]string{"AGENTS.md": ready, "CLAUDE.md": "Mine\n", ".claude/CLAUDE.md": "@../AGENTS.md\n", "GEMINI.md": "Mine\n", ".gemini/settings.json": `{"context":{"fileName":["AGENTS.md"]}}`}},
		{name: "symlinks", files: map[string]string{"AGENTS.md": ready}, links: map[string]string{"CLAUDE.md": "AGENTS.md", "GEMINI.md": "./AGENTS.md"}},
		{name: "subdir symlink", files: map[string]string{"AGENTS.md": ready, ".claude/settings.json": "{}"}, links: map[string]string{".claude/CLAUDE.md": "../AGENTS.md"}},
		{name: "broken symlink", files: map[string]string{"AGENTS.md": ready}, links: map[string]string{"CLAUDE.md": "missing/../AGENTS.md"}, want: []string{"CLAUDE.md is not a readable file"}},
		{name: "directory symlink", files: map[string]string{"AGENTS.md": ready, "docs/a.md": "Mine"}, links: map[string]string{"CLAUDE.md": "docs"}, want: []string{"CLAUDE.md is not a readable file"}},
		{name: "linked agents with entry", files: map[string]string{"CLAUDE.md": ready}, links: map[string]string{"AGENTS.md": "CLAUDE.md"}},
		{name: "linked agents without entry", files: map[string]string{"CLAUDE.md": "Rules\n"}, links: map[string]string{"AGENTS.md": "CLAUDE.md"}, want: []string{"AGENTS.md is a symlink"}},
		{name: "unlinked", files: map[string]string{"AGENTS.md": ready, "CLAUDE.md": "Mine\n", "GEMINI.md": "Mine\n"}, want: []string{"CLAUDE.md " + unlinked, "GEMINI.md " + unlinked}},
		{name: "not the root instructions", files: map[string]string{"AGENTS.md": ready, "CLAUDE.md": "Do not read AGENTS.md.\n@web/AGENTS.md\n@/AGENTS.md\n", "GEMINI.md": "<!-- @AGENTS.md -->\n```\n@AGENTS.md\n```\nSee `@AGENTS.md` syntax\n"}, want: []string{"CLAUDE.md " + unlinked, "GEMINI.md " + unlinked}},
		{name: "outside links", links: map[string]string{"AGENTS.md": outside, "CLAUDE.md": outside}, want: []string{"AGENTS.md is a symlink", "CLAUDE.md is not a readable file inside this project"}},
		{name: "outside import", files: map[string]string{"AGENTS.md": ready, "CLAUDE.md": "@linked.md\n@" + outside + "\n@../private.md\n"}, links: map[string]string{"linked.md": outside}, want: []string{"CLAUDE.md " + unlinked}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := entrypointWarnings(t, tc.files, tc.links)
			if len(got) != len(tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			for i, want := range tc.want {
				if !strings.Contains(got[i], want) || strings.Contains(got[i], "SECRET") || strings.Contains(got[i], outside) {
					t.Fatalf("got %q, want %q", got[i], want)
				}
			}
		})
	}

	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "CLAUDE.md"), "Mine\n")
	view, err := repoview.Working(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := projectInstructionWarnings(view); len(got) != 0 {
		t.Fatalf("warned outside a Waypost project: %q", got)
	}
}

func TestProjectInstructionWarningsReadIgnoredFiles(t *testing.T) {
	dir := t.TempDir()
	mustGit(t, dir, "init", "-b", "main")
	mustWriteFile(t, filepath.Join(dir, ".gitignore"), "AGENTS.md\nCLAUDE.md\n")
	mustWriteFile(t, filepath.Join(dir, ".waypost.yaml"), "schema_version: \"1\"\n")
	mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), preparationPointer)
	mustWriteFile(t, filepath.Join(dir, "CLAUDE.md"), "Mine\n")
	view, err := repoview.Working(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := projectInstructionWarnings(view); len(got) != 1 || !strings.Contains(got[0], "CLAUDE.md does not load") {
		t.Fatalf("got %q", got)
	}
}

func TestPlanAgentsPointerSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "shared.md")
	mustWriteFile(t, target, "shared\n")
	if err := os.Symlink(target, filepath.Join(dir, "AGENTS.md")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	_, changes, err := planAgentsPointer(dir, true)
	if err == nil || len(changes) != 0 || !strings.Contains(err.Error(), "AGENTS.md is a symlink") || !strings.Contains(err.Error(), "regular AGENTS.md") {
		t.Fatalf("changes %v, error %v", changes, err)
	}
	if raw, err := os.ReadFile(target); err != nil || string(raw) != "shared\n" {
		t.Fatalf("target changed: %q %v", raw, err)
	}
}

func TestCheckCIRoot(t *testing.T) {
	plain := t.TempDir()
	if err := checkCIRoot(plain); err != nil {
		t.Fatal("folder without Git:", err)
	}
	repo := t.TempDir()
	sub := filepath.Join(repo, "apps", "web")
	for _, dir := range []string{filepath.Join(repo, ".git"), sub, filepath.Join(repo, "nested", ".git")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Linked worktrees and submodules use a .git file.
	mustWriteFile(t, filepath.Join(repo, "worktree", ".git"), "gitdir: elsewhere\n")
	for _, dir := range []string{repo, filepath.Join(repo, "nested"), filepath.Join(repo, "worktree")} {
		if err := checkCIRoot(dir); err != nil {
			t.Fatal(dir, err)
		}
	}
	err := checkCIRoot(sub)
	if err == nil || !strings.Contains(err.Error(), `--dir "apps/web"`) || !strings.Contains(err.Error(), "Omit --ci") {
		t.Fatalf("got %v", err)
	}
	if err := checkCIRoot(filepath.Join(repo, "missing")); err == nil {
		t.Fatal("accepted a missing directory")
	}
}

func TestProjectEntryPointsInCommands(t *testing.T) {
	dir := t.TempDir()
	mustGit(t, dir, "init", "-b", "main")
	sub := filepath.Join(dir, "service")
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"prepare", "--apply"}, {"init"}} {
		command(t, 1, append(args, "--dir", sub, "--ci")...)
		if files, err := os.ReadDir(sub); err != nil || len(files) != 0 {
			t.Fatalf("nested CI wrote files: %v %v", files, err)
		}
	}
	mustWriteFile(t, filepath.Join(dir, "CLAUDE.md"), "# My project\n")
	out := command(t, 0, "prepare", "--dir", dir, "--apply", "--offline")
	if !strings.Contains(string(out), "@AGENTS.md") || strings.Contains(string(out), "AGENTS.md has no") {
		t.Fatalf("expected warning for CLAUDE.md only: %s", out)
	}
	checkDoctor(t, dir, "WARN", "agent_instructions")
	mustWriteFile(t, filepath.Join(dir, "CLAUDE.md"), "@AGENTS.md\n")
	checkDoctor(t, dir, "PASS", "config")
	if err := os.Remove(filepath.Join(dir, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	checkDoctor(t, dir, "WARN", "waypost prepare --apply")
}
