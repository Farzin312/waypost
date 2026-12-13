package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/syncer"
)

func TestInitUIWiringDiscovery(t *testing.T) {
	for _, tc := range []struct {
		name, file, body, mode, preset string
		wired                          bool
	}{
		{"greenfield", "", "", "on", "app-ui", true},
		{"html", "index.html", "<!doctype html><canvas></canvas>", "auto", "app-ui", true},
		{"contract", agentgov.UIContractPath, "schema_version: '1'", "auto", "app-ui", true},
		{"server", "package.json", `{"dependencies":{"express":"1","react":"1"}}`, "auto", "base", false},
		{"three", "package.json", `{"dependencies":{"three":"1"}}`, "auto", "app-ui", true},
		{"native", "CMakeLists.txt", "project(game)", "auto", "polyglot-native", true},
		{"engine", "game/Game.uproject", "{}", "on", "polyglot-native", true},
		{"tools", "tools/pyproject.toml", "[project]\nname = 'tooling'", "auto", "polyglot-native", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.file != "" {
				mustWriteFile(t, filepath.Join(dir, tc.file), tc.body)
			}
			if tc.preset == "polyglot-native" {
				mustWriteFile(t, filepath.Join(dir, "web/package.json"), `{"dependencies":{"next":"1"}}`)
			}
			command(t, 0, "init", "--offline", "--ui", tc.mode, "--dir", dir)
			cfg := effectiveConfig(t, dir)
			wired := slices.ContainsFunc(cfg.Checks, func(c config.Check) bool { return c.ID == agentgov.UIStaticCheckID })
			if !strings.HasPrefix(cfg.Extends, "builtin:"+tc.preset+"@") || wired != tc.wired || wired && !slices.Contains(cfg.Policy.TrustPaths, agentgov.UIContractPath) {
				t.Fatalf("preset %s, wired %t, trust %v", cfg.Extends, wired, cfg.Policy.TrustPaths)
			}
		})
	}
}

func TestSyncUIWiring(t *testing.T) {
	for _, tc := range []struct{ name, file, body, workdir string }{
		{"root", agentgov.UIContractPath, "schema_version: '1'", ""},
		{"workspace", "apps/web/" + agentgov.UIContractPath, "schema_version: '1'", "apps/web"},
		{"script", "tools/web/package.json", `{"scripts":{"waypost:ui":"exit 99"}}`, "tools/web"},
		{"unwired", "package.json", `{"dependencies":{"next":"1"}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mustWriteFile(t, filepath.Join(dir, tc.file), tc.body)
			const policy = "schema_version: '1'\npolicy: {trust_paths: [ui/contract.v1.yaml]}\ncomponents: [{id: repo, root: ., paths: ['**']}]\n"
			mustWriteFile(t, filepath.Join(dir, config.ConfigFileName), policy)
			var r syncer.Report
			if err := json.Unmarshal(command(t, 0, "sync", "--apply", "--dir", dir, "--format", "json"), &r); err != nil {
				t.Fatal(err)
			}
			cfg := effectiveConfig(t, dir)
			if tc.name == "unwired" {
				raw, _ := os.ReadFile(filepath.Join(dir, config.ConfigFileName))
				if string(raw) != policy || len(cfg.Checks) != 0 || !slices.ContainsFunc(r.Items, func(i syncer.Item) bool {
					return i.Kind == "ui_unwired" && !i.Actionable() && !i.Fixable && strings.Contains(i.Hint, "waypost-ui init && waypost sync --apply")
				}) {
					t.Fatalf("advisory %+v config %s", r, raw)
				}
			} else if len(cfg.Checks) != 1 || cfg.Checks[0].Workdir != tc.workdir || !slices.ContainsFunc(r.Items, func(i syncer.Item) bool { return i.Kind == "ui_check_missing" && i.Fixable && i.Applied }) {
				t.Fatalf("checks %+v, report %+v", cfg.Checks, r)
			}
			command(t, 0, "sync", "--check", "--dir", dir)
		})
	}
}

func TestContextUIWithoutCheck(t *testing.T) {
	for _, mode := range []string{"off", "auto"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			mustGit(t, dir, "init", "-b", "main")
			command(t, 0, "init", "--offline", "--ui", mode, "--dir", dir)
			mustGit(t, dir, "add", ".")
			mustGit(t, dir, "commit", "-m", "init")
			mustWriteFile(t, filepath.Join(dir, "view.tsx"), "export function View(){}")
			var ctx ContextChanged
			if err := json.Unmarshal(command(t, 0, "context", "--changed", "--dir", dir, "--format", "json"), &ctx); err != nil {
				t.Fatal(err)
			}
			if mode == "off" && ctx.UIGuidance != "" || mode == "auto" && !strings.Contains(ctx.UIGuidance, "without a wired waypost-ui") {
				t.Fatalf("guidance %q", ctx.UIGuidance)
			}
		})
	}
}
