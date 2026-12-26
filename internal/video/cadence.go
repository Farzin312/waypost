package video

import (
	"fmt"
	"math"
)

type CadenceReport struct {
	Status   string       `json:"status"`
	Frames   int          `json:"frames"`
	MaxDup   int          `json:"max_dup_frames"`
	Faults   []FrameFault `json:"faults"`
	Problems []string     `json:"problems"`
}

func judgeCadence(s []frameSignal, fps, duration float64, o FrameOptions) *CadenceReport {
	r := &CadenceReport{Frames: len(s), MaxDup: o.MaxDup, Faults: []FrameFault{}, Problems: []string{}}
	if r.MaxDup == 0 {
		r.MaxDup = 4
		if fps >= 29.97 {
			r.MaxDup = 3
		}
	}
	at := func(i int) float64 {
		if i == len(s) {
			return duration
		}
		return s[i].at
	}
	add := func(kind string, i, j int) {
		r.Faults = append(r.Faults, FrameFault{kind, at(i), j - i})
		r.Problems = append(r.Problems, fmt.Sprintf("%.3fs: %s (%d frames)", at(i), kind, j-i))
	}

	// A uniform fade can pass through near-black. Dead frames are solid.
	dead := func(i int) string {
		if at(i) < 0.5 || at(i) >= duration-0.5 || s[i].deviation > 2 || held(o.Holds, at(i), at(i+1)) {
			return ""
		}
		return s[i].extreme()
	}
	for i := 0; i < len(s); i++ {
		colour := dead(i)
		if colour == "" {
			continue
		}
		j := i + 1
		for j < len(s) && dead(j) == colour {
			j++
		}
		add("dead "+colour+" frame", i, j)
		i = j - 1
	}

	// Count the first picture as part of the run. A frozen opening or ending
	// has only one moving neighbour and belongs to the motion check.
	for i := 1; i < len(s); i++ {
		if s[i].mad < 0.5 {
			continue
		}
		j := i + 1
		for j < len(s) && s[j].mad < 0.5 {
			j++
		}
		// A static shot between two cuts has no moving neighbours.
		if j < len(s) && j-i >= r.MaxDup && !(s[i].jump && s[j].jump) && !held(o.Holds, at(i), at(j)) {
			add("duplicate-frame stutter", i, j)
		}
		i = j - 1
	}

	// Follow each signal separately. Alternating large and small steps in
	// forward motion are common in animation on twos. Require an actual
	// reversal in light, contrast or pixels, sustained for half a second.
	for i := 2; i < len(s); i++ {
		mask := reversals(s[i-2], s[i-1], s[i])
		if mask == 0 {
			continue
		}
		j := i + 1
		for j < len(s) {
			next := mask & reversals(s[j-2], s[j-1], s[j])
			if next == 0 {
				break
			}
			mask = next
			j++
		}
		if j-i >= 4 && at(j)-at(i-2) >= 0.5-1e-6 {
			add("flicker / texture boil", i-2, j)
		}
		i = j - 1
	}
	r.Status = storyStatus(r.Problems)
	return r
}

func reversals(a, b, c frameSignal) uint8 {
	alternates := func(x, y, z float64) bool {
		return (y-x)*(z-y) < 0 && math.Min(math.Abs(y-x), math.Abs(z-y)) >= 4
	}
	var mask uint8
	if alternates(a.mean, b.mean, c.mean) {
		mask |= 1
	}
	if alternates(a.deviation, b.deviation, c.deviation) {
		mask |= 2
	}
	// Equal-energy alternating textures can leave both global statistics fixed.
	if min(b.mad, c.mad) >= 3 && c.returnMAD < 0.45*min(b.mad, c.mad) {
		mask |= 4
	}
	return mask
}
