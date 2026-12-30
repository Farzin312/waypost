// Package video inspects one local video: its metadata, motion, sound, cuts,
// narration and contact sheet. It decodes with ffprobe and ffmpeg.
package video

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// Report is what one check found, in the shape the command prints as JSON.
type Report struct {
	File           string  `json:"file"`
	Status         string  `json:"status"`
	Width          int     `json:"width,omitempty"`
	Height         int     `json:"height,omitempty"`
	FPS            float64 `json:"fps,omitempty"`
	Average        string  `json:"avg_frame_rate,omitempty"`
	Duration       float64 `json:"duration_seconds,omitempty"`
	DurationSource string  `json:"duration_source,omitempty"`
	Audio          bool    `json:"audio"`
	MotionChecked  bool    `json:"motion_checked"`
	Error          string  `json:"error,omitempty"`

	FrameCounts *FrameCounts  `json:"frame_counts,omitempty"`
	Motion      *MotionReport `json:"motion,omitempty"`
	StoryReports
}

// FrameCounts separates stream metadata, source frames and sheet tiles.
// A nil count means that measurement was not made.
type FrameCounts struct {
	Reported      *int `json:"reported,omitempty"`
	Timestamps    *int `json:"timestamps,omitempty"`
	Decoded       *int `json:"decoded,omitempty"`
	SheetExpected *int `json:"sheet_expected,omitempty"`
	SheetDecoded  *int `json:"sheet_decoded,omitempty"`
}

// Expectation is the metadata the caller requires. A zero field accepts any value.
type Expectation struct {
	Width, Height int
	FPS, Duration string // exact, in a form ExactNumber reads
	RequireAudio  bool
}

// Inspect judges one local file. The report is complete even when the error says
// what failed.
func Inspect(path string, want Expectation, checks Checks) (Report, error) {
	r := Report{File: path, Status: "PASS"}
	err := r.inspect(want, checks)
	if r.FrameCounts != nil && *r.FrameCounts == (FrameCounts{}) {
		r.FrameCounts = nil
	}
	if err != nil {
		r.Status, r.Error = "FAIL", err.Error()
	}
	return r, err
}

// inspect opens the input once, so the metadata and the decoded picture come
// from the same file even if the path is replaced meanwhile.
func (r *Report) inspect(want Expectation, checks Checks) error {
	file, err := openVideo(r.File)
	if err != nil {
		return err
	}
	defer file.Close()
	probe, err := probeVideo(file)
	if err != nil {
		return err
	}
	stream, err := r.check(probe, want)
	if err != nil {
		return err
	}
	var failures []error
	if checks.Motion != nil {
		r.Motion, err = analyseMotion(file, stream, *checks.Motion)
		r.MotionChecked = r.Motion != nil
		failures = append(failures, err)
	}
	// Run every requested check, so one run lists everything to fix.
	return joinFailures(append(failures, r.run(file, probe, stream, checks)...))
}

// Checks holds the opt-in checks; a nil one does not run. Motion asks whether the
// picture moves. The others look at the assembled cut: how the sound moves, how
// the light moves from shot to shot, and how the narrator speaks. They catch
// breaks a list of good stills and good stems cannot show, and they do not judge
// taste.
type Checks struct {
	Motion *MotionOptions
	Audio  *AudioOptions
	Cuts   *CutOptions
	Voice  *VoiceOptions
	Sheet  *SheetOptions
	Frames *FrameOptions
	Levels *LevelOptions
}

// StoryReports holds the result of each story check that ran.
type StoryReports struct {
	DeclaredEdits    []DeclaredEdit `json:"declared_edits,omitempty"`
	Seams            *SeamReport    `json:"seams,omitempty"`
	Cadence          *CadenceReport `json:"cadence,omitempty"`
	Strip            *StripReport   `json:"seam_strip,omitempty"`
	AudioLevels      *LevelReport   `json:"audio_levels,omitempty"`
	AudioTransitions *AudioReport   `json:"audio_transitions,omitempty"`
	Cuts             *CutReport     `json:"cuts,omitempty"`
	Voice            *VoiceReport   `json:"voice,omitempty"`
	Sheet            *SheetReport   `json:"contact_sheet,omitempty"`
}

func (r *Report) run(file *os.File, probe videoProbe, stream int, checks Checks) (failures []error) {
	var err error
	// Refuse an unusable target before scanning every presentation time.
	var sheet, strip *sheetTarget
	if checks.Sheet != nil {
		if sheet, err = checkedTarget(checks.Sheet.Path, sheetInput{"video", file}); err != nil {
			failures = append(failures, fmt.Errorf("contact sheet: %w", err))
		} else {
			defer sheet.folder.Close()
		}
	}
	if checks.Frames != nil && checks.Frames.Strip != "" {
		if strip, err = checkedTarget(checks.Frames.Strip, sheetInput{"video", file}); err != nil {
			failures = append(failures, fmt.Errorf("seam strip: %w", err))
		} else {
			defer strip.folder.Close()
		}
	}
	if sheet != nil && strip != nil {
		if err := sheet.separateFrom(strip); err != nil {
			failures = append(failures, err)
			sheet, strip = nil, nil
		}
	}
	// When only the container has a duration, a longer audio tail can hide
	// its own drift. Measure the end of picture independently.
	var times []float64
	length := r.Duration
	fromContainer := r.DurationSource == "container"
	sourceSheet := sheet != nil && checks.Sheet.Frames != nil
	if checks.Frames != nil || sourceSheet || fromContainer && checks.Levels != nil && (!checks.Levels.IfPresent || checks.audioPath() != "" || hasAudio(probe)) {
		var measured float64
		times, measured, err = frameTimes(file, stream, r.FPS)
		r.FrameCounts.Timestamps = new(len(times))
		if err != nil {
			times = nil // never judge frames against a partial clock
			failures = append(failures, err)
			if fromContainer {
				checks.Levels = nil
			}
		} else if fromContainer {
			length = measured
		}
	}
	if checks.Audio != nil || checks.Levels != nil {
		failures = append(failures, r.runSound(r.File, file, probe, length, checks)...)
	}
	if checks.Cuts != nil {
		r.Cuts, err = checkCuts(file, stream, *checks.Cuts)
		failures = append(failures, err)
	}
	if checks.Frames != nil && len(times) > 0 {
		failures = append(failures, r.runFrames(file, stream, times, length, *checks.Frames, strip)...)
	}
	if checks.Voice != nil {
		r.Voice, err = checkVoice(r.File, *checks.Voice)
		failures = append(failures, err)
	}
	switch {
	case sheet == nil:
	case !sourceSheet:
		r.Sheet, err = sheet.writeSheet(file, stream, r.Duration, r.DurationSource, *checks.Sheet, r.FrameCounts)
		failures = append(failures, err)
	case len(times) > 0: // without times the failure is already listed
		r.Sheet, err = sheet.writeSourceSheet(file, stream, times, *checks.Sheet, r.FrameCounts)
		failures = append(failures, err)
	}
	return failures
}

func storyStatus(problems []string) string {
	if len(problems) > 0 {
		return "FAIL"
	}
	return "PASS"
}

// storyFailure keeps the one-line error short; the report lists each problem.
func storyFailure(name string, problems []string) error {
	switch len(problems) {
	case 0:
		return nil
	case 1:
		return fmt.Errorf("%s: %s", name, problems[0])
	}
	return fmt.Errorf("%s: %d problems, first: %s", name, len(problems), problems[0])
}

func joinFailures(failures []error) error {
	var kept []error
	var text []string
	for _, err := range failures {
		if err != nil {
			kept, text = append(kept, err), append(text, err.Error())
		}
	}
	switch len(kept) {
	case 0:
		return nil
	case 1:
		return kept[0]
	}
	return errors.New(strings.Join(text, "; "))
}
