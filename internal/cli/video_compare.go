package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/Farzin312/waypost/internal/video"
)

const videoCompareUsage = "waypost video compare <reference> <candidate> --out PATH [--at SECONDS]... [--frame first|last|INDEX] [--allow-aspect-change] [--max-duration-diff-sec N] [--format text|json] [--json]"

func writeVideoCompareHelp(w io.Writer) {
	fmt.Fprintln(w, "Usage:", videoCompareUsage)
	fmt.Fprintln(w, "Puts frames of a reference beside a candidate in one .jpg, .jpeg or .png, with an overlay of their edges: cyan for the reference, magenta for the candidate, near white where they agree. It reports \"compared\" and never judges the match. Needs ffprobe and ffmpeg with fd support.")
	fmt.Fprintln(w, "Each input is a PNG, JPEG or still WebP, or a MOV/MP4, Matroska/WebM or AVI video. Pass a still as the reference when the other side is a video.")
	fmt.Fprintln(w, "Two videos show up to 8 moments across the time that both cover. Repeat --at SECONDS, counted from the first frame, to choose up to 32. Frames are matched by their own timestamps. --max-duration-diff-sec fails when the lengths differ by more.")
	fmt.Fprintln(w, "A still against a video needs --frame first, last or INDEX, counted from 0 in display order. last is the last frame that decodes.")
	fmt.Fprintln(w, "Display aspects more than 2% apart fail. --allow-aspect-change shows both pictures padded side by side instead, without an overlay.")
}

func runVideoCompare(args []string, w io.Writer) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		writeVideoCompareHelp(w)
		return nil
	}
	if len(args) < 2 || args[0] == "" || args[1] == "" || strings.HasPrefix(args[0], "-") || strings.HasPrefix(args[1], "-") {
		return errors.New("usage: " + videoCompareUsage)
	}

	f := flag.NewFlagSet("video compare <reference> <candidate>", flag.ContinueOnError)
	format := f.String("format", "text", "text or json")
	asJSON := f.Bool("json", false, "same as --format json")
	var o video.CompareOptions
	f.StringVar(&o.Path, "out", "", "write the comparison to this .jpg, .jpeg or .png file")
	f.BoolVar(&o.AllowAspectChange, "allow-aspect-change", false, "show two padded columns without an overlay when the display aspects differ by more than 2%")
	f.Func("at", "seconds from the first frame, for two videos (repeatable, at most 32)", func(value string) error {
		at, err := video.ParseDecimal(value)
		o.At = append(o.At, at)
		return err
	})
	f.Func("frame", "candidate video frame to compare with a still: first, last or INDEX from 0", func(value string) (err error) {
		o.Frame, err = video.ParseFramePick(value)
		return err
	})
	f.Func("max-duration-diff-sec", "largest accepted difference in length between two videos", func(value string) error {
		limit, err := video.ParseDecimal(value)
		o.MaxDurationDiff = &limit
		return err
	})
	if err := parseCommandFlags(f, args[2:], w); err != nil {
		return err
	}
	if *asJSON {
		*format = "json"
	}
	switch {
	case f.NArg() != 0 || *format != "text" && *format != "json":
		return errors.New("usage: " + videoCompareUsage)
	case o.Path == "":
		return errors.New("video compare needs --out PATH")
	case !video.IsSheetPath(o.Path):
		return errors.New("--out needs a .jpg, .jpeg or .png path")
	case o.Frame != nil && len(o.At) > 0:
		return errors.New("--frame picks one frame for a still and cannot be combined with --at")
	}

	r, err := video.Compare(args[0], args[1], o)
	if *format == "json" {
		if writeErr := writeJSON(w, r); writeErr != nil {
			return writeErr
		}
		return err
	}
	if err != nil {
		return err
	}
	return writeVideoCompare(w, r)
}

func writeVideoCompare(w io.Writer, r video.CompareReport) error {
	var b strings.Builder
	fmt.Fprintf(&b, "compared %q with %q: %s pairs=%d overlay=%t; alignment %s\n", r.Reference.Path, r.Candidate.Path, r.Mode, len(r.Pairs), r.Overlay, r.Alignment)
	for _, side := range []struct {
		name string
		video.CompareSource
	}{{"reference", r.Reference}, {"candidate", r.Candidate}} {
		fmt.Fprintf(&b, "  %s: %s %dx%d aspect=%.4f", side.name, side.Kind, side.Width, side.Height, side.Aspect)
		if side.Kind == "video" {
			fmt.Fprintf(&b, " frames=%d duration=%gs", side.Frames, side.Duration)
		}
		b.WriteByte('\n')
	}
	if r.UncomparedTail > 0 {
		longer := "reference"
		if r.Candidate.Duration > r.Reference.Duration {
			longer = "candidate"
		}
		fmt.Fprintf(&b, "NOT compared: the last %gs of the %s\n", r.UncomparedTail, longer)
	}
	if r.Note != "" {
		fmt.Fprintln(&b, "NOTE", r.Note)
	}
	fmt.Fprintf(&b, "WROTE comparison %q\n", r.Output)
	_, err := io.WriteString(w, b.String())
	return err
}
