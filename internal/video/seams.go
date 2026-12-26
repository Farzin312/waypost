package video

import (
	"cmp"
	"fmt"
	"math"
	"slices"
)

// FrameFault identifies the first affected frame on the presentation clock.
type FrameFault struct {
	Kind   string  `json:"kind"`
	At     float64 `json:"at_seconds"`
	Frames int     `json:"frames"`
}

type SeamReport struct {
	Status   string       `json:"status"`
	HardCuts []float64    `json:"hard_cuts_seconds"`
	Faults   []FrameFault `json:"faults"`
	Problems []string     `json:"problems"`
}

// isolated accepts a single edge or two edges around a trim remnant. Compare
// both to local motion, leaving the other edge out of the background estimate.
func isolated(s []frameSignal, a, b int) bool {
	limit := min(s[a].mad, s[b].mad) / cutIsolation
	for i := a - 1; i > 0 && s[a].at-s[i].at <= 0.2; i-- {
		if s[i].mad >= limit {
			return false
		}
	}
	for i := a + 1; i < len(s) && s[i].at-s[b].at <= 0.2; i++ {
		if i != b && s[i].mad >= limit {
			return false
		}
	}
	return true
}

func judgeSeams(s []frameSignal, o FrameOptions, legacy []float64) *SeamReport {
	r := &SeamReport{HardCuts: []float64{}, Faults: []FrameFault{}, Problems: []string{}}
	// A flash is one fault, even when both its edges also look like cuts.
	flashEdges := make([]bool, len(s))
	for i := 1; i < len(s); i++ {
		colour := s[i].extreme()
		if colour == "" || s[i-1].extreme() != "" {
			continue
		}
		j := i + 1
		for j < len(s) && s[j].extreme() == colour {
			j++
		}
		if j == len(s) || j-i > 3 || s[j].extreme() != "" ||
			math.Abs(s[i-1].mean-s[i].mean) < 40 || math.Abs(s[j].mean-s[j-1].mean) < 40 {
			continue
		}
		flashEdges[i], flashEdges[j] = true, true
		if !held(o.Holds, s[i].at, s[j].at) {
			r.Faults = append(r.Faults, FrameFault{colour + " flash", s[i].at, j - i})
		}
	}

	hard := make([]bool, len(s))
	last := -1
	for i := 1; i < len(s); i++ {
		if flashEdges[i] {
			last = -1
			continue
		}
		a, b := s[i-1], s[i]
		barChange := a.bars ^ b.bars
		if barChange != 0 && a.mean > barMinMean && b.mean > barMinMean &&
			a.extreme() == "" && b.extreme() == "" && b.mad >= 1 && isolated(s, i, i) {
			hard[i] = true
			for bit, name := range []string{"letterbox", "pillarbox"} {
				if barChange&(1<<bit) != 0 {
					r.Faults = append(r.Faults, FrameFault{name + " bar jump", b.at, 1})
				}
			}
		}
		if !b.jump {
			continue
		}
		if isolated(s, i, i) {
			hard[i] = true
		}
		if last > 0 && b.at-s[last].at <= 0.2 && isolated(s, last, i) {
			hard[last], hard[i] = true, true
			if b.at-s[last].at < 0.15-1e-6 {
				r.Faults = append(r.Faults, FrameFault{"orphan trim sliver", s[last].at, i - last})
			}
		}
		last = i
	}
	for i, cut := range hard {
		if cut {
			r.HardCuts = append(r.HardCuts, s[i].at)
		}
	}
	// Match a 24 fps cut to its source edge, retaining cuts that only the
	// existing shot detector found.
	for _, at := range legacy {
		i, _ := slices.BinarySearch(r.HardCuts, at)
		if i > 0 && at-r.HardCuts[i-1] <= 1.0/cutFPS || i < len(r.HardCuts) && r.HardCuts[i]-at <= 1.0/cutFPS {
			continue
		}
		r.HardCuts = slices.Insert(r.HardCuts, i, at)
	}
	slices.SortStableFunc(r.Faults, func(a, b FrameFault) int { return cmp.Compare(a.At, b.At) })
	for _, jump := range o.Jumps {
		nearest, limit := -1, cutReach
		for i, f := range r.Faults {
			if f.Kind == "letterbox bar jump" || f.Kind == "pillarbox bar jump" {
				continue
			}
			if gap := math.Abs(f.At - jump.At); gap <= limit {
				nearest, limit = i, gap
			}
		}
		if nearest >= 0 {
			r.Faults = slices.Delete(r.Faults, nearest, nearest+1)
		}
	}
	for _, f := range r.Faults {
		r.Problems = append(r.Problems, fmt.Sprintf("%.3fs: %s (%d frames)", f.At, f.Kind, f.Frames))
	}
	r.Status = storyStatus(r.Problems)
	return r
}
