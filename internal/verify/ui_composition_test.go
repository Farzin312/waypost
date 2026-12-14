package verify

import "testing"

const (
	filmManifest  = `{"dependencies":{"react":"19","react-dom":"19","remotion":"4","@remotion/renderer":"4"}}`
	filmConfig    = `{"dependencies":{"react":"19","react-dom":"19","remotion":"4"}}`
	filmComponent = "export const Film = () => <main/>"
)

// A render package exempts only the files it owns, in the head and in the base.
func TestVerifyUnwiredUIScopesCompositions(t *testing.T) {
	film := map[string]string{"packages/film/package.json": filmManifest, "packages/film/src/Film.tsx": filmComponent, "packages/film/src/film.css": "main{}"}
	for _, tc := range []struct {
		name         string
		base, change map[string]string
		missing      string
	}{
		{"new render package", nil, film, ""},
		{"new render package found by its config", nil, map[string]string{
			"packages/film/package.json": filmConfig, "packages/film/remotion.config.ts": "", "packages/film/src/Film.tsx": filmComponent}, ""},
		{"composition library beside its renderer", map[string]string{"packages/render/package.json": `{"dependencies":{"@remotion/renderer":"4"}}`},
			map[string]string{"packages/scenes/package.json": `{"dependencies":{"react":"19","remotion":"4"}}`, "packages/scenes/src/Film.tsx": filmComponent}, ""},
		{"another composition", film, map[string]string{"packages/film/src/Intro.tsx": filmComponent}, ""},
		{"composition at the root", map[string]string{"package.json": filmManifest, "src/Film.tsx": filmComponent}, map[string]string{"src/Intro.tsx": filmComponent}, ""},

		{"app without a manifest", map[string]string{"packages/film/package.json": filmManifest}, map[string]string{"apps/web/src/App.tsx": filmComponent}, "apps/web/src/App.tsx"},
		{"app beside base compositions", film, map[string]string{"apps/web/src/App.tsx": filmComponent}, "apps/web/src/App.tsx"},
		{"app beside a base config", map[string]string{"packages/film/package.json": filmConfig, "packages/film/remotion.config.ts": "", "packages/film/src/Film.tsx": filmComponent},
			map[string]string{"apps/web/src/App.tsx": filmComponent}, "apps/web/src/App.tsx"},
		{"app and compositions together", nil, map[string]string{
			"packages/film/package.json": filmManifest, "packages/film/src/Film.tsx": filmComponent, "web/src/App.tsx": filmComponent}, "web/src/App.tsx"},
		{"package nested in a root renderer", map[string]string{"package.json": filmManifest, "src/Film.tsx": filmComponent},
			map[string]string{"apps/web/package.json": `{"dependencies":{"react":"19"}}`, "apps/web/src/App.tsx": filmComponent}, "apps/web/src/App.tsx"},
		{"similar directory name", film, map[string]string{"packages/film-site/App.tsx": filmComponent}, "packages/film-site/App.tsx"},
		{"render package becomes an app", film, map[string]string{"packages/film/package.json": `{"dependencies":{"next":"16","remotion":"4","@remotion/renderer":"4"}}`}, "packages/film/package.json"},

		{"existing app beside compositions", map[string]string{"packages/film/package.json": filmManifest, "apps/web/src/App.tsx": filmComponent},
			map[string]string{"apps/web/src/Settings.tsx": filmComponent}, ""},
		{"existing page in a render package", map[string]string{"package.json": filmManifest, "web/index.html": "<main/>"},
			map[string]string{"apps/web/package.json": `{"dependencies":{"next":"16"}}`}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := uiFixture(t, "", tc.base)
			gitBoundaryFixture(t, dir, "checkout", "-b", "candidate")
			for rel, body := range tc.change {
				writeBoundaryFixture(t, dir, rel, body)
			}
			assertUIWiring(t, dir, Options{Offline: true}, tc.missing)
			gitBoundaryFixture(t, dir, "add", "-A")
			gitBoundaryFixture(t, dir, "commit", "-m", "change")
			assertUIWiring(t, dir, Options{Mode: "ci", Frozen: true, Base: "main"}, tc.missing)
		})
	}
}

// The base tree still supplies composition scope if its policy can't be loaded.
func TestVerifyUnwiredUIScopesCompositionsWithoutBasePolicy(t *testing.T) {
	dir := uiFixture(t, "", map[string]string{"packages/film/package.json": filmManifest, "packages/film/src/Film.tsx": filmComponent})
	writeBoundaryFixture(t, dir, ".waypost.lock", "{broken")
	gitBoundaryFixture(t, dir, "commit", "-am", "broken lock")
	gitBoundaryFixture(t, dir, "checkout", "-b", "candidate")
	writeBoundaryLock(t, dir)
	writeBoundaryFixture(t, dir, "apps/web/src/App.tsx", filmComponent)
	assertUIWiring(t, dir, Options{}, "apps/web/src/App.tsx")
}
