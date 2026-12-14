package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const videoUsage = "waypost video check <file> [--size WIDTHxHEIGHT] [--fps RATE] [--duration SECONDS] [--require-audio] [--format text|json]"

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
	Error          string  `json:"error,omitempty"`
}

func runVideo(args []string, w io.Writer) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") ||
		len(args) == 2 && args[0] == "check" && (args[1] == "--help" || args[1] == "-h") {
		fmt.Fprintln(w, "Usage:", videoUsage)
		fmt.Fprintln(w, "Metadata only. Requires ffprobe with fd support. Checks encoded size, exact average FPS (decimal or fraction), and exact video duration (container duration if absent).")
		return nil
	}
	if len(args) < 2 || args[0] != "check" || args[1] == "" || strings.HasPrefix(args[1], "-") {
		return errors.New("usage: " + videoUsage)
	}

	f := flag.NewFlagSet("video check <file>", flag.ContinueOnError)
	format := f.String("format", "text", "text or json")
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
	if err := parseCommandFlags(f, args[2:], w); err != nil {
		return err
	}
	if f.NArg() != 0 || *format != "text" && *format != "json" {
		return errors.New("usage: " + videoUsage)
	}

	r := videoReport{File: args[1], Status: "PASS"}
	probe, err := probeVideo(r.File)
	if err == nil {
		err = r.check(probe, width, height, fps, duration, *audio)
	}
	if err != nil {
		r.Status, r.Error = "FAIL", err.Error()
	}
	if *format == "json" {
		if writeErr := writeJSON(w, r); writeErr != nil {
			return writeErr
		}
	} else if err == nil {
		_, err = fmt.Fprintf(w, "PASS %q metadata %dx%d avg_fps=%s %s_duration=%gs audio=%t\n", r.File, r.Width, r.Height, r.Average, r.DurationSource, r.Duration, r.Audio)
	}
	return err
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
	Average     string `json:"avg_frame_rate"`
	Duration    string `json:"duration"`
	Frames      string `json:"nb_frames"`
	Disposition struct {
		Attached   int `json:"attached_pic"`
		Still      int `json:"still_image"`
		Thumbnails int `json:"timed_thumbnails"`
	} `json:"disposition"`
}

func (r *videoReport) check(probe videoProbe, width, height int, fps, seconds string, requireAudio bool) error {
	var video *videoStream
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
				video = s
			}
		}
	}
	if video == nil {
		return errors.New("no video stream found (cover art and still images excluded)")
	}
	r.Width, r.Height = video.Width, video.Height
	if !validVideoSize(r.Width, r.Height) {
		return fmt.Errorf("invalid video size %dx%d", r.Width, r.Height)
	}
	rate := videoNumber(video.Average, true)
	if rate == nil {
		return errors.New("invalid or missing average video frame rate")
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
		return errors.New("invalid or missing duration")
	}
	r.Duration, _ = length.Float64()
	switch {
	case width != 0 && (r.Width != width || r.Height != height):
		return fmt.Errorf("expected %dx%d, got %dx%d", width, height, r.Width, r.Height)
	case fps != "" && rate.Cmp(videoNumber(fps, true)) != 0:
		return fmt.Errorf("expected %s fps, got %s", fps, video.Average)
	case seconds != "" && length.Cmp(videoNumber(seconds, false)) != 0:
		return fmt.Errorf("expected %s s, got %s s (%s)", seconds, duration, r.DurationSource)
	case requireAudio && !r.Audio:
		return errors.New("required audio stream missing")
	}
	return nil
}

// Do not pass the pathname to ffprobe. fd: reads the already-checked regular
// file on stdin and allows seeking to a trailing MP4 index. Only single-file
// demuxers are allowed, with no file, pipe, playlist or network protocol.
func probeVideo(path string) (videoProbe, error) {
	var probe videoProbe
	if strings.HasPrefix(strings.ReplaceAll(path, "\\", "/"), "//") || strings.Contains(path[len(filepath.VolumeName(path)):], ":") {
		return probe, errors.New("expected a local regular file")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return probe, err
	}
	if !info.Mode().IsRegular() {
		return probe, errors.New("expected a local regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return probe, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return probe, errors.New("input changed while opening")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error",
		"-protocol_whitelist", "fd", "-format_whitelist", "mov,matroska,webm,avi",
		"-enable_drefs", "0", "-use_absolute_path", "0",
		"-show_entries", "stream=codec_name,codec_type,width,height,avg_frame_rate,duration,nb_frames:stream_disposition=attached_pic,still_image,timed_thumbnails:format=duration",
		"-of", "json", "-i", "fd:")
	var out, diagnostics videoOutput
	cmd.Stdin, cmd.Stdout, cmd.Stderr = file, &out, &diagnostics
	cmd.WaitDelay = time.Second
	err = cmd.Run()
	switch {
	case ctx.Err() != nil:
		return probe, fmt.Errorf("ffprobe timed out: %w", ctx.Err())
	case errors.Is(err, exec.ErrNotFound):
		return probe, errors.New("video check requires local ffprobe on PATH with fd support")
	case out.overflow || diagnostics.overflow:
		return probe, errors.New("ffprobe output exceeded limit")
	case err != nil || diagnostics.buf.Len() != 0:
		return probe, errors.New("ffprobe failed (requires fd support and a valid MOV/MP4, Matroska/WebM or AVI file)")
	case json.Unmarshal(out.buf.Bytes(), &probe) != nil:
		return probe, errors.New("invalid ffprobe JSON")
	}
	return probe, nil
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
