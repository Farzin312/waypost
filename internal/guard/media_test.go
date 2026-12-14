package guard

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/repoview"
)

// mediaViews returns the same files as untracked work and as a commit.
func mediaViews(t *testing.T, files map[string]string) map[string]*repoview.View {
	t.Helper()
	dir := fixture(t, files).Repo
	git := func(args ...string) {
		t.Helper()
		if _, err := gitdiff.Git(dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	git("init")
	untracked, err := repoview.Working(dir)
	if err != nil {
		t.Fatal(err)
	}
	git("add", "--", ".")
	git("-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "-m", "media")
	store := repoview.NewStore(dir)
	t.Cleanup(func() { _ = store.Close() })
	committed, err := store.Commit("HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return map[string]*repoview.View{"untracked": untracked, "commit": committed}
}

func TestBinaryMediaIsSkippedQuietly(t *testing.T) {
	const raw = "\x00\x00\x00\x18ftypcrx \x00\x00\x00\x01\xff\xd8"
	files := map[string]string{
		"stills/IMG_0001.CR3": raw, "stills/IMG_0002.cr3": raw, "stills/IMG_0003.Cr3": raw,
		"stills/large.CR3": raw + strings.Repeat("\x00", maxFileBytes),
		"audio/room.wav":   "RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00",
		"shotlist.txt":     "scene 1",
	}
	for _, ext := range []string{
		"mov", "MKV", "avi", "M4V", "webm", "mxf", "MP3", "m4a", "AIFF", "flac",
		"CR2", "NEF", "arw", "DNG", "RAF", "orf", "RW2", "TIF", "heic", "exr",
	} {
		files["footage/clip."+ext] = raw
	}
	for kind, view := range mediaViews(t, files) {
		t.Run(kind, func(t *testing.T) {
			report := Analyze(view, &config.GuardPolicyConfig{Mode: "enforce"}, nil)
			if len(report.Findings) != 0 || report.FilesScanned != 1 {
				t.Fatalf("%d findings, %d files scanned: %+v", len(report.Findings), report.FilesScanned, report.Findings)
			}
		})
	}
}

func TestMediaExtensionDoesNotHideOtherContent(t *testing.T) {
	const binary = "\x00\x00\x00\x18ftypqt  \x00"
	secret := "ghp_" + strings.Repeat("M1", 18)
	files := map[string]string{
		"notes.MOV":              secret,
		"padded.cr3":             strings.Repeat("text\n", mediaHeaderBytes) + secret,
		"footage.mov/config.yml": secret, // A media suffix on a directory is irrelevant.
		"pointer.wav":            "version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.Repeat("ab", 32) + "\nsize 12\n",
		"utf16.wav":              "\xff\xfek\x00e\x00y\x00",
		"late.mkv":               strings.Repeat("text\n", mediaHeaderBytes) + "\x00",
		"app.ts":                 binary,
		"clip.mts":               binary,
		"package.json":           binary,
		".waypost.yaml":          binary,
		"clip.mov.py":            binary,
		"noextension":            binary,
	}
	want := map[string]string{
		"notes.MOV": HardcodedSecret, "padded.cr3": HardcodedSecret, "footage.mov/config.yml": HardcodedSecret,
		"utf16.wav": ScanSkipped, "late.mkv": ScanSkipped, "app.ts": ScanSkipped, "clip.mts": ScanSkipped,
		"package.json": ScanSkipped, ".waypost.yaml": ScanSkipped, "clip.mov.py": ScanSkipped, "noextension": ScanSkipped,
	}
	for kind, view := range mediaViews(t, files) {
		t.Run(kind, func(t *testing.T) {
			report := Analyze(view, &config.GuardPolicyConfig{Mode: "enforce"}, nil)
			got := make(map[string]string)
			for _, f := range report.Findings {
				got[f.Path] = f.Code
			}
			if !maps.Equal(got, want) || report.Blocking != 3 {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestUnreadableMediaStaysAdvisory(t *testing.T) {
	v := fixture(t, map[string]string{
		"missing.mov": "\x00", "swapped.mov": "\x00", "target.txt": "ok",
		"large.wav": strings.Repeat("x", maxFileBytes+1),
	})
	for _, name := range []string{"missing.mov", "swapped.mov"} {
		if err := os.Remove(filepath.Join(v.Repo, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("target.txt", filepath.Join(v.Repo, "swapped.mov")); err != nil {
		t.Skip(err)
	}
	report := Analyze(v, &config.GuardPolicyConfig{Mode: "enforce"}, nil)
	var got []string
	for _, f := range report.Findings {
		if f.Code == ScanSkipped && f.Advisory {
			got = append(got, f.Path)
		}
	}
	if want := []string{"large.wav", "missing.mov", "swapped.mov"}; !slices.Equal(got, want) {
		t.Fatalf("advisories %v, want %v", got, want)
	}
}
