package cli

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const videoUsage = "waypost video check <file> [--size WIDTHxHEIGHT] [--fps RATE] [--duration SECONDS] [--require-audio] [--require-motion] [--motion-mode any|animated|documentary|still-ok] [--min-animated-ratio 0-1] [--max-still-sec SECONDS] [--allow-hold START-END:REASON]... [--check-audio-transitions] [--audio-file PATH] [--allow-silence-hit START-END:REASON]... [--check-cuts] [--max-polarity-flips N] [--allow-cut-jump SECONDS:REASON]... [--voice-manifest PATH] [--max-wpm N] [--min-gap-sec SECONDS] [--max-pitch-jump-hz HZ] [--contact-sheet PATH] [--sheet-fps N] [--sheet-range START-END] [--format text|json] [--json]"

type videoReport struct {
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

	Motion *motionReport `json:"motion,omitempty"`
	storyReports
}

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
	var width, height int
	var fps, duration string
	f.Func("size", "expected encoded WIDTHxHEIGHT", func(value string) error {
		x, y, _ := strings.Cut(strings.ToLower(value), "x")
		width, _ = strconv.Atoi(x)
		height, _ = strconv.Atoi(y)
		if !validVideoSize(width, height) {
			return errors.New("expected WIDTHxHEIGHT")
		}
		return nil
	})
	f.Func("fps", "exact average FPS (decimal or fraction)", func(value string) error {
		if videoNumber(value, true) == nil {
			return errors.New("expected a positive rate")
		}
		fps = value
		return nil
	})
	f.Func("duration", "exact seconds", func(value string) error {
		if videoNumber(value, false) == nil {
			return errors.New("expected positive seconds")
		}
		duration = value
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

	r := videoReport{File: args[1], Status: "PASS"}
	err = r.inspect(options, checks, func(probe videoProbe) (int, error) {
		return r.check(probe, width, height, fps, duration, *audio)
	})
	if err != nil {
		r.Status, r.Error = "FAIL", err.Error()
	}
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
	if writeErr := r.storyReports.write(w); writeErr != nil {
		return writeErr
	}
	return err
}

// inspect opens the input once, so the metadata and the decoded picture come
// from the same file even if the path is replaced meanwhile.
func (r *videoReport) inspect(options *motionOptions, story storyChecks, check func(videoProbe) (int, error)) error {
	file, err := openVideo(r.File)
	if err != nil {
		return err
	}
	defer file.Close()
	probe, err := probeVideo(file)
	if err != nil {
		return err
	}
	stream, err := check(probe)
	if err != nil {
		return err
	}
	var failures []error
	if options != nil {
		r.Motion, err = analyseMotion(file, stream, *options)
		r.MotionChecked = r.Motion != nil
		failures = append(failures, err)
	}
	// Run every requested check, so one run lists everything to fix.
	return joinFailures(append(failures, r.storyReports.run(r.File, file, probe, stream, r.Duration, story)...))
}

type videoMotionInput struct {
	flags    *flag.FlagSet
	require  *bool
	mode     string
	minRatio float64
	maxStill float64
	holds    []motionHold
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
		if in.minRatio, err = motionNumber(value); err == nil && in.minRatio > 1 {
			err = errors.New("expected a ratio from 0 to 1")
		}
		return err
	})
	f.Func("max-still-sec", "longest undeclared still in seconds (default 3 animated, 6 documentary)", func(value string) (err error) {
		in.maxStill, err = motionNumber(value)
		return err
	})
	f.Func("allow-hold", "declared still as START-END:REASON in seconds (repeatable)", func(value string) error {
		hold, err := parseMotionHold(value)
		in.holds = append(in.holds, hold)
		return err
	})
	return in
}

// options returns nil when no motion analysis was requested.
func (in *videoMotionInput) options() (*motionOptions, error) {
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
	o := &motionOptions{mode: mode, holds: in.holds}
	switch mode {
	case "animated":
		o.minRatio, o.maxStill = 0.85, 3
	case "documentary":
		o.minRatio, o.maxStill = 0.70, 6
	default:
		for _, name := range []string{"min-animated-ratio", "max-still-sec", "allow-hold"} {
			if set[name] {
				return nil, fmt.Errorf("--%s needs --require-motion or --motion-mode animated|documentary", name)
			}
		}
		return nil, nil
	}
	if set["min-animated-ratio"] {
		o.minRatio = in.minRatio
	}
	if set["max-still-sec"] {
		o.maxStill = in.maxStill
	}
	return o, nil
}

func validVideoSize(width, height int) bool {
	return width > 0 && width <= 65535 && height > 0 && height <= 65535
}

// Constrain Rat's syntax to decimals and integer ratios. Compare the reported
// values exactly, without rounding 30000/1001 to 29.97 or accepting exponents.
var videoNumeric = regexp.MustCompile(`^([0-9]+(\.[0-9]+)?|[1-9][0-9]*/[1-9][0-9]*)$`)

func videoNumber(s string, rate bool) *big.Rat {
	if len(s) > 64 || !videoNumeric.MatchString(s) || !rate && strings.Contains(s, "/") {
		return nil
	}
	n, ok := new(big.Rat).SetString(s)
	if !ok || n.Sign() <= 0 {
		return nil
	}
	return n
}

type videoProbe struct {
	Streams []videoStream             `json:"streams"`
	Format  struct{ Duration string } `json:"format"`
}

type videoStream struct {
	Codec       string `json:"codec_name"`
	Type        string `json:"codec_type"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	Channels    int    `json:"channels"`
	Average     string `json:"avg_frame_rate"`
	Duration    string `json:"duration"`
	Frames      string `json:"nb_frames"`
	Disposition struct {
		Attached   int `json:"attached_pic"`
		Still      int `json:"still_image"`
		Thumbnails int `json:"timed_thumbnails"`
	} `json:"disposition"`
}

// check returns the index of the video stream it judged.
func (r *videoReport) check(probe videoProbe, width, height int, fps, seconds string, requireAudio bool) (int, error) {
	var video *videoStream
	index := 0
	for i := range probe.Streams {
		s := &probe.Streams[i]
		if s.Codec == "" || s.Codec == "unknown" {
			continue
		}
		switch s.Type {
		case "audio":
			r.Audio = true
		case "video":
			d := s.Disposition
			if video == nil && d.Attached == 0 && d.Still == 0 && d.Thumbnails == 0 && s.Frames != "1" && s.Frames != "0" {
				video, index = s, i
			}
		}
	}
	if video == nil {
		return 0, errors.New("no video stream found (cover art and still images excluded)")
	}
	r.Width, r.Height = video.Width, video.Height
	if !validVideoSize(r.Width, r.Height) {
		return 0, fmt.Errorf("invalid video size %dx%d", r.Width, r.Height)
	}
	rate := videoNumber(video.Average, true)
	if rate == nil {
		return 0, errors.New("invalid or missing average video frame rate")
	}
	r.Average = video.Average
	r.FPS, _ = rate.Float64()
	duration := video.Duration
	r.DurationSource = "video"
	if duration == "" || duration == "N/A" {
		duration, r.DurationSource = probe.Format.Duration, "container"
	}
	length := videoNumber(duration, false)
	if length == nil {
		return 0, errors.New("invalid or missing duration")
	}
	r.Duration, _ = length.Float64()
	switch {
	case width != 0 && (r.Width != width || r.Height != height):
		return 0, fmt.Errorf("expected %dx%d, got %dx%d", width, height, r.Width, r.Height)
	case fps != "" && rate.Cmp(videoNumber(fps, true)) != 0:
		return 0, fmt.Errorf("expected %s fps, got %s", fps, video.Average)
	case seconds != "" && length.Cmp(videoNumber(seconds, false)) != 0:
		return 0, fmt.Errorf("expected %s s, got %s s (%s)", seconds, duration, r.DurationSource)
	case requireAudio && !r.Audio:
		return 0, errors.New("required audio stream missing")
	}
	return index, nil
}

// Do not pass the pathname to ffprobe or ffmpeg. fd: reads the already-checked regular
// file on stdin and allows seeking to a trailing MP4 index. Only single-file
// demuxers are allowed, with no file, pipe, playlist or network protocol.
func openVideo(path string) (*os.File, error) {
	if strings.HasPrefix(strings.ReplaceAll(path, "\\", "/"), "//") || strings.Contains(path[len(filepath.VolumeName(path)):], ":") {
		return nil, errors.New("expected a local regular file")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("expected a local regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		file.Close()
		return nil, errors.New("input changed while opening")
	}
	return file, nil
}

type videoOutput struct {
	buf      bytes.Buffer
	overflow bool
}

func (o *videoOutput) Write(p []byte) (int, error) {
	if o.buf.Len()+len(p) > 256<<10 {
		o.overflow = true
		return 0, io.ErrShortWrite
	}
	return o.buf.Write(p)
}
