package cli

import (
	"encoding/json"
	"path"
	"strings"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/repoview"
)

// deployWarnings names Vercel projects that build after a push even when none
// of their files changed. Exit code 0 of ignoreCommand skips a build.
func deployWarnings(view *repoview.View) []string {
	var wasteful []string
	for _, rel := range view.Paths() {
		if path.Base(rel) != "vercel.json" || strings.Contains("/"+rel, "/node_modules/") {
			continue
		}
		raw, ok, err := view.Lookup(rel, compmap.MaxStaticDiscoveryBytes)
		var project struct {
			IgnoreCommand string `json:"ignoreCommand"`
			Git           struct {
				DeploymentEnabled any `json:"deploymentEnabled"`
			} `json:"git"`
		}
		if !ok || err != nil || json.Unmarshal(raw, &project) != nil || project.Git.DeploymentEnabled == false {
			continue
		}
		if !comparesFiles(view, path.Dir(rel), project.IgnoreCommand) {
			wasteful = append(wasteful, rel)
		}
	}
	if len(wasteful) == 0 {
		return nil
	}
	return []string{strings.Join(wasteful, ", ") + " builds after every push it accepts, even when no file of the app changed; end ignoreCommand with a git diff between VERCEL_GIT_PREVIOUS_SHA and HEAD over the app's paths"}
}

// comparesFiles also accepts a script that it cannot find, for lack of evidence.
func comparesFiles(view *repoview.View, dir, command string) bool {
	compares := func(text string) bool {
		return strings.Contains(text, "git diff") || strings.Contains(text, "turbo-ignore") || strings.Contains(text, "turbo query") || strings.Contains(text, "nx-ignore")
	}
	// A command that always succeeds never builds.
	if fixed := strings.Trim(strings.TrimSpace(command), ";"); compares(command) || fixed == "exit 0" || fixed == "true" {
		return true
	}
	for _, word := range strings.Fields(command) {
		switch path.Ext(strings.Trim(word, `"';`)) {
		case ".sh", ".js", ".mjs", ".cjs", ".ts", ".py":
			raw, ok, err := view.Lookup(path.Join(dir, strings.Trim(word, `"';`)), compmap.MaxStaticDiscoveryBytes)
			return !ok || err != nil || compares(string(raw)) || strings.Contains(string(raw), "diff")
		}
	}
	return false
}
