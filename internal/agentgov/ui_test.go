package agentgov

import (
	"testing"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/repoview"
)

func TestUIStaticCheckPaths(t *testing.T) {
	view := &repoview.View{}
	checks, needsSetup := UIChecks(view, []Package{{Dir: "apps/web"}}, true)
	if needsSetup || len(checks) != 1 {
		t.Fatalf("UI check not discovered: %+v", checks)
	}
	root := RootUIStaticCheck()
	for _, rel := range []string{UIBaselinePath, UIContractPath, "src/a.scss", "src/a.vue", "src/a.svelte", "a.html", "a.ts", "a.js", "package.json"} {
		if !compmap.MatchAnyGlob(root.Paths, rel) || !compmap.MatchAnyGlob(checks[0].Paths, "apps/web/"+rel) {
			t.Errorf("UI static check does not cover %q", rel)
		}
	}
	if !UIChanged(UIBaselinePath) || !UIChanged("apps/web/"+UIBaselinePath) {
		t.Fatal("UI baseline edits do not trigger UI guidance")
	}
}

func TestUIRendererDiscovery(t *testing.T) {
	for _, tc := range []struct {
		dep string
		ui  bool
	}{
		{"three", true}, {"phaser", true}, {"pixi.js", true}, {"babylonjs", true}, {"@babylonjs/core", true}, {"@react-three/fiber", true}, {"react-native", true},
		{"vite", false}, {"react", false}, {"express", false}, {"canvas", false}, {"typescript", false},
	} {
		root := t.TempDir()
		put(t, root, "apps/client/package.json", `{"dependencies":{"`+tc.dep+`":"1"}}`)
		put(t, root, "node_modules/nested/package.json", `{"dependencies":{"next":"1"}}`)
		put(t, root, "docs/index.html", "<html></html>")
		if got := UIPackages(worktree(t, root)); (len(got) > 0) != tc.ui || len(got) > 0 && got[0].Dir != "apps/client" {
			t.Errorf("%s: %+v", tc.dep, got)
		}
	}
}
