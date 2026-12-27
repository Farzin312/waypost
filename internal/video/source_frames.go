package video

import (
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
)

// FrameRange is a run of source frames, counted from 0 in the order they are
// shown. Both ends are part of it.
type FrameRange struct{ First, Last int }

// SourceFrame is one frame on the sheet, at its own presentation time in seconds
// after the first frame of the video.
type SourceFrame struct {
	Index int     `json:"index"`
	Time  float64 `json:"time_seconds"`
}

// ParseFrameRange refuses a run that does not fit on one sheet. Leaving frames
// out would hide the very moment the sheet was asked for.
func ParseFrameRange(value string) (*FrameRange, error) {
	from, to, _ := strings.Cut(value, "-")
	first, firstErr := strconv.ParseUint(from, 10, 31)
	last, lastErr := strconv.ParseUint(to, 10, 31)
	switch {
	case firstErr != nil || lastErr != nil:
		return nil, errors.New("expected FIRST-LAST as whole frame numbers counted from 0")
	case last < first:
		return nil, errors.New("the range ends before it starts")
	case last-first >= sheetMost:
		return nil, fmt.Errorf("the range has %d frames and a sheet holds %d", last-first+1, sheetMost)
	}
	return &FrameRange{int(first), int(last)}, nil
}

// writeSourceSheet draws every frame of the range once, with nothing sampled,
// repeated or left out. times is the presentation clock from frameTimes.
func (target *sheetTarget) writeSourceSheet(file *os.File, stream int, times []float64, options SheetOptions, counts *FrameCounts) (*SheetReport, error) {
	first, last := options.Frames.First, options.Frames.Last
	if first < 0 || last < first || last-first >= sheetMost {
		return nil, errors.New("contact sheet: invalid source frame range")
	}
	count := last - first + 1
	counts.SheetExpected = &count
	if last >= len(times) {
		return nil, fmt.Errorf("contact sheet: --sheet-frames %d-%d goes past the end, the last frame is %d", first, last, len(times)-1)
	}
	r := &SheetReport{Path: options.Path, Frames: count, RequestedFrames: count, Start: microseconds(times[first]), End: microseconds(times[last])}
	labels := make([]string, r.Frames)
	for i := range labels {
		at := microseconds(times[first+i])
		r.SourceFrames = append(r.SourceFrames, SourceFrame{first + i, at})
		labels[i] = fmt.Sprintf("%d: %.3f", first+i, at)
	}

	// ffprobe measured the times and ffmpeg draws the pictures, so both have to
	// agree on number and time or the count comes up short. Keeping one filter
	// graph stops the count from restarting when the picture size changes.
	const rounding = 1.5e-6 // two times, each to the nearest microsecond
	filter := fmt.Sprintf("setpts=PTS-STARTPTS,select='between(n,%d,%d)*between(t,%.7f,%.7f)',%s",
		first, last, times[first]-rounding, times[last]+rounding, tileScale())
	var tiles []*image.RGBA
	err := decodeInput(file, "contact sheet", videoDemuxers, stream, []string{"-reinit_filter", "0"}, []string{
		"-vf", filter, "-fps_mode", "passthrough", "-frames:v", strconv.Itoa(r.Frames), "-c:v", "ppm", "-f", "image2pipe",
	}, func(out io.Reader) (err error) {
		tiles, err = readTiles(out, r.Frames)
		counts.SheetDecoded = new(len(tiles))
		return err
	})
	if err != nil {
		return nil, err
	}
	if len(tiles) != r.Frames {
		return nil, fmt.Errorf("contact sheet: decoded %d of %d source frames at their measured times", len(tiles), r.Frames)
	}
	if err := target.encode(file, drawTiles(tiles, labels, min(sheetColumns, len(tiles)))); err != nil {
		return nil, fmt.Errorf("contact sheet: %w", err)
	}
	return r, nil
}

// microseconds drops the noise that subtracting the first timestamp adds.
// ffprobe prints no finer than this.
func microseconds(seconds float64) float64 { return math.Round(seconds*1e6) / 1e6 }
