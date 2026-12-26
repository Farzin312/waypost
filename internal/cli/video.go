package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/Farzin312/waypost/internal/video"
)

const videoUsage = "waypost video check <file> [--size WIDTHxHEIGHT] [--fps RATE] [--duration SECONDS] [--require-audio] [--require-motion] [--motion-mode any|animated|documentary|still-ok] [--min-animated-ratio 0-1] [--max-still-sec SECONDS] [--allow-hold START-END:REASON]... [--check-audio-transitions] [--audio-file PATH] [--allow-silence-hit START-END:REASON]... [--check-cuts] [--max-polarity-flips N] [--allow-cut-jump SECONDS:REASON]... [--voice-manifest PATH] [--max-wpm N] [--min-gap-sec SECONDS] [--max-pitch-jump-hz HZ] [--contact-sheet PATH] [--sheet-fps N] [--sheet-range START-END] [--format text|json] [--json]"

func runVideo(args []string, w io.Writer) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") ||
		len(args) == 2 && args[0] == "check" && (args[1] == "--help" || args[1] == "-h") {
		fmt.Fprintln(w, "Usage:", videoUsage)
		fmt.Fprintln(w, "Checks metadata by default. Requires ffprobe with fd support. Checks encoded size, exact average FPS (decimal or fraction), and exact video duration (container duration if absent).")
		fmt.Fprintln(w, "--require-motion (same as --motion-mode animated) also decodes the picture with ffmpeg and fails frozen frames and Ken Burns pans or zooms over a still. animated needs 85% independent motion and no still over 3s; documentary needs 70% and 6s. --allow-hold declares an intentional still with a written reason and can repeat. any and still-ok leave motion unchecked.")
		fmt.Fprintln(w, "Layered 2.5D parallax and effects over a still can pass. Log each shot's source and watch the cut.")
		fmt.Fprintln(w, "--check-audio-transitions fails level cliffs over 14 dB and a loud cold start in the video's own sound or in --audio-file. Point it at the music stem: speech and effects hide holes in a mix. --check-cuts fails brightness that flips between day and night more than --max-polarity-flips times (default 1). --voice-manifest measures each voice file and fails rushed lines, crushed pauses and pitch jumps.")
		fmt.Fprintln(w, "--check-cuts also lists every hard cut and likely dissolve. --contact-sheet writes timestamped frames to one .jpg or .png and replaces a file already there. --sheet-fps (default 1) and --sheet-range look closer at a few seconds. A sheet holds 96 frames, so a longer stretch is spaced out and says so.")
		return nil
	}
	if len(args) < 2 || args[0] != "check" || args[1] == "" || strings.HasPrefix(args[1], "-") {
		return errors.New("usage: " + videoUsage)
	}

	f := flag.NewFlagSet("video check <file>", flag.ContinueOnError)
	format := f.String("format", "text", "text or json")
	asJSON := f.Bool("json", false, "same as --format json")
	audio := f.Bool("require-audio", false, "require an audio stream")
	want := video.Expectation{}
	f.Func("size", "expected encoded WIDTHxHEIGHT", func(value string) error {
		x, y, _ := strings.Cut(strings.ToLower(value), "x")
		want.Width, _ = strconv.Atoi(x)
		want.Height, _ = strconv.Atoi(y)
		if !video.ValidSize(want.Width, want.Height) {
			return errors.New("expected WIDTHxHEIGHT")
		}
		return nil
	})
	f.Func("fps", "exact average FPS (decimal or fraction)", func(value string) error {
		if video.ExactNumber(value, true) == nil {
			return errors.New("expected a positive rate")
		}
		want.FPS = value
		return nil
	})
	f.Func("duration", "exact seconds", func(value string) error {
		if video.ExactNumber(value, false) == nil {
			return errors.New("expected positive seconds")
		}
		want.Duration = value
		return nil
	})
	motion := videoMotionFlags(f)
	story := videoStoryFlags(f)
	if err := parseCommandFlags(f, args[2:], w); err != nil {
		return err
	}
	if *asJSON {
		*format = "json"
	}
	if f.NArg() != 0 || *format != "text" && *format != "json" {
		return errors.New("usage: " + videoUsage)
	}

	options, err := motion.options()
	if err != nil {
		return err
	}
	checks, err := story.checks()
	if err != nil {
		return err
	}
	checks.Motion, want.RequireAudio = options, *audio

	r, err := video.Inspect(args[1], want, checks)
	if *format == "json" {
		if writeErr := writeJSON(w, r); writeErr != nil {
			return writeErr
		}
		return err
	}
	if err == nil {
		summary := "motion NOT checked"
		if r.Motion != nil {
			summary = "motion " + r.Motion.String()
		}
		_, err = fmt.Fprintf(w, "PASS %q metadata %dx%d avg_fps=%s %s_duration=%gs audio=%t; %s\n", r.File, r.Width, r.Height, r.Average, r.DurationSource, r.Duration, r.Audio, summary)
	}
	if writeErr := writeVideoStory(w, r.StoryReports); writeErr != nil {
		return writeErr
	}
	return err
}

type videoMotionInput struct {
	flags    *flag.FlagSet
	require  *bool
	mode     string
	minRatio float64
	maxStill float64
	holds    []video.Hold
}

func videoMotionFlags(f *flag.FlagSet) *videoMotionInput {
	in := &videoMotionInput{flags: f}
	in.require = f.Bool("require-motion", false, "fail frozen or Ken Burns stills (same as --motion-mode animated)")
	f.Func("motion-mode", "any, animated, documentary or still-ok (default any)", func(value string) error {
		switch value {
		case "any", "animated", "documentary", "still-ok":
			in.mode = value
			return nil
		}
		return errors.New("expected any, animated, documentary or still-ok")
	})
	f.Func("min-animated-ratio", "minimum share of measurable time that moves (default 0.85 animated, 0.70 documentary)", func(value string) (err error) {
		if in.minRatio, err = video.ParseDecimal(value); err == nil && in.minRatio > 1 {
			err = errors.New("expected a ratio from 0 to 1")
		}
		return err
	})
	f.Func("max-still-sec", "longest undeclared still in seconds (default 3 animated, 6 documentary)", func(value string) (err error) {
		in.maxStill, err = video.ParseDecimal(value)
		return err
	})
	f.Func("allow-hold", "declared still as START-END:REASON in seconds (repeatable)", func(value string) error {
		hold, err := video.ParseHold(value)
		in.holds = append(in.holds, hold)
		return err
	})
	return in
}

// options returns nil when no motion analysis was requested.
func (in *videoMotionInput) options() (*video.MotionOptions, error) {
	set := map[string]bool{}
	in.flags.Visit(func(f *flag.Flag) { set[f.Name] = true })
	mode := in.mode
	if *in.require {
		switch mode {
		case "", "any":
			mode = "animated"
		case "still-ok":
			return nil, errors.New("--require-motion contradicts --motion-mode still-ok")
		}
	}
	o := &video.MotionOptions{Mode: mode, Holds: in.holds}
	switch mode {
	case "animated":
		o.MinRatio, o.MaxStill = 0.85, 3
	case "documentary":
		o.MinRatio, o.MaxStill = 0.70, 6
	default:
		for _, name := range []string{"min-animated-ratio", "max-still-sec", "allow-hold"} {
			if set[name] {
				return nil, fmt.Errorf("--%s needs --require-motion or --motion-mode animated|documentary", name)
			}
		}
		return nil, nil
	}
	if set["min-animated-ratio"] {
		o.MinRatio = in.minRatio
	}
	if set["max-still-sec"] {
		o.MaxStill = in.maxStill
	}
	return o, nil
}

type videoStoryInput struct {
	flags *flag.FlagSet
	audio video.AudioOptions
	cuts  video.CutOptions
	voice video.VoiceOptions
	sheet video.SheetOptions
}

func videoStoryFlags(f *flag.FlagSet) *videoStoryInput {
	in := &videoStoryInput{
		flags: f,
		cuts:  video.CutOptions{MaxFlips: 1},
		voice: video.VoiceOptions{MaxWPM: 155, MinGap: 0.40, MaxJump: 28},
		sheet: video.SheetOptions{FPS: 1},
	}
	number := func(name, usage string, target *float64) {
		f.Func(name, usage, func(value string) (err error) {
			*target, err = video.ParseDecimal(value)
			return err
		})
	}
	f.Bool("check-audio-transitions", false, "fail abrupt level cliffs and a loud cold start")
	f.StringVar(&in.audio.Path, "audio-file", "", "judge this audio file (ideally the music stem) instead of the video's own sound")
	f.Func("allow-silence-hit", "declared dramatic silence as START-END:REASON in seconds (repeatable)", func(value string) error {
		hit, err := video.ParseHold(value)
		in.audio.Hits = append(in.audio.Hits, hit)
		return err
	})
	f.Bool("check-cuts", false, "fail unexplained flips between bright and dark shots")
	f.Func("max-polarity-flips", "undeclared bright/dark flips to accept (default 1)", func(value string) error {
		n, err := strconv.ParseUint(value, 10, 16)
		in.cuts.MaxFlips = int(n)
		if err != nil {
			return errors.New("expected a whole number")
		}
		return nil
	})
	f.Func("allow-cut-jump", "declared bright/dark flip as SECONDS:REASON (repeatable)", func(value string) error {
		at, reason, _ := strings.Cut(value, ":")
		seconds, err := video.ParseDecimal(at)
		if reason = strings.TrimSpace(reason); err != nil || reason == "" {
			return errors.New("expected SECONDS:REASON with a written reason")
		}
		in.cuts.Jumps = append(in.cuts.Jumps, video.CutJump{At: seconds, Reason: reason})
		return nil
	})
	f.StringVar(&in.voice.Path, "voice-manifest", "", "JSON list of voice lines, or a cinema manifest with voiceCues and storyLines")
	number("max-wpm", "fastest accepted line in words per minute (default 155)", &in.voice.MaxWPM)
	number("min-gap-sec", "shortest accepted pause between lines in seconds (default 0.40)", &in.voice.MinGap)
	number("max-pitch-jump-hz", "largest accepted distance from the speaker's median pitch (default 28)", &in.voice.MaxJump)
	f.StringVar(&in.sheet.Path, "contact-sheet", "", "write timestamped frames to this .jpg, .jpeg or .png file")
	f.Func("sheet-fps", "frames for each second on the contact sheet (default 1)", func(value string) (err error) {
		if in.sheet.FPS, err = video.ParseDecimal(value); err == nil && (in.sheet.FPS < video.SheetSlowest || in.sheet.FPS > video.SheetFastest) {
			err = fmt.Errorf("expected %g to %g", video.SheetSlowest, video.SheetFastest)
		}
		return err
	})
	f.Func("sheet-range", "part of the video on the contact sheet as START-END in seconds", func(value string) error {
		from, to, _ := strings.Cut(value, "-")
		start, startErr := video.ParseDecimal(from)
		end, endErr := video.ParseDecimal(to)
		if startErr != nil || endErr != nil || end <= start {
			return errors.New("expected START-END in seconds")
		}
		in.sheet.Start, in.sheet.End = start, end
		return nil
	})
	return in
}

// checks refuses an option whose check was not requested, so a typo can never
// look like a check that ran.
func (in *videoStoryInput) checks() (video.Checks, error) {
	// Only a switch can be given and still be off. For a path, "false" is a name.
	set := map[string]bool{}
	in.flags.Visit(func(f *flag.Flag) {
		toggle, ok := f.Value.(interface{ IsBoolFlag() bool })
		set[f.Name] = !ok || !toggle.IsBoolFlag() || f.Value.String() == "true"
	})
	for _, group := range []struct {
		check   string
		options []string
	}{
		{"check-audio-transitions", []string{"audio-file", "allow-silence-hit"}},
		{"check-cuts", []string{"max-polarity-flips", "allow-cut-jump"}},
		{"voice-manifest", []string{"max-wpm", "min-gap-sec", "max-pitch-jump-hz"}},
		{"contact-sheet", []string{"sheet-fps", "sheet-range"}},
	} {
		for _, name := range group.options {
			if _, given := set[name]; given && !set[group.check] {
				return video.Checks{}, fmt.Errorf("--%s needs --%s", name, group.check)
			}
		}
	}
	for name, value := range map[string]string{"audio-file": in.audio.Path, "voice-manifest": in.voice.Path, "contact-sheet": in.sheet.Path} {
		if set[name] && value == "" {
			return video.Checks{}, fmt.Errorf("--%s needs a path", name)
		}
	}
	var c video.Checks
	if set["check-audio-transitions"] {
		c.Audio = &in.audio
	}
	if set["check-cuts"] {
		c.Cuts = &in.cuts
	}
	if set["voice-manifest"] {
		c.Voice = &in.voice
	}
	if set["contact-sheet"] {
		if !video.IsSheetPath(in.sheet.Path) {
			return video.Checks{}, errors.New("--contact-sheet needs a .jpg, .jpeg or .png path")
		}
		c.Sheet = &in.sheet
	}
	return c, nil
}

func writeVideoStory(w io.Writer, r video.StoryReports) error {
	var b strings.Builder
	section := func(status, name, summary string, problems []string) {
		fmt.Fprintf(&b, "%s %s: %s\n", status, name, summary)
		for _, problem := range problems {
			fmt.Fprintf(&b, "  - %s\n", problem)
		}
	}
	if a := r.AudioTransitions; a != nil {
		section(a.Status, "audio transitions", a.String(), a.Problems)
	}
	if c := r.Cuts; c != nil {
		section(c.Status, "cuts", c.String(), c.Problems)
	}
	if v := r.Voice; v != nil {
		section(v.Status, "narration", v.String(), v.Problems)
	}
	if s := r.Sheet; s != nil {
		fmt.Fprintf(&b, "WROTE contact sheet %s\n", s)
	}
	_, err := io.WriteString(w, b.String())
	return err
}
