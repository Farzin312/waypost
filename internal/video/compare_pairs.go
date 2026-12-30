package video

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
)

// FramePick names one frame of the candidate, counted from 0 in the order the
// frames are shown.
type FramePick struct {
	Index int
	Last  bool // the last decoded frame, whatever the container says
}

// ParseFramePick reads first, last or a frame number.
func ParseFramePick(value string) (*FramePick, error) {
	switch value {
	case "first":
		return &FramePick{}, nil
	case "last":
		return &FramePick{Last: true}, nil
	}
	n, err := strconv.ParseUint(value, 10, 31)
	if err != nil {
		return nil, errors.New("expected first, last or a whole frame number counted from 0")
	}
	return &FramePick{Index: int(n)}, nil
}

// clockNoise absorbs only floating-point subtraction noise when shifting
// presentation timestamps to start at 0, without admitting future frames or
// requests past the measured end of the video.
const clockNoise = 0.5e-6

func (r *CompareReport) pair(ref, cand *comparedInput, options CompareOptions) error {
	switch r.Mode {
	case "still-still":
		r.Pairs = append(r.Pairs, ComparedPair{})
		return nil
	case "still-video":
		index := options.Frame.Index
		if options.Frame.Last {
			index = len(cand.times) - 1
		}
		if index < 0 || index >= len(cand.times) {
			return fmt.Errorf("--frame %d goes past the end, the last frame is %d", index, len(cand.times)-1)
		}
		r.Pairs = append(r.Pairs, ComparedPair{CandIndex: index, CandTime: microseconds(cand.times[index])})
		return nil
	}

	end := min(ref.duration, cand.duration)
	at, err := compareTimes(options.At, ref, cand)
	if err != nil {
		return err
	}
	for _, target := range at {
		p := ComparedPair{Target: new(microseconds(target)), RefIndex: frameOnScreen(ref.times, target, end), CandIndex: frameOnScreen(cand.times, target, end)}
		p.RefTime, p.CandTime = microseconds(ref.times[p.RefIndex]), microseconds(cand.times[p.CandIndex])
		// A short clip has fewer frames than rows. Keep a repeat that was asked for.
		if n := len(r.Pairs); len(options.At) == 0 && n > 0 && r.Pairs[n-1].RefIndex == p.RefIndex && r.Pairs[n-1].CandIndex == p.CandIndex {
			continue
		}
		r.Pairs = append(r.Pairs, p)
	}
	return nil
}

// compareTimes returns the requested times in order, or evenly spaced ones from
// the start to the end of the span that both videos cover.
func compareTimes(requested []float64, ref, cand *comparedInput) ([]float64, error) {
	if len(requested) == 0 {
		end := min(ref.duration, cand.duration)
		at := make([]float64, comparePairs)
		for i := range at {
			at[i] = end * float64(i) / (comparePairs - 1)
		}
		return at, nil
	}
	at := slices.Clone(requested)
	slices.Sort(at)
	at = slices.Compact(at)
	if len(at) > MaxComparePairs {
		return nil, fmt.Errorf("--at accepts at most %d distinct times", MaxComparePairs)
	}
	for _, t := range at {
		if math.IsNaN(t) || t < 0 {
			return nil, errors.New("--at needs times of 0 or later")
		}
		for _, in := range []*comparedInput{ref, cand} {
			if t > in.duration+clockNoise {
				return nil, fmt.Errorf("--at %g is past the end of the %s at %gs", t, in.name, microseconds(in.duration))
			}
		}
	}
	return at, nil
}

// frameOnScreen returns the frame shown at a time. At the end of the shared span
// that is the last frame that starts before it. Otherwise the longer video would
// show the next frame, and two equal takes would look one frame apart.
func frameOnScreen(times []float64, at, end float64) int {
	atEnd := at >= end-clockNoise
	if atEnd {
		i := sort.Search(len(times), func(i int) bool { return times[i] >= end-clockNoise }) - 1
		return max(0, i)
	}
	i := sort.Search(len(times), func(i int) bool { return times[i] > at+clockNoise }) - 1
	return max(0, i)
}
