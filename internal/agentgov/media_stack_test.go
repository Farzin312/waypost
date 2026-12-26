package agentgov

import (
	"slices"
	"testing"
	"time"

	"github.com/Farzin312/waypost/internal/config"
)

func TestHyperFramesPackageSurfaces(t *testing.T) {
	const react = `"react":"19","react-dom":"19"`
	for _, tc := range []struct {
		name, deps, script, config string
		video, ui                  bool
	}{
		{"package", `"hyperframes":"1"`, "", "", true, false},
		{"producer package", react + `,"@hyperframes/producer":"1"`, "", "", true, false},
		{"engine package", react + `,"@hyperframes/engine":"1"`, "", "", true, false},
		{"three composition", react + `,"hyperframes":"1","three":"1"`, "", "", true, false},
		{"render script", "", "npx --yes hyperframes@latest render -o out.mp4", "", true, false},
		{"preview script", react, "CI=1 pnpm exec hyperframes preview", "", true, false},
		{"local binary", "", "tsc && node_modules/.bin/hyperframes render # final", "", true, false},
		{"studio script", "", "hyperframes studio", "", true, false},
		{"json config", "", "", "hyperframes.json", true, false},
		{"js config", react, "", "hyperframes.config.js", true, false},
		{"ts config", "", "", "hyperframes.config.ts", true, false},
		{"mjs config", "", "", "hyperframes.config.mjs", true, false},

		{"quoted text", react, "echo 'x; hyperframes render'", "", false, true},
		{"argument", react, "echo hyperframes render", "", false, true},
		{"comment", react, "node x.js # ; hyperframes render", "", false, true},
		{"capture subcommand", react, "npx hyperframes capture http://localhost:3000", "", false, true},
		{"other subcommand", react, "hyperframes lint", "", false, true},
		{"similar command", react, "hyperframes-lint render", "", false, true},

		{"Next app", react + `,"hyperframes":"1","next":"16"`, "", "", true, true},
		{"webpack app", react + `,"hyperframes":"1","webpack":"5"`, "", "", true, true},
		{"player app", react + `,"hyperframes":"1","@hyperframes/player":"1"`, "", "", true, true},
		{"2D game", `"phaser":"3","hyperframes":"1"`, "", "hyperframes.json", true, true},
		{"contract", `"hyperframes":"1"`, "", UIContractPath, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			put(t, root, "packages/film/package.json", `{"scripts":{"render":"`+tc.script+`"},"dependencies":{`+tc.deps+`}}`)
			if tc.config != "" {
				put(t, root, "packages/film/"+tc.config, "{}")
			}
			view := worktree(t, root)
			packages, found := PreparationStack(view)
			if found["HyperFrames"] != tc.video || found["Video/Media"] != tc.video || found["UI"] != tc.ui || found["Remotion"] {
				t.Fatalf("stack %v, UI %+v", found, packages)
			}
			if CompositionScope(view)("packages/film/src/Film.tsx") != (tc.video && !tc.ui) {
				t.Fatal("composition scope disagrees with package discovery")
			}
			put(t, root, "apps/web/package.json", `{"dependencies":{"next":"16"}}`)
			view = worktree(t, root)
			if packages, _ := PreparationStack(view); len(packages) == 0 || packages[0].Dir != "apps/web" || CompositionScope(view)("apps/web/src/App.tsx") {
				t.Fatalf("lost workspace UI: %+v", packages)
			}
		})
	}
}

// HyperFrames sources are HTML, so the root page is the film itself.
func TestHyperFramesRootPage(t *testing.T) {
	const film = `{"dependencies":{"hyperframes":"1"}}`
	for _, tc := range []struct {
		name  string
		files map[string]string
		ui    bool
	}{
		{"package", map[string]string{"package.json": film}, false},
		{"config without a package", map[string]string{"hyperframes.json": "{}"}, false},
		{"config with a plain package", map[string]string{"hyperframes.json": "{}", "package.json": "{}"}, false},
		{"app", map[string]string{"hyperframes.json": "{}", "package.json": `{"dependencies":{"vite":"7"}}`}, true},
		{"contract", map[string]string{"package.json": film, UIContractPath: ""}, true},
		{"film elsewhere", map[string]string{"films/a/package.json": film}, true},
		{"malformed package", map[string]string{"hyperframes.json": "{}", "package.json": "{"}, true},
		{"vendored config", map[string]string{"node_modules/x/hyperframes.json": "{}"}, true},
		{"Remotion", map[string]string{"package.json": `{"dependencies":{"remotion":"4","@remotion/cli":"4"}}`}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			put(t, root, "index.html", "<main/>")
			for rel, body := range tc.files {
				put(t, root, rel, body)
			}
			view := worktree(t, root)
			if packages := UIPackages(view); (len(packages) > 0) != tc.ui {
				t.Fatalf("UI %+v", packages)
			}
			if CompositionScope(view)("index.html") == tc.ui {
				t.Fatal("composition scope disagrees with package discovery")
			}
		})
	}
	// Another renderer doesn't turn a Remotion library in an app into a film.
	root := t.TempDir()
	put(t, root, "packages/scenes/package.json", `{"dependencies":{"react":"19","remotion":"4"}}`)
	put(t, root, "films/a/package.json", film)
	if CompositionScope(worktree(t, root))("packages/scenes/Scene.tsx") {
		t.Fatal("exempted an embedded library")
	}
}

func TestMediaSkillsFollowProjectStack(t *testing.T) {
	media := []string{"ffmpeg-cookbook", "video-sound", "audio-mix"}
	// A product or a house style is not something that a repository shows.
	named := []string{"kling-4-prompting", "happy-wan", "happywan-shots", "seedance-pro", "lyria-loops", "claude-video", "motion-doctrine", "seam-craft", "impeccable"}
	cfg := &config.Config{}
	for _, id := range slices.Concat([]string{"hyperframes-cli", "videographer"}, media, named) {
		cfg.Skills = append(cfg.Skills, config.SkillRef{ID: id, Source: "example"})
	}
	for _, tc := range []struct {
		name, rel, body    string
		media, hyperFrames bool
	}{
		{"app", "package.json", `{"dependencies":{"next":"16"}}`, false, false},
		{"footage alone", "assets/clip.mp4", "", false, false},
		{"notes", "docs/episodes/one.md", "", false, false},
		{"HyperFrames", "package.json", `{"dependencies":{"hyperframes":"1"}}`, true, true},
		{"Remotion", "package.json", `{"dependencies":{"remotion":"4","@remotion/cli":"4"}}`, true, false},
		{"timeline", "edit/cut.otio", "", true, false},
		{"Kdenlive", "cut.kdenlive", "", true, false},
		{"MLT", "cut.mlt", "", true, false},
		{"Final Cut", "cut.FCPXML", "", true, false},
		{"episode page", "episodes/one.md", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			put(t, root, tc.rel, tc.body)
			r, _ := Inspect(worktree(t, root), cfg, nil, time.Now())
			for _, id := range media {
				if has(r, "possible_stack_mismatch", "skill:"+id) == tc.media {
					t.Errorf("%s: media %t", id, tc.media)
				}
			}
			for _, id := range named {
				if has(r, "possible_stack_mismatch", "skill:"+id) {
					t.Errorf("guessed a stack from the name %s", id)
				}
			}
			if has(r, "possible_stack_mismatch", "skill:hyperframes-cli") == tc.hyperFrames || has(r, "possible_stack_mismatch", "skill:videographer") {
				t.Errorf("findings %+v", r.Findings)
			}
		})
	}
}
