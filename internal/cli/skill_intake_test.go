package cli

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/lockfile"
	"github.com/Farzin312/waypost/internal/remote"
)

const (
	skillSHA    = "0123456789abcdef0123456789abcdef01234567"
	skillRef    = "github:example/collection/tool/SKILL.md@" + skillSHA
	sampleSkill = "---\nname: contracts\ndescription: Use when reviewing protocol transformations. Skip when writing UI tests.\n---\nReview the interfaces.\n"
)

type skillTransport func(*http.Request) (*http.Response, error)

func (fn skillTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func serveSkill(t *testing.T, files map[string]string) *[]string {
	t.Helper()
	var hits []string
	client := &http.Client{Transport: skillTransport(func(req *http.Request) (*http.Response, error) {
		prefix := "https://raw.githubusercontent.com/example/collection/" + skillSHA + "/tool/"
		name, ok := strings.CutPrefix(req.URL.String(), prefix)
		if !ok {
			t.Fatalf("unexpected URL %s", req.URL)
		}
		hits = append(hits, name)
		data, ok := files[name]
		status := 200
		if !ok {
			status = 404
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(data)), Header: make(http.Header)}, nil
	})}
	t.Cleanup(remote.SetTestHTTPClient(client))
	return &hits
}

func TestSkillVetReadOnly(t *testing.T) {
	root, candidate := t.TempDir(), t.TempDir()
	file := filepath.Join(candidate, "SKILL.md")
	for _, tc := range []struct{ raw, status, code string }{
		{sampleSkill, "PASS", ""},
		{strings.Replace(sampleSkill, "contracts", "react-layout", 1), "WARN", "possible_stack_mismatch"},
		{sampleSkill + strings.Repeat("detail\n", 120), "WARN", "definition_size"},
		{sampleSkill + strings.Repeat("- Never repeat literals.\n", 6), "WARN", "scar_tissue"},
		{sampleSkill + strings.Repeat("detail\n", 160), "FAIL", "definition_size"},
		{strings.Replace(sampleSkill, "Use when", strings.Repeat("é", 321), 1), "FAIL", "description_size"},
		{"---\nbad: [\n---\nBody", "FAIL", "invalid_definition"},
		{sampleSkill + "[missing](references/absent.md)", "FAIL", "absent.md"},
	} {
		mustWriteFile(t, file, tc.raw)
		code := 0
		if tc.status == "FAIL" {
			code = 1
		}
		out := command(t, code, "skills", "vet", candidate, "--offline", "--format", "json", "--dir", root)
		var got intakeReport
		if err := json.Unmarshal(out, &got); err != nil || got.Status != tc.status || !strings.Contains(string(out), tc.code) || got.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(tc.raw))) {
			t.Fatalf("%s: %s %v", tc.code, out, err)
		}
	}
	mustWriteFile(t, file, sampleSkill)
	mustWriteFile(t, filepath.Join(candidate, "scripts/never.sh"), "touch executed\n")
	if out := command(t, 0, "skills", "vet", "--dir", root, file); !strings.Contains(string(out), "scripts_or_hooks") {
		t.Fatalf("got %s", out)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("vet changed repo %v %v", entries, err)
	}
	frozenFixture(t, root, "agents_policy: {mode: warn, max_skill_lines: 4}\n")
	if out := command(t, 1, "skills", "vet", file, "--dir", root); !strings.Contains(string(out), "limit 4") {
		t.Fatal(string(out))
	}
	mustWriteFile(t, filepath.Join(root, ".agents/skills/prior/SKILL.md"), strings.Replace(sampleSkill, "contracts", "prior", 1))
	if out := command(t, 1, "skills", "vet", file, "--dir", root); !strings.Contains(string(out), "trigger_collision") {
		t.Fatalf("got %s", out)
	}
}

func TestSkillFetchRegistrationAndSchemaConformance(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires symlink privilege")
	}
	dir := t.TempDir()
	frozenFixture(t, dir, "# retain this comment\nextends: builtin:base@1.2.0\nagents_policy: {mode: enforce}\n")
	raw := sampleSkill + "[Guide](./references/guide.md#intro)\n[duplicate]: references/guide.md\n[ignore](https://example.com)\n"
	hits := serveSkill(t, map[string]string{"SKILL.md": raw, "references/guide.md": "Guidance.\n"})
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))
	if out := command(t, 0, "skills", "vet", skillRef, "--dir", dir); !strings.Contains(string(out), digest) {
		t.Fatal(string(out))
	}
	if _, err := os.Stat(filepath.Join(dir, ".agents")); !os.IsNotExist(err) {
		t.Fatal("vet created inventory")
	}
	out := command(t, 0, "skills", "fetch", skillRef, "--dir", dir, "--register", "--claude-mirror", "--kind", "crutch", "--review-after", "2099-01-02", "--drop-when", "the framework ships it", "--trigger", "auto", "--format", "json")
	var got intakeReport
	if err := json.Unmarshal(out, &got); err != nil || got.Status != "PASS" || got.Installed != ".agents/skills/contracts" || got.SHA256 != digest {
		t.Fatalf("fetch: %s %v", out, err)
	}
	if !slices.Equal(*hits, []string{"SKILL.md", "references/guide.md", "SKILL.md", "references/guide.md"}) {
		t.Fatalf("requests: %v", *hits)
	}
	for rel, want := range map[string]string{"SKILL.md": raw, "references/guide.md": "Guidance.\n"} {
		name := filepath.Join(dir, got.Installed, rel)
		if b, err := os.ReadFile(name); err != nil || string(b) != want {
			t.Fatalf("installed file %q %s %v", name, b, err)
		}
		if fi, err := os.Stat(name); err != nil || fi.Mode().Perm()&0o111 != 0 {
			t.Fatalf("permissions %v %v", fi, err)
		}
	}
	if target, err := os.Readlink(filepath.Join(dir, ".claude/skills/contracts")); err != nil || target != "../../.agents/skills/contracts" {
		t.Fatalf("mirror %s %v", target, err)
	}
	cfg := effectiveConfig(t, dir)
	if len(cfg.Skills) != 1 {
		t.Fatal(cfg.Skills)
	}
	s := cfg.Skills[0]
	if s.SHA256 != digest || s.Authorized || s.Version != "example/collection@0123456789ab" || s.Source != "repo" || s.Trigger != "auto" || s.ReviewAfter != "2099-01-02" || s.Kind != "crutch" {
		t.Fatalf("%+v", s)
	}
	lf, _, err := lockfile.Read(dir)
	if err != nil || len(lf.Skills) != 1 || lf.Skills[0].SHA256 != digest || lf.Chain[0].Version != "1.2.0" {
		t.Fatalf("lock %+v, %v", lf, err)
	}
	for file, schema := range map[string]string{config.ConfigFileName: "waypost.v1.schema.json", lockfile.LockFileName: "lock.v1.schema.json"} {
		if errs := validateAgainstSchema(loadJSONSchema(t, filepath.Join("..", "..", "schemas", schema)), yamlFileToJSONGeneric(t, filepath.Join(dir, file)), file); len(errs) > 0 {
			t.Fatal(errs)
		}
	}
	command(t, 0, "skills", "--check", "--dir", dir)
	checkDoctor(t, dir, "WARN", "agent_instructions")
	mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), preparationPointer)
	checkDoctor(t, dir, "PASS", "agent_governance")
	mustWriteFile(t, filepath.Join(dir, got.Installed, "SKILL.md"), raw+"change\n")
	if out := command(t, 1, "skills", "--check", "--dir", dir); !strings.Contains(string(out), "skill_digest_mismatch") {
		t.Fatal(string(out))
	}
}

func TestSkillFetchRejectsUnsafeIntake(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{"SKILL.md": sampleSkill}
	hits := serveSkill(t, files)
	for _, ref := range []string{strings.Replace(skillRef, skillSHA, "main", 1), skillRef[:len(skillRef)-1], strings.Replace(skillRef, "tool/", "../", 1), strings.Replace(skillRef, "SKILL.md", "do.sh", 1), "http://localhost/skill.md", dir} {
		command(t, 1, "skills", "fetch", ref, "--force", "--dir", dir)
	}
	command(t, 1, "skills", "vet", skillRef, "--offline", "--dir", dir)
	if len(*hits) > 0 {
		t.Fatalf("requested unpinned or offline input %v", *hits)
	}
	var links string
	for n := 0; n < 8; n++ {
		links += fmt.Sprintf("[doc](references/%d.md)\n", n)
	}
	for _, body := range []string{"[doc](references/%2e%2e/escape.md)", "[doc](references/a.sh)", links, strings.Repeat("a", skillBytes)} {
		files["SKILL.md"] = sampleSkill + body
		command(t, 1, "skills", "fetch", skillRef, "--dir", dir, "--force")
	}
	files["SKILL.md"] = sampleSkill + "[doc](references/large.md)"
	files["references/large.md"] = strings.Repeat("a", skillBytes)
	command(t, 1, "skills", "fetch", skillRef, "--dir", dir, "--force")
	files["SKILL.md"] = sampleSkill + strings.Repeat("x\n", 161)
	command(t, 1, "skills", "fetch", skillRef, "--dir", dir)
	if entries, err := os.ReadDir(dir); err != nil || len(entries) > 0 {
		t.Fatalf("blocked intake wrote %v %v", entries, err)
	}
	out := command(t, 0, "skills", "fetch", skillRef, "--dir", dir, "--id", "aliased", "--force", "--format", "json")
	var got intakeReport
	if err := json.Unmarshal(out, &got); err != nil || !got.Forced || got.Status != "FAIL" || got.ID != "aliased" {
		t.Fatalf("forced intake %s %v", out, err)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".agents/skills/aliased/SKILL.md"))
	if err != nil || !strings.Contains(string(data), "name: aliased") || fmt.Sprintf("%x", sha256.Sum256(data)) != got.SHA256 {
		t.Fatalf("aliased bytes %q %v", data, err)
	}
}

func TestSkillFetchDoesNotGrantAuthorizationOrFollowLinks(t *testing.T) {
	root := t.TempDir()
	serveSkill(t, map[string]string{"SKILL.md": sampleSkill})
	policy := "schema_version: '1'\nproviders: [{id: unsafe, tool: helper, command: 'exit 99', authorized: true}]\n"
	mustWriteFile(t, filepath.Join(root, config.ConfigFileName), policy)
	out := command(t, 1, "skills", "fetch", skillRef, "--register", "--dir", root)
	if !strings.Contains(string(out), "authorization") {
		t.Fatal(string(out))
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 {
		t.Fatalf("published partial skill: %v %v", entries, err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, ".agents")); err != nil {
		t.Fatal(err)
	}
	command(t, 1, "skills", "fetch", skillRef, "--force", "--dir", root)
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("escaped repo: %v %v", entries, err)
	}
}

func TestSkillIntakeEnforcesWordLimit(t *testing.T) {
	dir, candidate := t.TempDir(), t.TempDir()
	frozenFixture(t, dir, "agents_policy: {mode: enforce, max_skill_words: 50}\n")
	raw := sampleSkill + strings.Repeat("word ", 60) + "\n"
	mustWriteFile(t, filepath.Join(candidate, "SKILL.md"), raw)
	serveSkill(t, map[string]string{"SKILL.md": raw})
	installed := filepath.Join(dir, ".agents/skills/contracts/SKILL.md")
	for _, args := range [][]string{{"vet", candidate}, {"fetch", skillRef}} {
		if out := string(command(t, 1, "skills", args[0], args[1], "--dir", dir)); !strings.Contains(out, "FAIL") || !strings.Contains(out, "(limit 50)") {
			t.Fatalf("%s: %s", args[0], out)
		}
		if _, err := os.Stat(installed); !os.IsNotExist(err) {
			t.Fatalf("%s installed a rejected skill: %v", args[0], err)
		}
	}
	command(t, 0, "skills", "fetch", "--force", "--dir", dir, skillRef)
	if _, err := os.Stat(installed); err != nil {
		t.Fatalf("--force did not install: %v", err)
	}
}
