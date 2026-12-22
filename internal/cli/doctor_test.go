package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/lockfile"
	"github.com/Farzin312/waypost/internal/uiprovision"
)

func frozenFixture(t *testing.T, dir, policy string) {
	t.Helper()
	mustWriteFile(t, filepath.Join(dir, config.ConfigFileName), "schema_version: '1'\n"+policy)
	cfg, err := config.Load(dir, config.LoadOptions{Mode: "ci", Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockfile.Write(dir, lockfile.Generate(cfg)); err != nil {
		t.Fatal(err)
	}
}

func checkDoctor(t *testing.T, dir, status, needle string) {
	t.Helper()
	exit := 0
	if status == "FAIL" {
		exit = 1
	}
	data := command(t, exit, "doctor", "--dir", dir, "--offline", "--format", "json")
	var r doctorReport
	if err := json.Unmarshal(data, &r); err != nil || r.Status != status || !strings.Contains(string(data), needle) {
		t.Fatalf("doctor = %s (%v)", data, err)
	}
}

func TestDoctorPreflight(t *testing.T) {
	dir := t.TempDir()
	checkDoctor(t, dir, "FAIL", "missing .waypost.yaml")
	mustWriteFile(t, filepath.Join(dir, config.ConfigFileName), "schema_version: '1'\n")
	checkDoctor(t, dir, "FAIL", "missing .waypost.lock")
	mustWriteFile(t, filepath.Join(dir, config.LocalConfigFileName), "invalid: [")
	frozenFixture(t, dir, `checks:
 - {id: skip, command: 'touch executed', requires_bin: missing-waypost-optional-bin, required: false}
 - {id: go, command: 'touch executed', requires_bin: go}
`)
	mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), preparationPointer)
	checkDoctor(t, dir, "PASS", "requires_bin")
	if _, err := os.Stat(filepath.Join(dir, "executed")); !os.IsNotExist(err) {
		t.Fatalf("ran repository command: %v", err)
	}
	mustWriteFile(t, filepath.Join(dir, config.ConfigFileName), "schema_version: '1'\nname: changed\n")
	checkDoctor(t, dir, "FAIL", "sha256 mismatch")
	mustWriteFile(t, filepath.Join(dir, lockfile.LockFileName), "lock: [")
	checkDoctor(t, dir, "FAIL", "parse lockfile")
	frozenFixture(t, dir, "checks: [{id: missing, command: 'touch executed', requires_bin: missing-waypost-required-bin}]\n")
	checkDoctor(t, dir, "FAIL", "missing-waypost-required-bin")
	frozenFixture(t, dir, "guard_policy: {mode: ratchet}\n")
	checkDoctor(t, dir, "FAIL", "guard_baseline")
	mustWriteFile(t, filepath.Join(dir, "package.json"), `{"dependencies":{"phaser":"1"}}`)
	frozenFixture(t, dir, "")
	checkDoctor(t, dir, "WARN", "ui_unwired")
	frozenFixture(t, dir, "disable_checks: [ui-static]\n")
	checkDoctor(t, dir, "PASS", "config")
	for _, mode := range []string{"warn", "enforce", "ratchet"} {
		frozenFixture(t, dir, "agents_policy: {mode: "+mode+"}\nskills: [{id: old, source: repo, kind: crutch, review_after: '2001-01-01'}]\n")
		status := "FAIL"
		if mode == "warn" {
			status = "WARN"
		}
		checkDoctor(t, dir, status, "expired_crutch")
	}
}

func TestDoctorUIAndForcedScaffold(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX test shim")
	}
	dir, bin := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("WAYPOST_UI_SPEC", "")
	shim := filepath.Join(bin, "waypost-ui")
	mustWriteFile(t, shim, `#!/bin/sh
case "$1" in
 --version) echo "$TEST_UI_VERSION";;
 init) mkdir -p ui && echo "schema_version: '1'" > ui/contract.v1.yaml;;
 *) exit 3;;
esac
`)
	if err := os.Chmod(shim, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_UI_VERSION", "0.1.0")
	command(t, 0, "init", "--dir", dir, "--ui", "on")
	checkDoctor(t, dir, "WARN", "0.1.0")
	t.Setenv("TEST_UI_VERSION", uiprovision.PinnedVersion)
	checkDoctor(t, dir, "PASS", "ui_contract")
	if got := command(t, 0, "doctor", "--dir", dir); !strings.Contains(string(got), "Waypost doctor PASS") {
		t.Fatal(string(got))
	}
	t.Setenv("TEST_UI_VERSION", "broken")
	checkDoctor(t, dir, "FAIL", "semantic version")
	t.Setenv("TEST_UI_VERSION", uiprovision.PinnedVersion)
	contract := filepath.Join(dir, agentgov.UIContractPath)
	if err := os.Remove(contract); err != nil {
		t.Fatal(err)
	}
	checkDoctor(t, dir, "FAIL", "ui_contract")
	if _, err := os.Stat(contract); !os.IsNotExist(err) {
		t.Fatalf("doctor scaffolded contract: %v", err)
	}
}

func TestDoctorExpiredPolicyAndOptionalUI(t *testing.T) {
	dir := t.TempDir()
	frozenFixture(t, dir, "agents_policy: {mode: enforce}\nskills: [{id: old, source: example, kind: crutch, review_after: '2020-01-01'}]\n")
	checkDoctor(t, dir, "FAIL", "skill:old")
	frozenFixture(t, dir, "agents_policy: {mode: warn}\nrules: [{id: old, summary: Review, kind: crutch, review_after: '2020-01-01'}]\n")
	checkDoctor(t, dir, "WARN", "rule:old")
	frozenFixture(t, dir, "checks: [{id: ui-static, command: 'echo check', required: false}]\n")
	checkDoctor(t, dir, "WARN", "ui_contract")
}

func TestDoctorResolvesToolsFromTheCheckDirectory(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), preparationPointer)
	mustWriteFile(t, filepath.Join(dir, "app/tools/run.sh"), "#!/bin/sh\n")
	const checks = "checks: [{id: tool, command: './tools/run.sh', requires_bin: ./tools/run.sh, workdir: app}]\n"
	frozenFixture(t, dir, checks)
	if runtime.GOOS != "windows" {
		checkDoctor(t, dir, "FAIL", "missing or not executable")
	}
	if err := os.Chmod(filepath.Join(dir, "app/tools/run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	checkDoctor(t, dir, "PASS", "tool uses ./tools/run.sh")
	frozenFixture(t, dir, "checks: [{id: moved, command: 'echo ok', workdir: gone, required: false}]\n")
	checkDoctor(t, dir, "FAIL", "moved")
}

func TestDoctorFlagsBroadSharedPermissions(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), preparationPointer)
	frozenFixture(t, dir, "")
	settings := filepath.Join(dir, agentSettingsPath)
	mustWriteFile(t, settings, `{"permissions":{"allow":["Bash(npm run test)","Bash(npm run test:*)","Bash(node scripts/check.mjs *)","Bash(python3 -m pytest *)","Bash(cat /bin/sh *)","Bash(uv run pytest *)","Bash(sudo ls *)","Bash(npx prettier *)","Bash(uv run python scripts/check.py *)","Bash(pnpm exec tsc *)","Bash(git status *)","Bash(waypost *)","Read(./src/**)"]}}`)
	checkDoctor(t, dir, "PASS", "config")
	for _, rule := range []string{"Bash", "Bash(*)", "Bash(:*)", "Bash(npm *)", "Bash(npx:*)", "Bash(python3 *)", "Bash(/bin/sh *)",
		"Bash(node -e *)", "Bash(python3 -c:*)", "Bash(bash -c *)", "Bash(npm exec *)", "Bash(uv run *)", "Bash(uv run python -c *)", "Bash(npx tsx -e *)", "Bash(pnpm exec node *)", "Bash(poetry run python *)", "Bash(env A=1 node *)", "Bash(sudo *)"} {
		mustWriteFile(t, settings, `{"permissions":{"allow":["Bash(git diff *)","`+rule+`"]}}`)
		checkDoctor(t, dir, "WARN", "allows any code through "+rule)
	}
	mustWriteFile(t, settings, `{"permissions":{"defaultMode":"bypassPermissions"}}`)
	checkDoctor(t, dir, "WARN", "turns off permission prompts")
	mustWriteFile(t, settings, `{"permissions":`)
	checkDoctor(t, dir, "WARN", "agent_permissions")
}

func TestDoctorNamesVercelProjectsThatAlwaysBuild(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), preparationPointer)
	frozenFixture(t, dir, "")
	mustWriteFile(t, filepath.Join(dir, "off/vercel.json"), `{"git":{"deploymentEnabled":false}}`)
	mustWriteFile(t, filepath.Join(dir, "docs/vercel.json"), `{"ignoreCommand":"git diff --quiet HEAD^ HEAD -- ."}`)
	mustWriteFile(t, filepath.Join(dir, "web/ignore.sh"), "git diff --quiet \"$VERCEL_GIT_PREVIOUS_SHA\" HEAD -- .\n")
	mustWriteFile(t, filepath.Join(dir, "web/vercel.json"), `{"ignoreCommand":"bash ignore.sh"}`)
	mustWriteFile(t, filepath.Join(dir, "manual/vercel.json"), `{"ignoreCommand":"exit 0"}`)
	project := filepath.Join(dir, "api/vercel.json")
	mustWriteFile(t, project, `{"ignoreCommand":"npx turbo-ignore"}`)
	var out bytes.Buffer
	if runDoctor([]string{"--dir", dir}, &out, &out); strings.Contains(out.String(), "deploy_builds") {
		t.Fatalf("advice for projects that compare files: %s", out.String())
	}
	for _, raw := range []string{`{}`, `{"ignoreCommand":"if [ \"$VERCEL_ENV\" = \"production\" ]; then exit 1; else exit 0; fi"}`} {
		mustWriteFile(t, project, raw)
		checkDoctor(t, dir, "WARN", "api/vercel.json builds after every push")
	}
}
