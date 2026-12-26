package video

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVoiceFilesStayInTheProject(t *testing.T) {
	outside := t.TempDir()
	mustWriteFile(t, filepath.Join(outside, "secret.ogg"), "x")
	project := filepath.Join(outside, "work", "repo")
	mustWriteFile(t, filepath.Join(project, ".waypost.yaml"), "x")
	mustWriteFile(t, filepath.Join(project, "sound/a.ogg"), "x")
	mustWriteFile(t, filepath.Join(project, "film/cut/Audio/b.ogg"), "x")
	mustWriteFile(t, filepath.Join(project, "film/cut/takes/c.ogg"), "x")
	mustWriteFile(t, filepath.Join(outside, "work/near/d.ogg"), "x")
	for link, target := range map[string]string{"film/cut/linked": outside, "linked-root": outside, "film/cut/e.ogg": filepath.Join(outside, "secret.ogg"), "film/cut/inner": "takes"} {
		if err := os.Symlink(target, filepath.Join(project, link)); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(project, "film/cut")
	for _, tc := range []struct{ file, audioDir, want, problem string }{
		{"b.ogg", "", "film/cut/Audio/b.ogg", ""},
		{"./b.ogg", "./Audio/", "film/cut/Audio/b.ogg", ""},
		{"c.ogg", "takes", "film/cut/takes/c.ogg", ""},
		{"takes/c.ogg", ".", "film/cut/takes/c.ogg", ""},
		{"sound/a.ogg", "", "sound/a.ogg", ""},
		{filepath.Join(outside, "secret.ogg"), "", "", "relative path"},
		{filepath.Join(dir, "takes/c.ogg"), "", "", "relative path"},
		{"../../../../secret.ogg", "", "", "relative path"},
		{"takes/../../../sound/a.ogg", "", "", "relative path"},
		{"secret.ogg", outside, "", "relative path"},
		{"secret.ogg", "../../../..", "", "relative path"},
		{"near/d.ogg", "", "", "not found"},
		{strings.TrimPrefix(filepath.Join(outside, "secret.ogg"), "/"), "", "", "not found"},
		{"linked/secret.ogg", "", "", "unsafe parent"},
		{"secret.ogg", "linked", "", "unsafe parent"},
		{"linked-root/secret.ogg", "", "", "unsafe parent"},
		{"inner/c.ogg", "", "", "unsafe parent"},
		{"e.ogg", "", "", "not a regular file"},
	} {
		got, err := findVoiceFile(tc.file, tc.audioDir, dir, dir)
		if tc.problem != "" {
			if err == nil || !strings.Contains(err.Error(), tc.problem) {
				t.Errorf("%q in %q: %v, %v", tc.file, tc.audioDir, got, err)
			}
		} else if err != nil || got.path() != filepath.Join(project, tc.want) {
			t.Errorf("%q in %q: %v, %v", tc.file, tc.audioDir, got, err)
		}
	}

	// A folder outside any repository has no parents to search.
	if got := repositoryParents(filepath.Join(outside, "work/near")); got != nil {
		t.Errorf("%q", got)
	}
	// The folder is checked again when the recording is opened.
	found, err := findVoiceFile("takes/c.ogg", "", dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "takes"), filepath.Join(dir, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "takes")); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(outside, "c.ogg"), "x")
	if file, err := found.open(); err == nil {
		file.Close()
		t.Error("followed a folder that became a symlink")
	}
}

func TestManifestCannotReachOutside(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "secret.ogg"), "x")
	mustWriteFile(t, filepath.Join(dir, "repo/.git/HEAD"), "x")
	manifest := filepath.Join(dir, "repo/film/m.json")
	for _, entry := range []string{
		fmt.Sprintf(`[{"file":%q,"text":"x","startSec":0}]`, filepath.Join(dir, "secret.ogg")),
		`[{"file":"../../secret.ogg","text":"x","startSec":0}]`,
		`{"clips":[{"path":"a.mp4","audio":{"audioDir":"../..","voiceCues":[{"file":"secret.ogg","text":"x","startSec":0}]}}]}`,
		`{"clips":[{"path":"a.mp4","audioDir":"/","voiceCues":[{"file":"etc/hosts","text":"x","startSec":0}]}]}`,
	} {
		mustWriteFile(t, manifest, entry)
		if lines, err := readVoiceManifest(manifest, filepath.Join(dir, "repo/film/a.mp4")); err == nil || !strings.Contains(err.Error(), "relative path") {
			t.Errorf("%s: %+v, %v", entry, lines, err)
		}
	}
}

// The count is read from the file, and a buffer is sized by it.
func TestTooManyAudioChannels(t *testing.T) {
	for channels, want := range map[int]bool{1: true, maxAudioChannels: true, maxAudioChannels + 1: false, 1 << 30: false} {
		stream := videoStream{Type: "audio", Codec: "pcm_s16le", Channels: channels}
		if err := stream.checkChannels(); (err == nil) != want {
			t.Errorf("%d: %v", channels, err)
		}
		if want {
			continue
		}
		if _, err := checkAudioTransitions("a.mkv", nil, videoProbe{Streams: []videoStream{stream}}, AudioOptions{}); err == nil || !strings.Contains(err.Error(), "channels (limit 64)") {
			t.Errorf("%d: %v", channels, err)
		}
	}
}

func mustWriteFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}
