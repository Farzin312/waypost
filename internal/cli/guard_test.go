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
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/guard"
	"github.com/Farzin312/waypost/internal/uiprovision"
)

func TestInitMonorepoUIAndDatabaseTrust(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX test shim")
	}
	dir, bin := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	shim := filepath.Join(bin, "waypost-ui")
	mustWriteFile(t, shim, `#!/bin/sh
set -eu
if [ "$1" = --version ]; then echo 0.1.0; exit; fi
[ "$1" = init ] && [ "$2" = --dir ] && [ "$3" = "$PWD" ]
mkdir -p "$3/ui"
printf 'schema_version: "1"\n' > "$3/ui/contract.v1.yaml"
`)
	if err := os.Chmod(shim, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "init", "-b", "main")
	mustWriteFile(t, filepath.Join(dir, "package.json"), `{"workspaces":["apps/*"]}`)
	mustWriteFile(t, filepath.Join(dir, "apps/web/package.json"), `{"dependencies":{"next":"15"}}`)
	mustWriteFile(t, filepath.Join(dir, "apps/api/migrations/0001.sql"), "CREATE TABLE items (id int);\n")
	command(t, 0, "init", "--dir", dir, "--ci")
	cfg := effectiveConfig(t, dir)
	if cfg.Extends != "builtin:app-ui@1.7.0" || cfg.GuardPolicy.Mode != "enforce" {
		t.Fatalf("unexpected starter policy: %+v", cfg)
	}
	for _, trust := range []string{"ui/contract.v1.yaml", "**/ui/contract.v1.yaml", ".waypost-ui.baseline.json", "**/.waypost-ui.baseline.json", "apps/api/migrations/**"} {
		if !slices.Contains(cfg.Policy.TrustPaths, trust) {
			t.Errorf("missing trust path %s", trust)
		}
	}
	for _, source := range []string{"ui/view.tsx", "apps/web/components/ui/button.tsx"} {
		if compmap.MatchAnyGlob(cfg.Policy.TrustPaths, source) {
			t.Errorf("ordinary UI source escalates trust: %s", source)
		}
	}
	idx := slices.IndexFunc(cfg.Checks, func(c config.Check) bool { return c.ID == agentgov.UIStaticCheckID })
	if idx < 0 || cfg.Checks[idx].RequiresBin != "waypost-ui" || cfg.Checks[idx].Report != config.UIStaticReportPath ||
		!slices.Equal(cfg.Checks[idx].Paths, agentgov.RootUIStaticCheck().Paths) {
		t.Fatalf("wrong UI check: %+v", cfg.Checks)
	}
	if _, err := os.Stat(filepath.Join(dir, agentgov.UIContractPath)); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, starterWorkflowPath))
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(raw)
	install, verify := strings.Index(workflow, "ui ensure --bundled"), strings.Index(workflow, "verify --mode ci --frozen --offline")
	if install < 0 || verify < install || strings.Contains(workflow, "waypost-ui.git") || !strings.Contains(workflow, "PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD") || !strings.Contains(workflow, `= "`+uiprovision.PinnedVersion+`"`) || !strings.Contains(workflow, "$GITHUB_PATH") {
		t.Fatalf("workflow is missing isolated UI provisioning:\n%s", raw)
	}
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-m", "initialize")
	mustWriteFile(t, filepath.Join(dir, "apps/web/src/view.tsx"), "export default function View() { return <div /> }\n")
	var ctx ContextChanged
	if err := json.Unmarshal(command(t, 0, "context", "--dir", dir, "--changed", "--format", "json"), &ctx); err != nil {
		t.Fatal(err)
	}
	if ctx.UIGuidance != uiGuidance || !slices.Contains(ctx.SelectedChecks, agentgov.UIStaticCheckID) ||
		!strings.Contains(string(command(t, 0, "context", "--dir", dir, "--changed")), uiGuidance) {
		t.Fatalf("missing UI context guidance: %+v", ctx)
	}
	mustWriteFile(t, filepath.Join(dir, "apps/web/src/view.tsx"), "export default function View() { return <img src={hero} alt=\"\" /> }\n")
	if err := json.Unmarshal(command(t, 0, "context", "--dir", dir, "--changed", "--format", "json"), &ctx); err != nil || ctx.UIGuidance != uiGuidance+pictureGuidance {
		t.Fatalf("missing picture guidance: %q %v", ctx.UIGuidance, err)
	}
	var binResult struct{ Path, Source string }
	if err := json.Unmarshal(command(t, 0, "ui", "ensure", "--offline", "--format", "json"), &binResult); err != nil || binResult.Path != shim || binResult.Source != "path" {
		t.Fatalf("ui ensure: %+v, %v", binResult, err)
	}
}

func TestInitAddsDetectedDeployTrustPaths(t *testing.T) {
	dir := t.TempDir()
	mustGit(t, dir, "init", "-b", "main")
	want := []string{".env.example", ".env.staging.example", "Dockerfile", "apps/[web]/vercel.json",
		"infra/docker-compose.dev.yml", "infra/docker-compose.yml", "service/fly.toml", "wrangler.toml"}
	other := []string{".env", ".env.template", "Dockerfile.dev", "docker-compose.md", "apps/web/vercel.json.bak"}
	for _, rel := range append(slices.Clone(want), other...) {
		mustWriteFile(t, filepath.Join(dir, rel), "")
	}
	command(t, 0, "init", "--dir", dir, "--ui", "off")
	trust := effectiveConfig(t, dir).Policy.TrustPaths
	for _, rel := range want {
		if !compmap.MatchAnyGlob(trust, rel) {
			t.Errorf("missing deploy trust path %q in %v", rel, trust)
		}
	}
	for _, rel := range append(other, "apps/w/vercel.json") {
		if compmap.MatchAnyGlob(trust, rel) {
			t.Errorf("unexpected deploy trust path %q in %v", rel, trust)
		}
	}
}

func TestInitAndGuardCheckKeepInvalidUTF8Advisory(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "invalid.py"), "\xff")
	for _, args := range [][]string{
		{"init", "--dir", dir, "--ui", "off"},
		{"guard", "--dir", dir, "--check"},
	} {
		if out := string(command(t, 0, args...)); !strings.Contains(out, "WARN [guard_scan_skipped] invalid.py") {
			t.Fatalf("missing advisory from %s: %s", args[0], out)
		}
	}
}

func TestGuardCLISeedsShrinksAndRejectsExpansion(t *testing.T) {
	dir := t.TempDir()
	mustGit(t, dir, "init", "-b", "main")
	app := filepath.Join(dir, "app.js")
	mustWriteFile(t, app, "eval(input);\neval(input);\n")
	command(t, 0, "init", "--offline", "--dir", dir)
	if cfg := effectiveConfig(t, dir); cfg.GuardPolicy.Mode != "ratchet" {
		t.Fatalf("auto mode: %+v", cfg.GuardPolicy)
	}
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-m", "seed")
	var result guard.Report
	if err := json.Unmarshal(command(t, 0, "guard", "--dir", dir, "--ref", "HEAD", "--check", "--format", "json"), &result); err != nil || result.Grandfathered != 2 {
		t.Fatalf("guard on commit: %+v, %v", result, err)
	}
	mustWriteFile(t, app, "eval(input);\n")
	out := command(t, 0, "sync", "--dir", dir, "--check", "--format", "json")
	if !strings.Contains(string(out), "guard_baseline_shrink") {
		t.Fatalf("missing guard shrink advisory: %s", out)
	}
	command(t, 0, "guard", "baseline", "--dir", dir, "--write")
	mustWriteFile(t, app, "eval(input);\neval(input);\n")
	command(t, 1, "guard", "--dir", dir, "--check")
	command(t, 1, "guard", "baseline", "--dir", dir, "--write")
	mustWriteFile(t, app, "const value = 1;\n")
	out = command(t, 0, "sync", "--dir", dir, "--check", "--format", "json")
	if !strings.Contains(string(out), "guard_baseline_graduate") {
		t.Fatalf("missing guard graduation advisory: %s", out)
	}
}
