package syncer

import (
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/config"
)

func TestSyncFindsUnownedFoldersOfUnparsedLanguages(t *testing.T) {
	dir := t.TempDir()
	syncWrite(t, dir, config.ConfigFileName, "schema_version: '1'\ncomponents: [{id: app, root: app, paths: ['app/**']}]\n")
	for _, rel := range []string{"app/index.ts", "server/src/main/java/com/acme/Main.java", "server/src/main/java/com/acme/util/Text.java", "server/build.gradle.kts",
		"phone/App.kt", "android/app/src/main/java/com/acme/MainActivity.java", "build.gradle.kts"} {
		syncWrite(t, dir, rel, "x\n")
	}
	report, err := Run(dir, Options{Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := subjectsOf(report, "unmapped_dir"); !slices.Equal(got, []string{"phone", "server"}) {
		t.Fatalf("unowned = %q", got)
	}
	if _, err = Run(dir, Options{Offline: true, Apply: true}); err != nil {
		t.Fatal(err)
	}
	text := string(syncRead(t, dir, config.ConfigFileName))
	if !strings.Contains(text, "language: java") || !strings.Contains(text, "language: kotlin") {
		t.Fatalf("components:\n%s", text)
	}
	if report, err = Run(dir, Options{Offline: true}); err != nil || report.Pending() {
		t.Fatalf("still pending: %+v, %v", report.Items, err)
	}
}

// Removing a component that scopes a skill would silently widen or empty it.
func TestSyncKeepsAComponentThatASkillOrAgentUses(t *testing.T) {
	dir := t.TempDir()
	syncWrite(t, dir, config.ConfigFileName, `schema_version: '1'
components:
  - {id: app, root: app, paths: ['app/**']}
  - {id: gone, root: gone, paths: ['gone/**']}
  - {id: watched, root: watched, paths: ['watched/**']}
  - {id: unused, root: unused, paths: ['unused/**']}
skills:
  - {id: guide, source: repo, kind: invariant, components: [gone]}
agents:
  - {id: scout, kind: invariant, purpose: context-isolation, components: [watched]}
`)
	syncWrite(t, dir, "app/index.ts", "")
	report, err := Run(dir, Options{Offline: true, Apply: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range report.Items {
		if item.Kind != "stale_component" {
			continue
		}
		want := map[string]string{"gone": `skill "guide"`, "watched": `agent "scout"`}[item.Subject]
		if item.Applied != (want == "") || !strings.Contains(item.Hint, want) {
			t.Errorf("%+v", item)
		}
	}
	text := string(syncRead(t, dir, config.ConfigFileName))
	if !strings.Contains(text, "id: gone") || !strings.Contains(text, "id: watched") || strings.Contains(text, "id: unused") {
		t.Fatalf("components:\n%s", text)
	}
}

func TestATestInOneComponentDoesNotCreditAnother(t *testing.T) {
	dir, commit := syncRepo(t, "components:\n  - {id: map, root: src/map, paths: ['src/map/**']}\n  - {id: auth, root: src/auth, paths: ['src/auth/**']}\n")
	for range untestedFixCount {
		commit("fix: both", "src/map/view.ts", "src/auth/token.ts", "src/auth/token.test.ts")
	}
	report, err := Run(dir, Options{Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := subjectsOf(report, "untested_fixes"); !slices.Equal(got, []string{"map"}) {
		t.Fatalf("untested = %q, want map", got)
	}
}

func TestGuidanceChurnCoversEveryInstructionFile(t *testing.T) {
	dir, commit := syncRepo(t, "components: [{id: app, root: app, paths: ['**']}]\n")
	commit("feat: start", "app/index.ts") // the policy file arrives with it
	for range guidanceChurnCount {
		commit("docs: reword", "web/GEMINI.md", ".github/copilot-instructions.md", "docs/plan.md")
	}
	report, err := Run(dir, Options{Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := subjectsOf(report, "guidance_churn"); !slices.Equal(got, []string{".github/copilot-instructions.md", "web/GEMINI.md"}) {
		t.Fatalf("churn = %q", got)
	}
}
