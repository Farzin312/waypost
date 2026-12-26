package video

import (
	"math"
	"slices"
)

const (
	pitchRate   = 16000
	pitchFrame  = pitchRate / 25 // 40 ms
	pitchHop    = pitchRate / 50
	pitchMinLag = pitchRate / 400 // highest voice considered, in Hz
	pitchMaxLag = pitchRate / 65  // lowest

	pitchVoiced   = 0.60 // self-similarity a voiced frame needs
	pitchOctave   = 0.90 // the shortest lag this close to the best one wins
	pitchLoudness = 0.10 // of the loudest frame; quieter ones are breath and room
	pitchFrames   = 10   // fewer voiced frames than this is no measurement
)

// medianPitch estimates the median fundamental frequency of one voice recording
// (mono, 16 kHz) by normalised autocorrelation. It returns 0 when too little of
// the recording is voiced, such as a whisper, an effect or silence.
func medianPitch(pcm []int16) float64 {
	const span = pitchFrame + pitchMaxLag + 1
	type frame struct{ loudness, hertz float64 }
	var frames []frame
	loudest := 0.0
	x := make([]float64, span)
	for start := 0; start+span <= len(pcm); start += pitchHop {
		mean := 0.0
		for i := range x {
			x[i] = float64(pcm[start+i])
			mean += x[i] / span
		}
		energy := 0.0
		for i := range x {
			x[i] -= mean
			if i < pitchFrame {
				energy += x[i] * x[i]
			}
		}
		f := frame{loudness: math.Sqrt(energy / pitchFrame)}
		if f.loudness > 1 {
			f.hertz = framePitch(x, energy)
		}
		loudest = max(loudest, f.loudness)
		frames = append(frames, f)
	}
	var voiced []float64
	for _, f := range frames {
		if f.hertz > 0 && f.loudness >= pitchLoudness*loudest {
			voiced = append(voiced, f.hertz)
		}
	}
	if len(voiced) < pitchFrames {
		return 0
	}
	return lowMedian(voiced)
}

func framePitch(x []float64, energy float64) float64 {
	var similarity [pitchMaxLag + 2]float64
	lagged := energy
	for lag := 1; lag < len(similarity); lag++ {
		lagged += x[lag+pitchFrame-1]*x[lag+pitchFrame-1] - x[lag-1]*x[lag-1]
		if lag < pitchMinLag-1 {
			continue
		}
		dot := 0.0
		for i, v := range x[:pitchFrame] {
			dot += v * x[lag+i]
		}
		if lagged > 0 {
			similarity[lag] = dot / math.Sqrt(energy*lagged)
		}
	}
	peak := func(lag int) bool {
		return similarity[lag] >= similarity[lag-1] && similarity[lag] >= similarity[lag+1]
	}
	best := 0.0
	for lag := pitchMinLag; lag <= pitchMaxLag; lag++ {
		if peak(lag) {
			best = max(best, similarity[lag])
		}
	}
	if best < pitchVoiced {
		return 0
	}
	// Every multiple of the true period also matches, so take the first good one.
	for lag := pitchMinLag; lag <= pitchMaxLag; lag++ {
		if !peak(lag) || similarity[lag] < pitchOctave*best {
			continue
		}
		before, centre, after := similarity[lag-1], similarity[lag], similarity[lag+1]
		offset := 0.0
		if curve := before - 2*centre + after; curve < 0 {
			offset = (before - after) / (2 * curve)
		}
		return pitchRate / (float64(lag) + offset)
	}
	return 0
}

// lowMedian takes the lower middle of an even count, always a measured value.
// With two takes the full distance between them counts, not half of it.
func lowMedian(values []float64) float64 {
	sorted := slices.Sorted(slices.Values(values))
	return sorted[(len(sorted)-1)/2]
}
