package cli

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/lockfile"
	"github.com/Farzin312/waypost/internal/repowrite"
)

const retirePolicy = `# keep this comment
agents_policy: {mode: enforce}
skills:
  # still useful
  - {id: lasting, source: repo, kind: invariant}
  - {id: contracts, source: repo, kind: invariant}
agents:
  - {id: critic, kind: invariant, purpose: context-isolation}
`

func retireFixture(t *testing.T, policy string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires symlink privilege")
	}
	dir := t.TempDir()
	frozenFixture(t, dir, policy)
	for id, desc := range map[string]string{"contracts": "Review protocol transformations.", "lasting": "Inspect database migrations."} {
		mustWriteFile(t, filepath.Join(dir, ".agents/skills", id, "SKILL.md"), "---\nname: "+id+"\ndescription: "+desc+"\n---\nBody. [Guide](references/guide.md)\n")
		mustWriteFile(t, filepath.Join(dir, ".agents/skills", id, "references/guide.md"), "Guide\n")
		retireLink(t, dir, ".claude/skills/"+id, "../../.agents/skills/"+id)
	}
	mustWriteFile(t, filepath.Join(dir, ".agents/agents/critic.md"), "---\nname: critic\ndescription: Audit filesystem.\n---\nBody\n")
	retireLink(t, dir, ".claude/agents/critic.md", "../../.agents/agents/critic.md")
	return dir
}

func retireLink(t *testing.T, dir, rel, target string) {
	t.Helper()
	name := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
}

// snapshot maps every path to its contents or link target.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := make(map[string]string)
	err := filepath.WalkDir(dir, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, name)
		switch {
		case rel == ".git":
			return filepath.SkipDir
		case d.IsDir():
			out[rel] = "dir"
		case d.Type()&os.ModeSymlink != 0:
			out[rel], err = os.Readlink(name)
		default:
			var raw []byte
			raw, err = os.ReadFile(name)
			out[rel] = string(raw)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sameTree(t *testing.T, dir string, before map[string]string) {
	t.Helper()
	after := snapshot(t, dir)
	for rel, want := range before {
		if got, ok := after[rel]; !ok || got != want {
			t.Errorf("changed %s", rel)
		}
	}
	if len(after) != len(before) {
		t.Errorf("paths changed from %d to %d", len(before), len(after))
	}
}

func retire(t *testing.T, exit int, dir string, args ...string) retireReport {
	t.Helper()
	raw := command(t, exit, append([]string{"skills", "retire"}, append(args, "--dir", dir, "--offline", "--format", "json")...)...)
	var r retireReport
	if err := json.Unmarshal(raw, &r); err != nil || r.RemovedPaths == nil || (r.Error != "") != (exit != 0) || (r.Status == "FAIL") != (exit != 0) {
		t.Fatalf("%s %v", raw, err)
	}
	return r
}

func gone(t *testing.T, dir string, paths ...string) {
	t.Helper()
	for _, rel := range paths {
		if _, err := os.Lstat(filepath.Join(dir, rel)); !os.IsNotExist(err) {
			t.Errorf("kept %s: %v", rel, err)
		}
	}
}

func TestRetireSkillPreviewAndApply(t *testing.T) {
	dir := retireFixture(t, retirePolicy)
	before := snapshot(t, dir)
	want := []string{".agents/skills/contracts/SKILL.md", ".agents/skills/contracts/references/guide.md", ".claude/skills/contracts"}
	r := retire(t, 0, dir, "contracts")
	if r.Status != "DRY-RUN" || r.Category != "skill" || r.ID != "contracts" || !slices.Equal(r.RemovedPaths, want) || !r.Unregistered || !r.LockRefreshed || len(r.Warnings) != 0 {
		t.Fatalf("%+v", r)
	}
	if out := string(command(t, 0, "skills", "retire", "--dir", dir, "contracts")); !strings.Contains(out, "DRY-RUN skill contracts") || !strings.Contains(out, "Add --apply") {
		t.Fatal(out)
	}
	sameTree(t, dir, before)

	if r = retire(t, 0, dir, "contracts", "--apply"); r.Status != "RETIRED" || !slices.Equal(r.RemovedPaths, want) || !r.Unregistered || !r.LockRefreshed {
		t.Fatalf("%+v", r)
	}
	gone(t, dir, ".agents/skills/contracts", ".claude/skills/contracts")
	after := snapshot(t, dir)
	for rel, body := range before {
		if !strings.Contains(rel, "contracts") && rel != config.ConfigFileName && rel != lockfile.LockFileName && after[rel] != body {
			t.Errorf("changed %s", rel)
		}
	}
	if raw := after[config.ConfigFileName]; !strings.Contains(raw, "# keep this comment") || !strings.Contains(raw, "# still useful") || strings.Contains(raw, "contracts") {
		t.Fatal(raw)
	}
	lf, digest, err := lockfile.Read(dir)
	if err != nil || len(lf.Skills) != 1 || lf.Skills[0].ID != "lasting" {
		t.Fatalf("lock %+v %v", lf, err)
	}
	resolved, err := config.Load(dir, config.LoadOptions{Mode: "ci", Offline: true})
	if err != nil || !lockfile.VerifyParsed(lf, digest, resolved).Valid {
		t.Fatalf("stale lock %v", err)
	}
	for file, schema := range map[string]string{config.ConfigFileName: "waypost.v1.schema.json", lockfile.LockFileName: "lock.v1.schema.json"} {
		if errs := validateAgainstSchema(loadJSONSchema(t, filepath.Join("..", "..", "schemas", schema)), yamlFileToJSONGeneric(t, filepath.Join(dir, file)), file); len(errs) > 0 {
			t.Fatal(errs)
		}
	}
	command(t, 0, "skills", "--check", "--dir", dir)
	if r = retire(t, 1, dir, "contracts", "--apply"); !strings.Contains(r.Error, "nothing to retire") {
		t.Fatalf("%+v", r)
	}
	// The last entry leaves a valid empty list.
	retire(t, 0, dir, "--apply", "lasting")
	command(t, 0, "skills", "--check", "--dir", dir)
}

func TestRetireAgentAndDanglingRegistration(t *testing.T) {
	dir := retireFixture(t, retirePolicy)
	if r := retire(t, 0, dir, "critic", "--agent", "--apply"); r.Category != "agent" || !r.Unregistered || !slices.Equal(r.RemovedPaths, []string{".agents/agents/critic.md", ".claude/agents/critic.md"}) {
		t.Fatalf("%+v", r)
	}
	gone(t, dir, ".agents/agents/critic.md", ".claude/agents/critic.md")
	command(t, 0, "skills", "--check", "--dir", dir)

	for _, rel := range []string{".agents/skills/contracts", ".claude/skills/contracts"} {
		if err := os.RemoveAll(filepath.Join(dir, rel)); err != nil {
			t.Fatal(err)
		}
	}
	command(t, 1, "skills", "--check", "--dir", dir)
	if r := retire(t, 0, dir, "contracts", "--apply"); len(r.RemovedPaths) != 0 || !r.Unregistered || !r.LockRefreshed {
		t.Fatalf("%+v", r)
	}
	command(t, 0, "skills", "--check", "--dir", dir)
}

func TestRetireWithoutRegistrationKeepsPolicy(t *testing.T) {
	dir := retireFixture(t, "agents_policy: {mode: warn}\n")
	policy := snapshot(t, dir)[config.ConfigFileName]
	// Policy isn't edited, so an unrelated stale lock doesn't matter.
	mustWriteFile(t, filepath.Join(dir, config.ConfigFileName), policy+"# drift\n")
	before := snapshot(t, dir)
	if r := retire(t, 0, dir, "contracts", "--apply"); r.Unregistered || r.LockRefreshed || len(r.RemovedPaths) != 3 {
		t.Fatalf("%+v", r)
	}
	after := snapshot(t, dir)
	if after[config.ConfigFileName] != before[config.ConfigFileName] || after[lockfile.LockFileName] != before[lockfile.LockFileName] {
		t.Fatal("changed policy")
	}
}

func TestRetireRefusalsChangeNothing(t *testing.T) {
	for _, tc := range []struct {
		name, policy, id, want string
		setup                  func(t *testing.T, dir, outside string)
	}{
		{"unknown id", retirePolicy, "absent", "nothing to retire", nil},
		{"stale lock", retirePolicy, "contracts", "repair the existing lock", func(t *testing.T, dir, _ string) {
			mustWriteFile(t, filepath.Join(dir, config.ConfigFileName), "schema_version: '1'\nname: drift\n"+retirePolicy)
		}},
		{"new authorization", retirePolicy, "contracts", "authorization", func(t *testing.T, dir, _ string) {
			mustWriteFile(t, filepath.Join(dir, config.ConfigFileName), "schema_version: '1'\nproviders: [{id: x, tool: sh, command: 'exit 9', authorized: true}]\n"+retirePolicy)
			if err := os.Remove(filepath.Join(dir, lockfile.LockFileName)); err != nil {
				t.Fatal(err)
			}
		}},
		{"anchored entry", strings.Replace(retirePolicy, "- {id: contracts", "- &shared {id: contracts", 1), "contracts", "anchored skill", nil},
		{"inherited entry", "extends: ./parent.yaml\n" + retirePolicy, "parent-skill", "through extends", func(t *testing.T, dir, _ string) {
			mustWriteFile(t, filepath.Join(dir, ".agents/skills/parent-skill/SKILL.md"), "x")
		}},
		{"mirror outside", retirePolicy, "contracts", "leaves the repository", func(t *testing.T, dir, outside string) {
			name := filepath.Join(dir, ".claude/skills/contracts")
			if err := os.Remove(name); err != nil {
				t.Fatal(err)
			}
			rel, err := filepath.Rel(filepath.Dir(name), outside)
			if err != nil {
				t.Fatal(err)
			}
			retireLink(t, dir, ".claude/skills/contracts", rel)
		}},
		{"absolute mirror", "", "elsewhere", "leaves the repository", func(t *testing.T, dir, outside string) {
			retireLink(t, dir, ".claude/skills/elsewhere", outside)
		}},
		{"linked skill", "", "elsewhere", "not a real directory", func(t *testing.T, dir, outside string) {
			retireLink(t, dir, ".agents/skills/elsewhere", outside)
		}},
		{"link inside skill", retirePolicy, "contracts", "not a regular file", func(t *testing.T, dir, outside string) {
			retireLink(t, dir, ".agents/skills/contracts/assets", outside)
		}},
		{"nested checkout", retirePolicy, "contracts", "nested Git checkout", func(t *testing.T, dir, _ string) {
			mustWriteFile(t, filepath.Join(dir, ".agents/skills/contracts/.git/HEAD"), "ref")
		}},
		{"linked skills root", "", "keep", "refusing to follow", func(t *testing.T, dir, outside string) {
			if err := os.RemoveAll(filepath.Join(dir, ".agents/skills")); err != nil {
				t.Fatal(err)
			}
			retireLink(t, dir, ".agents/skills", outside)
		}},
		{"mirror directory alone", "", "copied", "left .claude/skills/copied in place", func(t *testing.T, dir, _ string) {
			mustWriteFile(t, filepath.Join(dir, ".claude/skills/copied/SKILL.md"), "copy")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, outside := "", t.TempDir()
			if strings.Contains(tc.policy, "parent.yaml") {
				if runtime.GOOS == "windows" {
					t.Skip("requires symlink privilege")
				}
				dir = t.TempDir()
				mustWriteFile(t, filepath.Join(dir, "parent.yaml"), "schema_version: '1'\nskills: [{id: parent-skill, source: repo, kind: invariant}]\n")
				frozenFixture(t, dir, tc.policy)
			} else {
				dir = retireFixture(t, tc.policy)
			}
			mustWriteFile(t, filepath.Join(outside, "keep/SKILL.md"), "outside")
			if tc.setup != nil {
				tc.setup(t, dir, outside)
			}
			before, external := snapshot(t, dir), snapshot(t, outside)
			for _, args := range [][]string{{tc.id}, {tc.id, "--apply"}} {
				if r := retire(t, 1, dir, args...); !strings.Contains(r.Error, tc.want) {
					t.Errorf("%v: %q", args, r.Error)
				}
			}
			sameTree(t, dir, before)
			sameTree(t, outside, external)
		})
	}
}

func TestRetireMirrorForms(t *testing.T) {
	dir := retireFixture(t, "")
	replace := func(rel string) string {
		t.Helper()
		name := filepath.Join(dir, rel)
		if err := os.RemoveAll(name); err != nil {
			t.Fatal(err)
		}
		return name
	}
	// A directory copy can hold separate work. It stays with a warning.
	mustWriteFile(t, filepath.Join(replace(".claude/skills/contracts"), "SKILL.md"), "copy")
	r := retire(t, 0, dir, "contracts", "--apply")
	if len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "left .claude/skills/contracts in place") || len(r.RemovedPaths) != 2 {
		t.Fatalf("%+v", r)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, ".claude/skills/contracts/SKILL.md")); err != nil || string(raw) != "copy" {
		t.Fatal(string(raw), err)
	}
	mustWriteFile(t, replace(".claude/agents/critic.md"), "copy")
	if r = retire(t, 0, dir, "critic", "--agent", "--apply"); len(r.RemovedPaths) != 2 || len(r.Warnings) != 0 {
		t.Fatalf("%+v", r)
	}
	gone(t, dir, ".claude/agents/critic.md")

	// A linked root shows the canonical files. Never delete them through it.
	replace(".claude/skills")
	retireLink(t, dir, ".claude/skills", "../.agents/skills")
	if r = retire(t, 0, dir, "lasting", "--apply"); len(r.RemovedPaths) != 2 || len(r.Warnings) != 0 {
		t.Fatalf("%+v", r)
	}
	gone(t, dir, ".agents/skills/lasting")
	if target, err := os.Readlink(filepath.Join(dir, ".claude/skills")); err != nil || target != "../.agents/skills" {
		t.Fatal(target, err)
	}

	// A dangling mirror is enough to retire.
	replace(".claude/skills")
	retireLink(t, dir, ".claude/skills/stray", "../../.agents/skills/stray")
	if r = retire(t, 0, dir, "stray", "--apply"); !slices.Equal(r.RemovedPaths, []string{".claude/skills/stray"}) {
		t.Fatalf("%+v", r)
	}
}

func TestRetireLargeAndIgnoredFiles(t *testing.T) {
	dir := retireFixture(t, retirePolicy)
	mustGit(t, dir, "init", "-b", "main")
	mustWriteFile(t, filepath.Join(dir, ".gitignore"), "*.cache\n")
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-m", "base")
	mustWriteFile(t, filepath.Join(dir, ".agents/skills/contracts/a/b/x.cache"), "")
	r := retire(t, 0, dir, "contracts", "--apply")
	if !slices.Contains(r.RemovedPaths, ".agents/skills/contracts/a/b/x.cache") || len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "does not track 1") {
		t.Fatalf("%+v", r)
	}
	gone(t, dir, ".agents/skills/contracts")

	for n := range repowrite.MaxMutations {
		mustWriteFile(t, filepath.Join(dir, ".agents/skills/lasting/references", strings.Repeat("a", n+1)+".md"), "x")
	}
	before := snapshot(t, dir)
	if r := retire(t, 1, dir, "lasting", "--apply"); !strings.Contains(r.Error, "too large") {
		t.Fatalf("%+v", r)
	}
	sameTree(t, dir, before)
}

func TestRetireArguments(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{{}, {"../escape"}, {"Upper"}, {"one", "two"}, {"one", "--format", "xml"}} {
		command(t, 2, append([]string{"skills", "retire", "--dir", dir}, args...)...)
	}
	command(t, 1, "skills", "retire", "one", "--dir", dir)
	command(t, 0, "skills", "retire", "--help")
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
	// Definitions can be retired before a repository adopts a policy.
	mustWriteFile(t, filepath.Join(dir, ".agents/skills/one/SKILL.md"), sampleSkill)
	if r := retire(t, 0, dir, "--apply", "one"); r.Status != "RETIRED" || r.Unregistered || r.LockRefreshed {
		t.Fatalf("%+v", r)
	}
}
