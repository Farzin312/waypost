package video

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
)

// FrameOptions applies to the original presentation frames. Resampling to a
// fixed rate would both hide short flashes and manufacture duplicate frames.
type FrameOptions struct {
	Seams, Cadence bool
	MaxDup         int
	Strip          string
	Holds          []Hold
	Jumps          []CutJump
	Edits          []float64
}

type frameSignal struct {
	at, mean, deviation float64
	mad, returnMAD      float64 // one and two frames apart
	bars                uint8
	jump                bool
}

const (
	frameWidth, frameHeight = 200, 100 // 6% is a whole number on both axes
	framePixels             = frameWidth * frameHeight
	frameLimit              = decodeSeconds * 120
	barMinMean              = 14 // darker frames cannot distinguish bars from picture
)

// frameTimes retains the presentation clock even for variable frame rates.
// Some containers only give the duration of the longest track.
func frameTimes(file *os.File, stream int, fps float64) ([]float64, float64, error) {
	return scanFrames(file, stream, fps, "", nil)
}

// scanFrames is frameTimes with more fields to read from each frame. check gets
// everything ffprobe printed after the timestamp.
func scanFrames(file *os.File, stream int, fps float64, fields string, check func(frame int, printed string) error) ([]float64, float64, error) {
	var times []float64
	var first, lastDuration float64
	args := []string{"-v", "error", "-protocol_whitelist", "fd", "-format_whitelist", videoDemuxers,
		"-enable_drefs", "0", "-use_absolute_path", "0", "-select_streams", strconv.Itoa(stream),
		"-show_entries", "frame=best_effort_timestamp_time,duration_time,pkt_duration_time" + fields,
		"-of", "compact=p=0", "-i", "fd:"}
	err := streamMedia(file, "ffprobe", "frame timing", args, func(out io.Reader) error {
		lines := bufio.NewScanner(out)
		for lines.Scan() {
			line := lines.Text()
			if !strings.HasPrefix(line, "best_effort_timestamp_time=") {
				continue // optional side data
			}
			value, rest, _ := strings.Cut(strings.TrimPrefix(line, "best_effort_timestamp_time="), "|")
			at, err := strconv.ParseFloat(value, 64)
			if err != nil || math.IsNaN(at) || math.IsInf(at, 0) {
				return errors.New("invalid video frame timestamp")
			}
			if len(times) == 0 {
				first = at
			}
			at -= first
			if n := len(times); n > 0 && at <= times[n-1] {
				return errors.New("video frame timestamps are not increasing")
			}
			if at >= decodeSeconds || len(times) >= frameLimit {
				return errors.New("video exceeds the four-hour or frame limit, check it in parts")
			}
			if check != nil {
				if err := check(len(times), rest); err != nil {
					return err
				}
			}
			times = append(times, at)
			lastDuration = frameDuration(rest)
		}
		return lines.Err()
	})
	if err != nil {
		return times, 0, err
	}
	if len(times) == 0 {
		return nil, 0, errors.New("ffprobe found no video frame timestamps")
	}
	if lastDuration <= 0 {
		lastDuration = 1 / fps
	}
	return times, times[len(times)-1] + lastDuration, nil
}

// Prefer the decoded frame duration regardless of field order. Older
// probes may only supply a packet duration or report one field as N/A.
func frameDuration(fields string) float64 {
	var packet float64
	for field := range strings.SplitSeq(fields, "|") {
		key, value, _ := strings.Cut(field, "=")
		if key != "duration_time" && key != "pkt_duration_time" {
			continue
		}
		if d, err := ParseDecimal(value); err == nil && d > 0 {
			if key == "duration_time" {
				return d
			}
			packet = d
		}
	}
	return packet
}

func analyseFrames(file *os.File, stream int, times []float64) ([]frameSignal, *int, error) {
	var count *int
	signals := make([]frameSignal, len(times))
	filter := fmt.Sprintf("scale=%d:%d:flags=area,format=rgb24", frameWidth, frameHeight)
	err := decodeMedia(file, "frames", videoDemuxers, stream, []string{"-vf", filter, "-fps_mode", "passthrough", "-f", "rawvideo"}, func(out io.Reader) error {
		decoded := 0
		count = &decoded
		var ring [3][framePixels * 3]byte
		// Count complete pictures even when the two tools disagree. Extra
		// frames have no timestamp, so only measure the ones we can align.
		for decoded <= frameLimit {
			i := decoded
			cur := ring[i%3][:]
			_, err := io.ReadFull(out, cur)
			if err == io.EOF && i >= len(times) {
				break
			}
			if err != nil {
				return fmt.Errorf("incomplete video decode: read %d of %d timestamped frames: %w", i, len(times), err)
			}
			decoded++
			if i < len(times) {
				signals[i] = measureFrame(times[i], cur, ring[(i+2)%3][:], ring[(i+1)%3][:])
			}
		}
		if decoded != len(times) {
			return fmt.Errorf("decoded %d frames for %d timestamps", decoded, len(times))
		}
		return nil
	})
	signals[0].mad, signals[0].jump = 0, false
	return signals, count, err
}

func measureFrame(at float64, cur, prev, older []byte) frameSignal {
	var sum, squared, prevSum, prevSquared, product float64
	var edges [4]float64
	var delta, back int
	for i, v := range cur {
		delta += absDiff(v, prev[i])
		back += absDiff(v, older[i])
	}
	luma := func(rgb []byte) float64 {
		return (54*float64(rgb[0]) + 183*float64(rgb[1]) + 19*float64(rgb[2])) / 256
	}
	for i := range framePixels {
		y, old := luma(cur[3*i:]), luma(prev[3*i:])
		sum += y
		squared += y * y
		prevSum += old
		prevSquared += old * old
		product += old * y
		x, row := i%frameWidth, i/frameWidth
		if row < 6 {
			edges[0] += y
		}
		if row >= frameHeight-6 {
			edges[1] += y
		}
		if x < 12 {
			edges[2] += y
		}
		if x >= frameWidth-12 {
			edges[3] += y
		}
	}
	s := frameSignal{at: at, mean: sum / framePixels, mad: float64(delta) / float64(len(cur)), returnMAD: float64(back) / float64(len(cur))}
	s.deviation = math.Sqrt(max(0, squared/framePixels-s.mean*s.mean))
	oldMean := prevSum / framePixels
	oldDev := math.Sqrt(max(0, prevSquared/framePixels-oldMean*oldMean))
	// A large colour change can cut between flat cards. For textured shots
	// also compare structure after removing exposure and contrast.
	different := (s.deviation < cutFlat) != (oldDev < cutFlat)
	if min(s.deviation, oldDev) >= cutFlat {
		different = product/framePixels-s.mean*oldMean < (1-cutStructure)*s.deviation*oldDev
	}
	s.jump = s.mad > cutLoudChange || s.mad > cutPictureChange && different
	if s.mean > barMinMean {
		const limit = barMinMean * framePixels * 6 / 100
		if max(edges[0], edges[1]) <= limit {
			s.bars |= 1
		}
		if max(edges[2], edges[3]) <= limit {
			s.bars |= 2
		}
	}
	return s
}

func (s frameSignal) extreme() string {
	switch {
	case s.mean >= 242 && s.deviation <= 18:
		return "white"
	case s.mean <= 12 && s.deviation <= 12:
		return "black"
	}
	return ""
}

func held(holds []Hold, start, end float64) bool {
	for _, h := range holds {
		if h.Start <= start+1e-6 && h.End >= end-1e-6 {
			return true
		}
	}
	return false
}

func (r *Report) runFrames(file *os.File, stream int, times []float64, duration float64, o FrameOptions, target *sheetTarget) (failures []error) {
	s, decoded, err := analyseFrames(file, stream, times)
	r.FrameCounts.Decoded = decoded
	if err != nil {
		return []error{err}
	}
	if o.Cadence {
		r.Cadence = judgeCadence(s, r.FPS, duration, o)
		failures = append(failures, storyFailure("cadence", r.Cadence.Problems))
	}
	if o.Seams || target != nil {
		var hard []float64
		if r.Cuts != nil {
			hard = r.Cuts.HardCuts
		}
		seams := judgeSeams(s, o, hard)
		if o.Seams {
			r.Seams = seams
			failures = append(failures, storyFailure("seams", seams.Problems))
		}
		r.DeclaredEdits, err = resolveEdits(o.Edits, times, seams.HardCuts)
		if err != nil {
			return append(failures, err)
		}
		if target != nil {
			strip := planStrip(o.Strip, seams, duration, r.DeclaredEdits, times)
			if err := target.writeStrip(file, stream, times, strip); err != nil {
				failures = append(failures, fmt.Errorf("seam strip: %w", err))
			} else {
				r.Strip = strip
			}
		}
	}
	return failures
}
