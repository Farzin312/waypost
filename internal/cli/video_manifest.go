package cli

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
// file resolved to a path.
func readVoiceManifest(path, video string) ([]voiceLine, error) {
	file, err := openVideo(path)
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
		if line.File, err = findVoiceFile(line.File, audioDir, filepath.Dir(path), filepath.Dir(video)); err != nil {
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

// findVoiceFile looks where manifests usually keep recordings: beside the
// manifest or the film, in their Audio folder, or below a parent folder for a
// path written from the repository root.
func findVoiceFile(name, audioDir, manifestDir, videoDir string) (string, error) {
	name = filepath.FromSlash(name)
	if filepath.IsAbs(name) {
		return name, nil
	}
	var bases []string
	for _, dir := range []string{manifestDir, videoDir} {
		if audioDir != "" {
			bases = append(bases, filepath.Join(dir, filepath.FromSlash(audioDir)))
		}
		bases = append(bases, dir, filepath.Join(dir, "Audio"), filepath.Join(dir, "audio"))
	}
	if strings.ContainsRune(name, filepath.Separator) {
		if dir, err := filepath.Abs(manifestDir); err == nil {
			for parent := filepath.Dir(dir); parent != dir; dir, parent = parent, filepath.Dir(parent) {
				bases = append(bases, parent)
			}
		}
	}
	for _, base := range bases {
		path := filepath.Join(base, name)
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path, nil
		}
	}
	return "", fmt.Errorf("recording %q not found beside the manifest or in its Audio folder", name)
}
