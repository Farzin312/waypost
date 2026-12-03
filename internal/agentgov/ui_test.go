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
