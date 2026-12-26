package cli

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
)

const (
	cutWidth, cutHeight = 64, 36
	cutPixels           = cutWidth * cutHeight

	// A hard cut changes the picture and its palette within one sample and stands
	// out from the samples around it. Fast motion keeps the palette. Fades and
	// whip pans change several samples in a row.
	cutPictureChange = 25.0
	cutPaletteChange = 0.40
	cutIsolation     = 2.0

	cutDark   = 70.0  // mean luma below this is a dark shot
	cutBright = 110.0 // and above this a bright one
	cutBlack  = 16.0  // no pixel above this: a fade or a card, not a night scene
	cutSettle = 15.0  // luma change between two samples that hold a brightness
	cutReach  = 0.75  // seconds between a declared jump and the measured one
)

type cutOptions struct {
	maxFlips int
	jumps    []cutJump
}

type cutShot struct {
	Start  float64 `json:"start_seconds"`
	End    float64 `json:"end_seconds"`
	Band   string  `json:"band"`
	Luma   float64 `json:"luma"`
	Warmth float64 `json:"warmth"` // mean red minus blue, -255 to 255
}

type cutFlip struct {
	At     float64 `json:"at_seconds"`
	From   string  `json:"from"`
	To     string  `json:"to"`
	Kind   string  `json:"kind"` // cut or gradual
	Reason string  `json:"declared_reason,omitempty"`
}

type cutReport struct {
	Status     string    `json:"status"`
	HardCuts   []float64 `json:"hard_cuts_seconds"`
	Shots      []cutShot `json:"shots"`
	Flips      []cutFlip `json:"polarity_flips"`
	Undeclared int       `json:"undeclared_flips"`
	MaxFlips   int       `json:"max_polarity_flips"`
	Problems   []string  `json:"problems"`
}

func (r *cutReport) String() string {
	return fmt.Sprintf("hard_cuts=%d polarity_flips=%d undeclared=%d max=%d", len(r.HardCuts), len(r.Flips), r.Undeclared, r.MaxFlips)
}

type cutSample struct {
	luma, warmth     float64
	picture, palette float64 // change since the previous sample
	black            bool
}

func (s cutSample) band() string {
	switch {
	case s.black:
		return "black"
	case s.luma < cutDark:
		return "dark"
	case s.luma > cutBright:
		return "bright"
	}
	return "mid"
}

func checkCuts(file *os.File, stream int, options cutOptions) (*cutReport, error) {
	var samples []cutSample
	err := decodeMedia(file, "cuts", videoDemuxers, stream, []string{
		"-vf", fmt.Sprintf("fps=%d,scale=%d:%d:flags=area,format=rgb24", motionFPS, cutWidth, cutHeight),
		"-f", "rawvideo"}, func(r io.Reader) (err error) {
		samples, err = sampleCuts(r)
		return err
	})
	if err != nil {
		return nil, err
	}
	r := judgeCuts(samples, options)
	return r, storyFailure("cuts", r.Problems)
}

func sampleCuts(r io.Reader) ([]cutSample, error) {
	prev, cur := make([]byte, cutPixels*3), make([]byte, cutPixels*3)
	var prevPalette [64]int
	var samples []cutSample
	for {
		_, err := io.ReadFull(r, cur)
		if err == io.EOF {
			if len(samples) == 0 {
				return nil, errors.New("ffmpeg decoded no complete video frame")
			}
			return samples, nil
		}
		if err != nil {
			return nil, fmt.Errorf("incomplete decoded frame: %w", err)
		}
		if len(samples) == motionMaxPairs {
			return nil, errors.New("video is longer than the four-hour limit; check it in parts")
		}
		s := cutSample{black: true}
		var palette [64]int
		for i := 0; i < len(cur); i += 3 {
			red, green, blue := cur[i], cur[i+1], cur[i+2]
			luma := 0.2126*float64(red) + 0.7152*float64(green) + 0.0722*float64(blue)
			s.luma += luma / cutPixels
			s.warmth += (float64(red) - float64(blue)) / cutPixels
			s.black = s.black && luma <= cutBlack
			palette[red>>6<<4|green>>6<<2|blue>>6]++
		}
		if len(samples) > 0 {
			picture, colours := 0, 0
			for i, p := range cur {
				picture += absDiff(p, prev[i])
			}
			for i, n := range palette {
				colours += max(n-prevPalette[i], 0)
			}
			s.picture = float64(picture) / float64(len(cur))
			s.palette = float64(colours) / cutPixels
		}
		samples = append(samples, s)
		prev, cur, prevPalette = cur, prev, palette
	}
}

func isCut(samples []cutSample, i int) bool {
	s := samples[i]
	if s.picture <= cutPictureChange || s.palette <= cutPaletteChange {
		return false
	}
	return s.picture > cutIsolation*samples[i-1].picture && (i+1 == len(samples) || s.picture > cutIsolation*samples[i+1].picture)
}

func judgeCuts(samples []cutSample, options cutOptions) *cutReport {
	r := &cutReport{MaxFlips: options.maxFlips, HardCuts: []float64{}, Flips: []cutFlip{}, Problems: []string{}}
	at := func(i int) float64 { return float64(i) * motionStep }

	starts := map[int]bool{0: true}
	for i := range samples {
		if isCut(samples, i) {
			r.HardCuts, starts[i] = append(r.HardCuts, at(i)), true
		}
	}

	// Walk the brightness that holds. Mid tones and black neither start nor end a
	// flip, so day, dusk, night is one and a fade through black is none.
	held, heldEnd := "", 0
	for i := 0; i < len(samples); {
		// One sample is a flash, and a fade passes through dark without staying.
		band, end, settled := samples[i].band(), i+1, false
		for end < len(samples) && samples[end].band() == band {
			settled = settled || math.Abs(samples[end].luma-samples[end-1].luma) < cutSettle
			end++
		}
		if (band == "dark" || band == "bright") && settled {
			if held != "" && held != band {
				flip := cutFlip{At: at(i), From: held, To: band, Kind: "gradual"}
				for j := heldEnd; j <= i; j++ {
					if isCut(samples, j) {
						flip.At, flip.Kind = at(j), "cut"
					}
				}
				if flip.Kind == "gradual" {
					starts[i] = true
				}
				r.Flips = append(r.Flips, flip)
			}
			held, heldEnd = band, end
		}
		i = end
	}

	r.declare(options.jumps)

	for i := 0; i < len(samples); {
		end := i + 1
		for end < len(samples) && !starts[end] {
			end++
		}
		mean := cutSample{black: true}
		for _, s := range samples[i:end] {
			mean.luma += s.luma / float64(end-i)
			mean.warmth += s.warmth / float64(end-i)
			mean.black = mean.black && s.black
		}
		r.Shots = append(r.Shots, cutShot{at(i), at(end), mean.band(), mean.luma, mean.warmth})
		i = end
	}

	if r.Undeclared > r.MaxFlips {
		for _, f := range r.Flips {
			if f.Reason == "" {
				r.Problems = append(r.Problems, fmt.Sprintf("%.1fs: %s to %s (%s), %d undeclared flips where %d is accepted; bridge the light across shots, reorder them, or declare --allow-cut-jump %.1f:REASON", f.At, f.From, f.To, f.Kind, r.Undeclared, r.MaxFlips, f.At))
			}
		}
	}
	r.Status = storyStatus(r.Problems)
	return r
}

// declare gives each declared jump to the nearest flip that has none, closest
// pair first. One declaration explains one flip.
func (r *cutReport) declare(jumps []cutJump) {
	type pair struct {
		apart      float64
		jump, flip int
	}
	var pairs []pair
	for j, jump := range jumps {
		for f, flip := range r.Flips {
			if apart := math.Abs(jump.At - flip.At); apart <= cutReach {
				pairs = append(pairs, pair{apart, j, f})
			}
		}
	}
	slices.SortStableFunc(pairs, func(a, b pair) int { return cmp.Compare(a.apart, b.apart) })
	used := make(map[int]bool)
	for _, p := range pairs {
		if flip := &r.Flips[p.flip]; !used[p.jump] && flip.Reason == "" {
			used[p.jump], flip.Reason = true, jumps[p.jump].Reason
		}
	}
	r.Undeclared = 0
	for _, flip := range r.Flips {
		if flip.Reason == "" {
			r.Undeclared++
		}
	}
}
