package cli

import (
	"errors"
	"flag"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Farzin312/waypost/internal/video"
)

const profileNames = "painted-cinema, gameplay, motion-gfx, documentary, hybrid"

type videoProfile struct {
	mode                 string
	flips                int // negative disables the polarity check
	cadence, transitions bool
}

var videoProfiles = map[string]videoProfile{
	"painted-cinema": {"animated", 1, true, false},
	"gameplay":       {"animated", -1, true, false},
	"motion-gfx":     {"readable-hold", -1, false, false},
	"documentary":    {"documentary", -1, false, true},
	"hybrid":         {"mixed-edit", 2, true, true},
}

type videoFaultInput struct {
	profile string
	frames  video.FrameOptions
	levels  video.LevelOptions
}

func (in *videoFaultInput) register(f *flag.FlagSet) {
	f.Func("profile", profileNames, func(name string) error {
		if _, ok := videoProfiles[name]; !ok {
			return fmt.Errorf("unknown profile %q, choose %s", name, profileNames)
		}
		in.profile = name
		return nil
	})
	f.Bool("check-seams", false, "fail trim slivers, flash frames and aspect bar jumps")
	f.StringVar(&in.frames.Strip, "seam-strip", "", "write before, at and after frames to a .jpg, .jpeg or .png")
	f.Func("edit-at", "inspect a splice at SECONDS from the first frame (repeatable)", func(value string) error {
		at, err := video.ParseDecimal(value)
		if err != nil || at <= 0 {
			return errors.New("expected positive seconds from the first frame")
		}
		if slices.Contains(in.frames.Edits, at) {
			return nil
		}
		if len(in.frames.Edits) >= video.MaxDeclaredEdits {
			return fmt.Errorf("at most %d distinct edit times", video.MaxDeclaredEdits)
		}
		in.frames.Edits = append(in.frames.Edits, at)
		return nil
	})
	f.Bool("check-cadence", false, "fail dead frames, stutter and sustained flicker")
	f.Func("max-dup-frames", "duplicate run that fails inside motion (at least 2)", func(value string) error {
		n, err := strconv.ParseUint(value, 10, 31)
		if err != nil || n < 2 {
			return errors.New("expected a whole number of at least 2 frames")
		}
		in.frames.MaxDup = int(n)
		return nil
	})
	f.Bool("check-audio-levels", false, "measure loudness, true peak and A/V duration drift")
	in.levels.MaxPeak, in.levels.MaxDrift = -1, 0.25
	f.Func("max-true-peak-dbtp", "highest accepted true peak in dBTP (default -1)", func(value string) error {
		n, err := video.ParseDecimal(strings.TrimPrefix(value, "-"))
		if strings.HasPrefix(value, "-") {
			n = -n
		}
		in.levels.MaxPeak = n
		return err
	})
	f.Func("max-av-drift-sec", "duration tolerance in seconds (default 0.25)", func(value string) (err error) {
		in.levels.MaxDrift, err = video.ParseDecimal(value)
		return err
	})
	f.Func("allow-audio-tail-sec", "additional seconds of sound after picture", func(value string) (err error) {
		in.levels.Tail, err = video.ParseDecimal(value)
		return err
	})
}

// Apply defaults only to absent flags. An explicit false wins in either order.
func (in *videoStoryInput) defaults(set map[string]bool) {
	p, ok := videoProfiles[in.profile]
	if !ok {
		return
	}
	for flag, enabled := range map[string]bool{
		"check-seams": true, "check-cadence": p.cadence, "check-cuts": p.flips >= 0,
		"check-audio-transitions": p.transitions, "check-audio-levels": true,
	} {
		if _, given := set[flag]; !given && enabled {
			set[flag] = true
			switch flag {
			case "check-audio-transitions":
				in.audio.IfPresent = !set["allow-silence-hit"]
			case "check-audio-levels":
				in.levels.IfPresent = !set["max-true-peak-dbtp"] && !set["max-av-drift-sec"] && !set["allow-audio-tail-sec"]
			}
		}
	}
	if !set["max-polarity-flips"] && p.flips >= 0 {
		in.cuts.MaxFlips = p.flips
	}
}

func (in *videoStoryInput) faultChecks(set map[string]bool, c *video.Checks) error {
	if set["audio-file"] && !set["check-audio-transitions"] && !set["check-audio-levels"] {
		return errors.New("--audio-file needs --check-audio-transitions or --check-audio-levels")
	}
	if set["allow-cut-jump"] && !set["check-cuts"] && !set["check-seams"] {
		return errors.New("--allow-cut-jump needs --check-cuts or --check-seams")
	}
	if set["edit-at"] && !set["check-seams"] && !set["seam-strip"] {
		return errors.New("--edit-at needs --check-seams or --seam-strip")
	}
	if set["seam-strip"] && !video.IsSheetPath(in.frames.Strip) {
		return errors.New("--seam-strip needs a .jpg, .jpeg or .png path")
	}
	// Clean for comparison only. Opening must still walk the original paths.
	if set["seam-strip"] && set["contact-sheet"] && filepath.Clean(in.frames.Strip) == filepath.Clean(in.sheet.Path) {
		return errors.New("--seam-strip and --contact-sheet need separate paths")
	}
	if set["check-seams"] || set["check-cadence"] || set["seam-strip"] {
		in.frames.Seams, in.frames.Cadence = set["check-seams"], set["check-cadence"]
		in.frames.Jumps = in.cuts.Jumps
		c.Frames = &in.frames
	}
	if set["check-audio-levels"] {
		in.levels.Path = in.audio.Path
		c.Levels = &in.levels
	}
	return nil
}
