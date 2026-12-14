package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReuseIsLocalScopedAndPassive(t *testing.T) {
	dir := t.TempDir()
	mustGit(t, dir, "init", "-b", "main")
	write := func(name, body string) {
		f := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(f), 0755); err != nil {
			t.Fatal(err)
		}
		mustWriteFile(t, f, body)
	}
	write(".waypost.yaml", `schema_version: "1"
components:
  - id: film
    root: film
    paths: ["film/**"]
    depends_on: [library]
  - id: library
    root: parts
    paths: ["parts/**"]
    description: "Find local scenes with npm run scenes -- --find TOPIC\\nbackup"
    entrypoints: [parts/find.js, parts/absent.js, parts/ignored.js, parts/link.js, "parts/*.png"]
  - id: admin
    root: admin
    entrypoints: [admin/query.js]
    paths: ["admin/**"]
`)
	write(".gitignore", "parts/ignored.js\n")
	write("parts/find.js", "")
	write("parts/ignored.js", "")
	write("admin/query.js", "")
	write("film/open.md", "")
	write("package.json", `{"scripts":{"scenes":"touch should-not-run"}}`)
	_ = os.Symlink("find.js", filepath.Join(dir, "parts/link.js"))
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-m", "base")
	run := func(args ...string) string { return string(command(t, 0, append(args, "--dir", dir)...)) }
	for _, args := range [][]string{{"context", "--changed"}, {"prepare"}} {
		if got := run(append(args, "--format", "json")...); strings.Contains(got, `"reuse"`) {
			t.Fatal(got)
		}
	}
	write("film/open.md", "new cut")
	for _, args := range [][]string{{"context", "--changed"}, {"prepare"}, {"spec", "--component", "film"}} {
		var got struct {
			Reuse []struct {
				Component, Description string
				Entrypoints            []string
			}
		}
		raw := run(append(args, "--format", "json")...)
		if err := json.Unmarshal([]byte(raw), &got); err != nil || len(got.Reuse) != 1 || got.Reuse[0].Component != "library" || strings.Join(got.Reuse[0].Entrypoints, ",") != "parts/find.js" || !strings.Contains(got.Reuse[0].Description, "npm run scenes") {
			t.Fatalf("%v: %v %s", args, err, raw)
		}
		body := run(args...)
		if !strings.Contains(body, "parts/find.js") || !strings.Contains(body, "npm run scenes") || strings.Contains(body, "\nbackup") {
			t.Fatal(body)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "should-not-run")); !os.IsNotExist(err) {
		t.Fatal("ran script")
	}
	if err := os.Remove(filepath.Join(dir, "parts/find.js")); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(run("spec", "--component", "film", "--format", "json"), `"reuse"`) {
		t.Fatal("stale file suggested")
	}
	if !strings.Contains(run("spec", "--component", "film", "--ref", "HEAD", "--format", "json"), `"reuse"`) {
		t.Fatal("commit snapshot missing")
	}
}

func TestReusePrefersOwnersAndLimitsOutput(t *testing.T) {
	dir := t.TempDir()
	policy := `schema_version: "1"
components:
  - id: film
    root: film
    paths: ["film/**"]
    description: "` + strings.Repeat("🎥", 100) + `"
    entrypoints: [film/intro, film/intro, film/end, film/coda]
    depends_on: [library, other]
  - id: library
    root: library
    entrypoints: [film/intro, library/catalog]
    paths: ["library/**"]
  - id: other
    root: other
    entrypoints: [other/main]
    paths: ["other/**"]
`
	mustWriteFile(t, filepath.Join(dir, ".waypost.yaml"), policy)
	for _, path := range []string{"film/intro", "film/end", "film/coda", "library/catalog", "other/main"} {
		mustWriteFile(t, filepath.Join(dir, path), "")
	}
	var report struct {
		Reuse []struct {
			Component, Description string
			Entrypoints            []string
		}
	}
	raw := command(t, 0, "spec", "--dir", dir, "--component", "film", "--format", "json")
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Reuse) != 2 {
		t.Fatal(report)
	}
	owner, dep := report.Reuse[0], report.Reuse[1]
	if owner.Component != "film" || len(owner.Description) > 180 || strings.Contains(owner.Description, "�") || !strings.HasSuffix(owner.Description, "...") || strings.Join(owner.Entrypoints, ",") != "film/intro,film/end" || dep.Component != "library" || strings.Join(dep.Entrypoints, ",") != "library/catalog" {
		t.Fatal(report)
	}
}

func TestReuseInferredDependencyAndMarkdown(t *testing.T) {
	dir := t.TempDir()
	mustGit(t, dir, "init", "-b", "main")
	for name, body := range map[string]string{
		"app/package.json":    `{"name":"app","dependencies":{"shared":"workspace:*"}}`,
		"shared/package.json": `{"name":"shared","main":"./index.js"}`,
		"shared/index.js":     "export const value = 1",
		"app/main.js":         "",
	} {
		mustWriteFile(t, filepath.Join(dir, name), body)
	}
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-m", "base")
	if got := string(command(t, 0, "prepare", "--dir", dir)); !strings.Contains(got, "spec --component") {
		t.Errorf("no pre-edit lookup: %s", got)
	}
	mustWriteFile(t, filepath.Join(dir, "app/main.js"), "import 'shared'")
	for _, args := range [][]string{{"context", "--changed"}, {"prepare"}, {"spec", "--component", "app"}} {
		if got := string(command(t, 0, append(args, "--dir", dir)...)); !strings.Contains(got, "shared/index.js") {
			t.Errorf("missing inferred entry: %s", got)
		}
	}
	mustWriteFile(t, filepath.Join(dir, ".waypost.yaml"), `schema_version: "1"
components:
  - {id: app, root: app}
  - id: shared
    root: shared
    description: "[click](https://example.invalid) *italics*"
    entrypoints: [shared/index.js]
`)
	got := string(command(t, 0, "spec", "--component", "app", "--dir", dir, "--format", "markdown"))
	if !strings.Contains(got, `"\[click\](https://example.invalid) \*italics\*"`) {
		t.Errorf("active Markdown or missing dependency: %s", got)
	}
	mustWriteFile(t, filepath.Join(dir, "shared/index.js"), "export const value = 2")
	if got := string(command(t, 0, "context", "--changed", "--dir", dir, "--format", "json")); strings.Contains(got, `"reuse"`) {
		t.Error("suggested a changed source", got)
	}
}
