package video

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// ValidSize reports whether the encoded picture size is usable.
func ValidSize(width, height int) bool {
	return width > 0 && width <= 65535 && height > 0 && height <= 65535
}

// Constrain Rat's syntax to decimals and integer ratios. Compare the reported
// values exactly, without rounding 30000/1001 to 29.97 or accepting exponents.
var videoNumeric = regexp.MustCompile(`^([0-9]+(\.[0-9]+)?|[1-9][0-9]*/[1-9][0-9]*)$`)

// ExactNumber reads a positive decimal, or an integer ratio when rate is set, and
// returns nil for anything else.
func ExactNumber(s string, rate bool) *big.Rat {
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
	Streams []videoStream `json:"streams"`
	Format  struct {
		Duration string `json:"duration"`
		Name     string `json:"format_name"`
	} `json:"format"`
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
func (r *Report) check(probe videoProbe, want Expectation) (int, error) {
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
	r.FrameCounts = &FrameCounts{}
	if n, err := strconv.ParseUint(video.Frames, 10, strconv.IntSize-1); err == nil && n > 0 {
		r.FrameCounts.Reported = new(int(n))
	}
	r.Width, r.Height = video.Width, video.Height
	if !ValidSize(r.Width, r.Height) {
		return 0, fmt.Errorf("invalid video size %dx%d", r.Width, r.Height)
	}
	rate := ExactNumber(video.Average, true)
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
	length := ExactNumber(duration, false)
	if length == nil {
		return 0, errors.New("invalid or missing duration")
	}
	r.Duration, _ = length.Float64()
	switch {
	case want.Width != 0 && (r.Width != want.Width || r.Height != want.Height):
		return 0, fmt.Errorf("expected %dx%d, got %dx%d", want.Width, want.Height, r.Width, r.Height)
	case want.FPS != "" && rate.Cmp(ExactNumber(want.FPS, true)) != 0:
		return 0, fmt.Errorf("expected %s fps, got %s", want.FPS, video.Average)
	case want.Duration != "" && length.Cmp(ExactNumber(want.Duration, false)) != 0:
		return 0, fmt.Errorf("expected %s s, got %s s (%s)", want.Duration, duration, r.DurationSource)
	case want.RequireAudio && !r.Audio:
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
