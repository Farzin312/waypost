package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestContextScopesCompositions(t *testing.T) {
	const film = `{"dependencies":{"react":"19","react-dom":"19","remotion":"4","@remotion/renderer":"4"}}`
	for _, tc := range []struct {
		name, change, remove string
		guide                bool
	}{
		{"composition", "packages/film/src/Intro.tsx", "", false},
		{"app", "apps/web/src/App.tsx", "", true},
		{"similar directory", "packages/film-site/App.tsx", "", true},
		{"removed render package", "", "packages/film", false},
		{"removed app", "", "web", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mustGit(t, dir, "init", "-b", "main")
			command(t, 0, "init", "--offline", "--ui", "auto", "--dir", dir)
			mustWriteFile(t, filepath.Join(dir, "packages/film/package.json"), film)
			mustWriteFile(t, filepath.Join(dir, "packages/film/src/Film.tsx"), "export function Film(){}")
			mustWriteFile(t, filepath.Join(dir, "web/App.tsx"), "export function App(){}")
			mustGit(t, dir, "add", ".")
			mustGit(t, dir, "commit", "-m", "init")
			if tc.change != "" {
				mustWriteFile(t, filepath.Join(dir, tc.change), "export function View(){}")
			}
			if tc.remove != "" {
				if err := os.RemoveAll(filepath.Join(dir, tc.remove)); err != nil {
					t.Fatal(err)
				}
			}
			var ctx ContextChanged
			if err := json.Unmarshal(command(t, 0, "context", "--changed", "--dir", dir, "--format", "json"), &ctx); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(ctx.UIGuidance, "without a wired waypost-ui") != tc.guide {
				t.Fatalf("guidance %q for %v", ctx.UIGuidance, ctx.AffectedPaths)
			}
		})
	}
}
