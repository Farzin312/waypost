package video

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

	// Cuts are found at film speed, because two shots half a second apart look
	// like one whip pan at a slower rate. Brightness has its own decode at the
	// motion rate: which half second a frame falls in decides whether a film passes.
	cutFPS = 24

	// A hard cut changes the picture between two samples and stands out from the
	// samples around it. Fast motion and whip pans change several in a row.
	// Structure is what is left without brightness and contrast, so two night
	// shots differ as clearly as day and night.
	cutPictureChange = 6.0
	cutStructure     = 0.5
	cutLoudChange    = 25.0 // plain pictures have no structure: a loud change of
	cutPaletteChange = 0.40 // palette counts too
	cutIsolation     = 2.0
	cutNear          = cutFPS / 4 // samples on each side that must be calmer
	cutReturn        = cutFPS / 2 // a picture back within this was a flash
	cutFlat          = 2.0        // luma deviation of a picture without structure

	// Halfway through a dissolve the picture is the average of both shots.
	// Movement never is.
	cutBlendError = 0.20

	cutDark   = 70.0  // mean luma below this is a dark shot
	cutBright = 110.0 // and above this a bright one
	cutBlack  = 16.0  // no pixel above this: a fade or a card, not a night scene
	cutSettle = 15.0  // luma change between two samples that hold a brightness
	cutReach  = 0.75  // seconds between a declared jump and the measured one
)

// CutJump is a flip between bright and dark that the caller planned.
type CutJump struct {
	At     float64 `json:"at_seconds"`
	Reason string  `json:"reason"`
}

// CutOptions sets how many undeclared flips a film may have.
type CutOptions struct {
	MaxFlips int
	Jumps    []CutJump
}

// CutShot is the stretch between two hard cuts.
type CutShot struct {
	Start  float64 `json:"start_seconds"`
	End    float64 `json:"end_seconds"`
	Band   string  `json:"band"`
	Luma   float64 `json:"luma"`
	Warmth float64 `json:"warmth"` // mean red minus blue, -255 to 255
}

// CutFlip is one change between a bright and a dark shot.
type CutFlip struct {
	At     float64 `json:"at_seconds"`
	From   string  `json:"from"`
	To     string  `json:"to"`
	Kind   string  `json:"kind"` // cut or gradual
	Reason string  `json:"declared_reason,omitempty"`
}

// CutReport lists the cuts, shots and flips of a film.
type CutReport struct {
	Status     string    `json:"status"`
	HardCuts   []float64 `json:"hard_cuts_seconds"`
	Dissolves  []float64 `json:"likely_dissolves_seconds"` // for information, never a failure
	Shots      []CutShot `json:"shots"`
	Flips      []CutFlip `json:"polarity_flips"`
	Undeclared int       `json:"undeclared_flips"`
	MaxFlips   int       `json:"max_polarity_flips"`
	Problems   []string  `json:"problems"`
}

func (r *CutReport) String() string {
	return fmt.Sprintf("hard_cuts=%d likely_dissolves=%d polarity_flips=%d undeclared=%d max=%d", len(r.HardCuts), len(r.Dissolves), len(r.Flips), r.Undeclared, r.MaxFlips)
}

type cutSample struct {
	luma, warmth                float64
	picture, palette, structure float64 // change since the previous sample
	black, flash, blend         bool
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

func checkCuts(file *os.File, stream int, options CutOptions) (*CutReport, error) {
	decode := func(fps int) (samples []cutSample, err error) {
		err = decodeMedia(file, "cuts", videoDemuxers, stream, []string{
			"-vf", fmt.Sprintf("fps=%d,scale=%d:%d:flags=area,format=rgb24", fps, cutWidth, cutHeight),
			"-f", "rawvideo"}, func(r io.Reader) (err error) {
			samples, err = sampleCuts(r, decodeSeconds*fps)
			return err
		})
		return samples, err
	}
	light, err := decode(motionFPS)
	if err != nil {
		return nil, err
	}
	film, err := decode(cutFPS)
	if err != nil {
		return nil, err
	}
	r := judgeCuts(light, options)
	r.findShots(film)
	return r, storyFailure("cuts", r.Problems)
}

// cutFrame is one small picture with what every comparison needs.
type cutFrame struct {
	rgb       [cutPixels * 3]byte
	luma      [cutPixels]float64 // without its mean
	deviation float64
	palette   [64]int
}

func (f *cutFrame) measure() cutSample {
	s := cutSample{black: true}
	f.palette = [64]int{}
	for i := range f.luma {
		red, green, blue := f.rgb[i*3], f.rgb[i*3+1], f.rgb[i*3+2]
		luma := 0.2126*float64(red) + 0.7152*float64(green) + 0.0722*float64(blue)
		f.luma[i] = luma
		s.luma += luma / cutPixels
		s.warmth += (float64(red) - float64(blue)) / cutPixels
		s.black = s.black && luma <= cutBlack
		f.palette[red>>6<<4|green>>6<<2|blue>>6]++
	}
	variance := 0.0
	for i := range f.luma {
		f.luma[i] -= s.luma
		variance += f.luma[i] * f.luma[i] / cutPixels
	}
	f.deviation = math.Sqrt(variance)
	return s
}

// picture is the mean change of a channel, 0 to 255.
func (f *cutFrame) picture(g *cutFrame) float64 {
	sum := 0
	for i, p := range f.rgb {
		sum += absDiff(p, g.rgb[i])
	}
	return float64(sum) / float64(len(f.rgb))
}

// structure is 0 for the same picture at any exposure and about 1 for an
// unrelated one.
func (f *cutFrame) structure(g *cutFrame) float64 {
	if f.deviation < cutFlat || g.deviation < cutFlat {
		if f.deviation < cutFlat && g.deviation < cutFlat {
			return 0
		}
		return 1
	}
	sum := 0.0
	for i, p := range f.luma {
		sum += p * g.luma[i]
	}
	return 1 - sum/cutPixels/(f.deviation*g.deviation)
}

// blends reports whether f is the average of two unrelated pictures. A
// fade has a plain picture at one end.
func (f *cutFrame) blends(from, to *cutFrame) bool {
	apart := from.picture(to)
	if apart <= cutPictureChange || from.deviation < cutFlat || to.deviation < cutFlat || from.structure(to) <= cutStructure {
		return false
	}
	off := 0.0
	for i, p := range f.rgb {
		off += math.Abs(float64(p) - (float64(from.rgb[i])+float64(to.rgb[i]))/2)
	}
	return off/float64(len(f.rgb)) < cutBlendError*apart
}

func sampleCuts(r io.Reader, most int) ([]cutSample, error) {
	var recent [2*cutFPS + 1]cutFrame
	var samples []cutSample
	for {
		n := len(samples)
		frame := func(i int) *cutFrame { return &recent[i%len(recent)] }
		cur := frame(n)
		_, err := io.ReadFull(r, cur.rgb[:])
		if err == io.EOF {
			if n == 0 {
				return nil, errors.New("ffmpeg decoded no complete video frame")
			}
			return samples, nil
		}
		if err != nil {
			return nil, fmt.Errorf("incomplete decoded frame: %w", err)
		}
		if n == most {
			return nil, errors.New("video is longer than the four-hour limit; check it in parts")
		}
		s := cur.measure()
		if n > 0 {
			prev, colours := frame(n-1), 0
			for i, count := range cur.palette {
				colours += max(count-prev.palette[i], 0)
			}
			s.picture, s.structure = cur.picture(prev), cur.structure(prev)
			s.palette = float64(colours) / cutPixels
		}
		samples = append(samples, s)

		// A picture that comes back was only interrupted.
		peak := 0.0
		for i := n - 1; i >= max(0, n-cutReturn); i-- {
			if samples[i+1].jumps() {
				peak = max(peak, samples[i+1].picture)
			}
			if peak > 0 && cur.picture(frame(i))*cutIsolation < peak && cur.structure(frame(i)) < cutStructure {
				for j := i + 1; j <= n; j++ {
					samples[j].flash = true
				}
			}
		}
		for _, width := range []int{cutFPS / 2, cutFPS, 2 * cutFPS} {
			if middle := n - width/2; n >= width && frame(middle).blends(frame(n-width), cur) {
				samples[middle].blend = true
			}
		}
	}
}

func (s cutSample) loud() bool {
	return s.picture > cutLoudChange && s.palette > cutPaletteChange
}

func (s cutSample) jumps() bool {
	return s.loud() || s.picture > cutPictureChange && s.structure > cutStructure
}

// isHardCut judges samples at film speed.
func isHardCut(samples []cutSample, i int) bool {
	s := samples[i]
	if s.flash || !s.jumps() || i < cutNear || len(samples)-i < cutNear {
		return false // a stray frame at either end is no shot
	}
	for j := i - cutNear; j <= min(len(samples)-1, i+cutNear); j++ {
		if j != i && s.picture <= cutIsolation*samples[j].picture {
			return false
		}
	}
	return true
}

// dissolves gives the middle of each stretch that reads as a blend.
func dissolves(samples []cutSample) []int {
	middles := []int{}
	for i := 0; i < len(samples); i++ {
		if !samples[i].blend {
			continue
		}
		last := i
		for j := i; j < len(samples) && j <= last+cutReturn; j++ {
			if samples[j].blend {
				last = j
			}
		}
		middles = append(middles, (i+last)/2)
		i = last
	}
	return middles
}

// isLoudCut judges samples at the motion rate, for the time and kind of a flip.
func isLoudCut(samples []cutSample, i int) bool {
	s := samples[i]
	return s.loud() && s.picture > cutIsolation*samples[i-1].picture && (i+1 == len(samples) || s.picture > cutIsolation*samples[i+1].picture)
}

// judgeCuts finds the brightness flips in samples at the motion rate. They alone
// decide whether a film passes.
func judgeCuts(samples []cutSample, options CutOptions) *CutReport {
	r := &CutReport{MaxFlips: options.MaxFlips, HardCuts: []float64{}, Dissolves: []float64{}, Flips: []CutFlip{}, Problems: []string{}}
	at := func(i int) float64 { return float64(i) * motionStep }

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
				flip := CutFlip{At: at(i), From: held, To: band, Kind: "gradual"}
				for j := heldEnd; j <= i; j++ {
					if isLoudCut(samples, j) {
						flip.At, flip.Kind = at(j), "cut"
					}
				}
				r.Flips = append(r.Flips, flip)
			}
			held, heldEnd = band, end
		}
		i = end
	}

	r.declare(options.Jumps)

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

// findShots adds what samples at film speed show. A flip without a hard cut
// starts a shot too.
func (r *CutReport) findShots(samples []cutSample) {
	at := func(i int) float64 { return math.Round(float64(i)/cutFPS*1000) / 1000 }
	starts := map[int]bool{0: true}
	for i := range samples {
		if isHardCut(samples, i) {
			r.HardCuts, starts[i] = append(r.HardCuts, at(i)), true
		}
	}
	for _, i := range dissolves(samples) {
		r.Dissolves = append(r.Dissolves, at(i))
	}
	for _, flip := range r.Flips {
		if !slices.ContainsFunc(r.HardCuts, func(cut float64) bool { return math.Abs(cut-flip.At) <= cutReach }) {
			starts[int(flip.At*cutFPS)] = true
		}
	}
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
		r.Shots = append(r.Shots, CutShot{at(i), at(end), mean.band(), mean.luma, mean.warmth})
		i = end
	}
}

// declare gives each declared jump to the nearest flip that has none, closest
// pair first. One declaration explains one flip.
func (r *CutReport) declare(jumps []CutJump) {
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
