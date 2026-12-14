package agentgov

import (
	"strings"
	"testing"
)

func TestRemotionPackageSurfaces(t *testing.T) {
	const react = `"react":"19","react-dom":"19"`
	for _, tc := range []struct {
		name, deps, script string
		video, ui          bool
	}{
		{"render script", react + `,"remotion":"4"`, "remotion render", true, false},
		{"runner and environment", react + `,"remotion":"4"`, "tsc && CI=1 npx --yes remotion render src/index.ts out.mp4", true, false},
		{"local binary", react + `,"remotion":"4"`, "node_modules/.bin/remotion still Cover", true, false},
		{"quoted environment and comment", react + `,"remotion":"4"`, "LABEL='a b' remotion render # final", true, false},
		{"studio", react + `,"remotion":"4"`, "pnpm exec remotion studio", true, false},
		{"command line", react + `,"remotion":"4","@remotion/cli":"4"`, "", true, false},
		{"renderer", react + `,"remotion":"4","@remotion/renderer":"4"`, "node render.mjs", true, false},
		{"renderer with a sibling composition", react + `,"@remotion/renderer":"4"`, "", true, false},
		{"three composition", react + `,"remotion":"4","@remotion/cli":"4","three":"1","@remotion/three":"4"`, "", true, false},

		{"library only", react + `,"remotion":"4"`, "", false, true},
		{"player only", react + `,"remotion":"4","@remotion/player":"4"`, "", false, true},
		{"quoted text", react + `,"remotion":"4"`, "echo 'next; remotion render'", false, true},
		{"argument", react + `,"remotion":"4"`, "echo remotion render", false, true},
		{"comment", react + `,"remotion":"4"`, "node x.js # ; remotion render", false, true},
		{"other subcommand", react + `,"remotion":"4"`, "remotion versions", false, true},
		{"similar command", react + `,"remotion":"4"`, "remotion-lint render", false, true},
		{"script without the dependency", react, "remotion render", false, true},

		{"Next app", react + `,"remotion":"4","next":"16"`, "remotion render", true, true},
		{"router app", react + `,"remotion":"4","@remotion/renderer":"4","react-router":"7"`, "", true, true},
		{"player app", react + `,"remotion":"4","@remotion/player":"4","@remotion/renderer":"4"`, "", true, true},
		{"renderer and other game", `"phaser":"3","@remotion/renderer":"4","@remotion/three":"4","three":"1"`, "", true, true},
		{"2D game", `"phaser":"3","remotion":"4","@remotion/cli":"4"`, "", true, true},
		{"3D game", `"three":"1","remotion":"4"`, "remotion render", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			put(t, root, "packages/film/package.json", `{"scripts":{"render":"`+tc.script+`"},"dependencies":{`+tc.deps+`}}`)
			view := worktree(t, root)
			packages, found := PreparationStack(view)
			if found["Remotion"] != tc.video || found["UI"] != tc.ui || (len(packages) > 0) != tc.ui {
				t.Fatalf("video %t, UI %+v", found["Remotion"], packages)
			}
			if found["Three.js"] != strings.Contains(tc.deps, `"three"`) {
				t.Fatalf("Three.js %t", found["Three.js"])
			}
			if CompositionScope(view)("packages/film/src/Film.tsx") != (tc.video && !tc.ui) {
				t.Fatal("composition scope disagrees with package discovery")
			}

			// A composition must not hide a site elsewhere in the workspace.
			put(t, root, "apps/web/package.json", `{"dependencies":{"next":"16"}}`)
			view = worktree(t, root)
			if packages, _ := PreparationStack(view); packages[0].Dir != "apps/web" || CompositionScope(view)("apps/web/src/App.tsx") {
				t.Fatalf("lost workspace UI: %+v", packages)
			}
		})
	}
}

func TestCompositionScopeUsesNearestPackage(t *testing.T) {
	const render = `{"dependencies":{"react":"19","remotion":"4","@remotion/cli":"4"}}`
	const library = `{"dependencies":{"react":"19","remotion":"4"}}`
	for _, tc := range []struct {
		name, rel string
		files     map[string]string
		want      bool
	}{
		{"root renderer", "src/Film.tsx", map[string]string{"package.json": render}, true},
		{"renderer below another package", "packages/film/src/Film.tsx", map[string]string{"package.json": `{"dependencies":{"next":"16"}}`, "packages/film/package.json": render}, true},
		{"no package", "apps/web/App.tsx", map[string]string{"packages/film/package.json": render}, false},
		{"plain package", "apps/web/App.tsx", map[string]string{"package.json": render, "apps/web/package.json": "{}"}, false},
		{"malformed package", "apps/web/App.tsx", map[string]string{"package.json": render, "apps/web/package.json": "{"}, false},
		{"package beyond discovery depth", "a/b/c/d/e/App.tsx", map[string]string{"package.json": render, "a/b/c/d/e/package.json": render}, false},
		{"root page", "src/App.tsx", map[string]string{"package.json": render, "index.html": ""}, false},
		{"contract", "packages/film/src/App.tsx", map[string]string{"packages/film/package.json": render, "packages/film/" + UIContractPath: ""}, false},
		{"library with a renderer", "packages/scenes/Film.tsx", map[string]string{"packages/film/package.json": render, "packages/scenes/package.json": library}, true},
		{"library without a renderer", "packages/scenes/Film.tsx", map[string]string{"packages/scenes/package.json": library}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for rel, body := range tc.files {
				put(t, root, rel, body)
			}
			if got := CompositionScope(worktree(t, root))(tc.rel); got != tc.want {
				t.Fatalf("composition %t", got)
			}
		})
	}
}
