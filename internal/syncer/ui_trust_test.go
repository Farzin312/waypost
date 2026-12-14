package syncer

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/lockfile"
)

var uiTrust = []string{agentgov.UIContractPath, "**/" + agentgov.UIContractPath, agentgov.UIBaselinePath, "**/" + agentgov.UIBaselinePath}

func uiSyncFixture(t *testing.T, policy string) string {
	t.Helper()
	dir := t.TempDir()
	syncWrite(t, dir, config.ConfigFileName, "schema_version: '1'\n"+policy)
	syncWrite(t, dir, agentgov.UIContractPath, "schema_version: '1'\n")
	raw, err := lockfile.Marshal(lockfile.Generate(syncConfig(t, dir)))
	if err != nil {
		t.Fatal(err)
	}
	syncWrite(t, dir, lockfile.LockFileName, string(raw))
	return dir
}

func TestSyncAddsUITrustToEditablePolicy(t *testing.T) {
	for name, policy := range map[string]string{
		"absent": "", "null policy": "policy:\n", "tilde policy": "policy: ~ # keep\n", "empty policy": "policy: {}\n",
		"null paths": "policy:\n  trust_paths:\n", "empty paths": "policy: {trust_paths: []}\n",
		"null checks": "checks:\n", "partial paths": "policy: {trust_paths: [custom/**, ui/contract.v1.yaml]}\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := uiSyncFixture(t, policy)
			syncWrite(t, dir, "apps/web/"+agentgov.UIContractPath, "schema_version: '1'\n")
			syncWrite(t, dir, "apps/web/package.json", "{}")
			report, err := Run(dir, Options{Apply: true, UIOnly: true, Offline: true})
			if err != nil || report.Pending() || len(report.Items) != 2 {
				t.Fatalf("UI setup incomplete: %+v, %v", report, err)
			}
			res := syncConfig(t, dir)
			for _, rel := range uiTrust {
				if n := len(slices.DeleteFunc(slices.Clone(res.Effective.Policy.TrustPaths), func(s string) bool { return s != rel })); n != 1 {
					t.Errorf("trust path %q appears %d times", rel, n)
				}
				if n := strings.Count(string(syncRead(t, dir, config.ConfigFileName)), rel); rel == uiTrust[1] && n != 1 {
					t.Errorf("config lists %q %d times", rel, n)
				}
			}
			if strings.Contains(policy, "custom") && !slices.Contains(res.Effective.Policy.TrustPaths, "custom/**") {
				t.Error("existing trust path was lost")
			}
			if strings.Contains(policy, "# keep") && !strings.Contains(string(syncRead(t, dir, config.ConfigFileName)), "# keep") {
				t.Error("policy comment was lost")
			}
			if !lockfile.Verify(dir, res).Valid {
				t.Error("published an invalid lock")
			}
		})
	}
}

func TestSyncLeavesCoveredUIPolicyUntouched(t *testing.T) {
	// The inherited file supplies every trust path, so even an uneditable
	// policy section does not need a change.
	for _, policy := range []string{"", "policy:\n", "policy: &shared {max_context_items: 20}\n"} {
		dir := t.TempDir()
		syncWrite(t, dir, "base.yaml", "schema_version: '1'\npolicy: {trust_paths: ['"+strings.Join(uiTrust, "', '")+"']}\n")
		syncWrite(t, dir, config.ConfigFileName, "schema_version: '1'\nextends: ./base.yaml\n"+policy)
		syncWrite(t, dir, agentgov.UIContractPath, "schema_version: '1'\n")
		report, err := Run(dir, Options{Apply: true, Offline: true})
		raw := string(syncRead(t, dir, config.ConfigFileName))
		if err != nil || report.Pending() || strings.Contains(raw, "trust_paths") || !strings.Contains(raw, policy) || policy == "" && strings.Contains(raw, "policy:") {
			t.Fatalf("rewrote covered policy: %+v, %v\n%s", report, err, raw)
		}
	}
}

func TestSyncUIWiringIsAllOrNothing(t *testing.T) {
	const pin = "pins: [{id: lib, producer: org/app, artifact: lib, consumer: api, version: '1.0.0'}]\ncomponents: [{id: api, root: api}]\n"
	for name, policy := range map[string]string{
		"shared checks": "checks: &shared []\n",
		"shared policy": "policy: &shared {trust_paths: [custom/**]}\n",
		"shared paths":  "policy: {trust_paths: &shared [custom/**]}\n",
		"merged paths":  "policy: {<<: {trust_paths: [custom/**]}}\n",
		"merged policy": "<<: {policy: {trust_paths: [custom/**]}}\n",
		"merged checks": "<<: {checks: [{id: test, command: 'git --version'}]}\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := uiSyncFixture(t, pin+policy)
			syncWrite(t, dir, "api/main.go", "package main\n")
			before := syncRead(t, dir, config.ConfigFileName)
			want := syncConfig(t, dir).Effective
			report, err := Run(dir, Options{Apply: true, UIOnly: true, Offline: true})
			if err != nil || !report.Pending() || len(report.Items) != 1 || report.Items[0].Fixable || report.Items[0].Hint == applyHint ||
				!bytes.Equal(before, syncRead(t, dir, config.ConfigFileName)) {
				t.Fatalf("expected an untouched manual item: %+v, %v", report, err)
			}
			// An independent repair may proceed without publishing half of the UI wiring.
			syncWrite(t, dir, "package.json", `{"dependencies":{"lib":"2.0.0"}}`)
			report, err = Run(dir, Options{Apply: true, Offline: true})
			got := syncConfig(t, dir).Effective
			if err != nil || !report.Pending() || got.Pins[0].Version != "2.0.0" {
				t.Fatalf("independent repair failed: %+v, %v", report, err)
			}
			if !slices.Equal(got.Policy.TrustPaths, want.Policy.TrustPaths) || len(got.Checks) != len(want.Checks) ||
				strings.Count(string(syncRead(t, dir, config.ConfigFileName)), "checks:") != strings.Count(policy, "checks:") {
				t.Fatalf("published partial UI wiring:\n%s", syncRead(t, dir, config.ConfigFileName))
			}
		})
	}
}

func TestPrepareUIRechecksCustomScripts(t *testing.T) {
	dir := uiSyncFixture(t, "")
	syncWrite(t, dir, "package.json", `{"scripts":{"waypost:ui":"exit 1"}}`)
	before := syncRead(t, dir, config.ConfigFileName)
	for _, apply := range []bool{false, true} {
		_, err := Run(dir, Options{Apply: apply, UIOnly: true, Offline: true})
		if err == nil || !strings.Contains(err.Error(), "waypost:ui") || !bytes.Equal(before, syncRead(t, dir, config.ConfigFileName)) {
			t.Fatalf("prepare approved a custom command: %v", err)
		}
	}
}
