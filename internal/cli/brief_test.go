package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/repoview"
)

const remotionPackage = `{"scripts":{"render":"remotion render"},"dependencies":{"react":"19","react-dom":"19","remotion":"4"}}`

func TestVideoPagesNeedARequest(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		files                        map[string]string
		detected, video, story, want bool
		slug, episode, created       string
	}{
		{name: "detected renderer", detected: true, want: true},
		{name: "configuration alone", files: map[string]string{"remotion.config.ts": ""}, want: true},
		{name: "requested video", video: true, want: true, episode: "episodes/first.md", created: "episodes/first.md"},
		{name: "requested in a renderer", detected: true, video: true, want: true, episode: "episodes/first.md", created: "episodes/first.md"},
		{name: "requested episode", detected: true, slug: "tide", want: true, episode: "episodes/tide.md", created: "episodes/tide.md"},
		{name: "existing page", files: map[string]string{"episodes/a.md": "# Mine"}, detected: true, want: true, episode: "episodes/a.md"},
		{name: "existing page and request", files: map[string]string{"episodes/a.md": "# Mine"}, video: true, want: true, episode: "episodes/a.md"},
		{name: "marked page", files: map[string]string{"episodes/a.md": "<!-- waypost:episode -->"}, want: true, episode: "episodes/a.md"},
		{name: "unrelated notes", files: map[string]string{"episodes/a.md": "# Podcast", "clip.mp4": ""}},
		{name: "story", story: true, created: storyPath},
		{name: "story in a renderer", detected: true, story: true, want: true, created: storyPath},
		{name: "story and video", video: true, story: true, want: true, episode: "episodes/first.md", created: "episodes/first.md"},
		{name: "story in a series", files: map[string]string{"episodes/a.md": "# A", "episodes/b.md": "# B"}, detected: true, story: true, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for rel, body := range tc.files {
				mustWriteFile(t, filepath.Join(dir, rel), body)
			}
			view, err := repoview.Working(dir)
			if err != nil {
				t.Fatal(err)
			}
			plan := preparation{Video: tc.detected, Story: tc.story}
			if err := plan.selectVideo(view, tc.video, tc.slug); err != nil {
				t.Fatal(err)
			}
			if plan.Video != tc.want || plan.Episode != tc.episode {
				t.Fatalf("video %t, episode %q", plan.Video, plan.Episode)
			}
			files, err := plan.briefs(dir)
			if err != nil {
				t.Fatal(err)
			}
			created := ""
			for _, file := range files {
				created += file.Path
			}
			if created != tc.created {
				t.Fatalf("created %q, want %q", created, tc.created)
			}
		})
	}
}

func TestPrepareDetectedHyperFrames(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "package.json"), `{"scripts":{"render":"npx hyperframes render"}}`)
	mustWriteFile(t, filepath.Join(dir, "index.html"), "<main/>")
	raw := command(t, 0, "prepare", "--apply", "--offline", "--dir", dir, "--format", "json")
	var p preparation
	if err := json.Unmarshal(raw, &p); err != nil || !p.Video || p.UI || p.Episode != "" ||
		strings.Count(string(raw), "HyperFrames version") != 1 || strings.Contains(string(raw), "Remotion") {
		t.Fatal(err, string(raw))
	}
	// A timeline earns skill compatibility, while preparation keeps its own signals.
	dir = t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "cut.otio"), "{}")
	if raw := command(t, 0, "prepare", "--offline", "--dir", dir, "--format", "json"); !strings.Contains(string(raw), `"video": false`) {
		t.Fatal(string(raw))
	}
}

func TestPrepareDetectedRemotionAddsNoEpisode(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "package.json"), remotionPackage)
	for range 2 {
		raw := command(t, 0, "prepare", "--apply", "--offline", "--dir", dir, "--format", "json")
		var p preparation
		if err := json.Unmarshal(raw, &p); err != nil || !p.Video || p.UI || p.Episode != "" || !strings.Contains(string(raw), "installed Remotion version") {
			t.Fatal(err, string(raw))
		}
		if _, err := os.Stat(filepath.Join(dir, "episodes")); !os.IsNotExist(err) {
			t.Fatalf("setup added an unrequested episode: %v", err)
		}
	}
	command(t, 0, "prepare", "--apply", "--offline", "--video", "--dir", dir)
	if _, err := os.Stat(filepath.Join(dir, "episodes/first.md")); err != nil {
		t.Fatal("requested video has no page:", err)
	}
}
