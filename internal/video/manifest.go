package video

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/repopath"
)

const (
	voiceManifestBytes = 8 << 20
	voiceMaxLines      = 2000
	voicePairing       = 0.05 // seconds between a cue and the line it speaks
)

// voiceLine is one entry of a simple list, a voiceCue or a storyLine.
type voiceLine struct {
	File    string   `json:"file"`
	Text    string   `json:"text"`
	Speaker string   `json:"speaker"`
	Start   *float64 `json:"startSec"`

	recording voiceFile
}

// voiceClip covers cinema-manifest.json (path, audio.voiceCues) and
// media-index.json (video, voiceCues).
type voiceClip struct {
	StoryLines []voiceLine `json:"storyLines"`
	VoiceCues  []voiceLine `json:"voiceCues"`
	AudioDir   string      `json:"audioDir"`
	Audio      struct {
		StoryLines []voiceLine `json:"storyLines"`
		VoiceCues  []voiceLine `json:"voiceCues"`
		AudioDir   string      `json:"audioDir"`
	} `json:"audio"`
}

// readVoiceManifest returns the lines spoken in video, in play order, with each
// recording found.
func readVoiceManifest(manifest, video string) ([]voiceLine, error) {
	file, err := openVideo(manifest)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, voiceManifestBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > voiceManifestBytes {
		return nil, errors.New("larger than 8 MiB")
	}
	var lines []voiceLine
	audioDir := ""
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("[")) {
		err = json.Unmarshal(raw, &lines)
	} else {
		lines, audioDir, err = clipVoiceLines(raw, video)
	}
	if err != nil {
		return nil, err
	}
	if len(lines) == 0 || len(lines) > voiceMaxLines {
		return nil, fmt.Errorf("expected 1 to %d voice lines, got %d", voiceMaxLines, len(lines))
	}
	for i := range lines {
		line := &lines[i]
		if line.File == "" || strings.TrimSpace(line.Text) == "" || line.Start == nil || *line.Start < 0 {
			return nil, fmt.Errorf("voice line %d needs file, text and startSec", i+1)
		}
		if line.Speaker == "" {
			line.Speaker = "narrator"
		}
		if line.recording, err = findVoiceFile(line.File, audioDir, filepath.Dir(manifest), filepath.Dir(video)); err != nil {
			return nil, err
		}
	}
	slices.SortStableFunc(lines, func(a, b voiceLine) int {
		switch {
		case *a.Start < *b.Start:
			return -1
		case *a.Start > *b.Start:
			return 1
		}
		return 0
	})
	return lines, nil
}

func clipVoiceLines(raw []byte, video string) ([]voiceLine, string, error) {
	var manifest struct {
		Clips  []json.RawMessage `json:"clips"`
		Videos []json.RawMessage `json:"videos"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, "", err
	}
	clips := append(manifest.Clips, manifest.Videos...)
	var matches []json.RawMessage
	for _, clip := range clips {
		var name struct{ Path, Video string }
		if err := json.Unmarshal(clip, &name); err != nil {
			return nil, "", err
		}
		for _, candidate := range []string{name.Path, name.Video} {
			if candidate != "" && filepath.Base(filepath.FromSlash(candidate)) == filepath.Base(video) {
				matches = append(matches, clip)
				break
			}
		}
	}
	if len(matches) == 0 && len(clips) == 1 {
		matches = clips // a renamed render of the only clip
	}
	if len(matches) != 1 {
		return nil, "", fmt.Errorf("expected one entry in clips or videos for %q, found %d", filepath.Base(video), len(matches))
	}
	var clip voiceClip
	if err := json.Unmarshal(matches[0], &clip); err != nil {
		return nil, "", err
	}
	cues, dir := clip.Audio.VoiceCues, clip.Audio.AudioDir
	if len(cues) == 0 {
		cues = clip.VoiceCues
	}
	if dir == "" {
		dir = clip.AudioDir
	}
	if len(cues) == 0 {
		return nil, "", fmt.Errorf("the entry for %q has no voiceCues, so there are no recordings to measure", filepath.Base(video))
	}
	story := append(clip.Audio.StoryLines, clip.StoryLines...)
	for i := range cues {
		cue := &cues[i]
		if cue.Start == nil {
			continue
		}
		if line := nearestLine(story, *cue.Start); line != nil {
			cue.Text, cue.Speaker = cmp.Or(cue.Text, line.Text), cmp.Or(cue.Speaker, line.Speaker)
		}
		if cue.Text == "" {
			return nil, "", fmt.Errorf("voice cue %d has no storyLine at %.2fs", i+1, *cue.Start)
		}
	}
	return cues, dir, nil
}

// nearestLine returns the line closest to the start of a cue, so that an exact
// time wins over a neighbour, or nil when none is near enough.
func nearestLine(lines []voiceLine, start float64) *voiceLine {
	var best *voiceLine
	closest := voicePairing
	for i, line := range lines {
		if line.Start == nil {
			continue
		}
		if apart := math.Abs(*line.Start - start); apart < closest || best == nil && apart <= closest {
			best, closest = &lines[i], apart
		}
	}
	return best
}

// voiceFile is a recording below a folder that may hold it.
type voiceFile struct{ root, rel string }

func (f voiceFile) path() string { return filepath.Join(f.root, filepath.FromSlash(f.rel)) }

// open never follows a symlink below the folder, so a manifest cannot reach a
// file outside it.
func (f voiceFile) open() (*os.File, error) {
	root, err := os.OpenRoot(f.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return repopath.OpenRegular(root, f.rel)
}

// findVoiceFile looks where manifests usually keep recordings: beside the
// manifest or the film, in their Audio folder, or below a parent folder for a
// path written from the repository root.
func findVoiceFile(name, audioDir, manifestDir, videoDir string) (voiceFile, error) {
	name = strings.TrimPrefix(name, "./")
	if audioDir = strings.TrimPrefix(audioDir, "./"); len(audioDir) > 1 {
		audioDir = strings.TrimSuffix(audioDir, "/")
	}
	if audioDir == "." {
		audioDir = ""
	}
	for _, rel := range []string{name, audioDir} {
		if rel != "" && !repopath.Valid(rel) {
			return voiceFile{}, fmt.Errorf("%q must be a relative path without .. below the manifest or the repository", rel)
		}
	}
	var places []voiceFile
	for _, dir := range []string{manifestDir, videoDir} {
		if audioDir != "" {
			places = append(places, voiceFile{dir, path.Join(audioDir, name)})
		}
		places = append(places, voiceFile{dir, name}, voiceFile{dir, "Audio/" + name}, voiceFile{dir, "audio/" + name})
	}
	if strings.Contains(name, "/") {
		for _, dir := range repositoryParents(manifestDir) {
			places = append(places, voiceFile{dir, name})
		}
	}
	var refused error
	for _, place := range places {
		file, err := place.open()
		if err == nil {
			file.Close()
			return place, nil
		}
		if refused == nil && !errors.Is(err, fs.ErrNotExist) {
			refused = fmt.Errorf("recording in %q: %w", place.root, err)
		}
	}
	if refused != nil {
		return voiceFile{}, refused
	}
	return voiceFile{}, fmt.Errorf("recording %q not found beside the manifest or in its Audio folder", name)
}

// repositoryParents lists the folders above dir up to the nearest repository
// root. Without one there are none, so a lookup never leaves the project.
func repositoryParents(dir string) []string {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil
	}
	var parents []string
	for parent := filepath.Dir(dir); parent != dir; dir, parent = parent, filepath.Dir(parent) {
		for _, mark := range []string{".git", ".waypost.yaml"} {
			if _, err := os.Lstat(filepath.Join(dir, mark)); err == nil {
				return parents
			}
		}
		parents = append(parents, parent)
	}
	return nil
}
