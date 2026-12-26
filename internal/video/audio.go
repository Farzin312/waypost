package video

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
)

const (
	audioRate    = 48000
	audioChunk   = 0.025 // finest slice, used to tell a step from a ramp
	audioWindow  = 10    // chunks in one 0.25 s window
	audioOpening = 6     // chunks in the 0.15 s opening

	audioMaxStep   = 14.0  // dB between neighbouring 0.25 s windows
	audioColdStart = -14.0 // dBFS
	audioInaudible = -60.0 // quieter levels count as this, so dither is not a cliff
	audioLeadIn    = -50.0 // the opening starts at the first chunk above this
	audioSilent    = -70.0 // below any room tone or tail: the track has stopped
	audioFloor     = -120.0
	audioRampStep  = 0.35 // most of the level change a ramp may cover in 50 ms
)

// AudioOptions names the sound to judge and its declared silences.
type AudioOptions struct {
	Path string
	Hits []Hold
}

// AudioStep is one abrupt change of level.
type AudioStep struct {
	Kind   string  `json:"kind"` // step, or silence when the track stops and later returns
	At     float64 `json:"at_seconds"`
	From   float64 `json:"from_dbfs"`
	To     float64 `json:"to_dbfs"`
	Change float64 `json:"change_db"`
}

// AudioReport lists the abrupt level changes of one track.
type AudioReport struct {
	Status    string      `json:"status"`
	Source    string      `json:"source"`
	Duration  float64     `json:"duration_seconds"`
	MaxStep   float64     `json:"max_step_db"`
	Opening   float64     `json:"opening_dbfs"`
	ColdStart bool        `json:"cold_start"`
	Abrupt    []AudioStep `json:"abrupt_steps"`
	Hits      []Hold      `json:"declared_silence_hits,omitempty"`
	Problems  []string    `json:"problems"`
}

func (r *AudioReport) String() string {
	return fmt.Sprintf("%q opening=%.1fdBFS cold_start=%t abrupt_steps=%d declared_silence_hits=%d", r.Source, r.Opening, r.ColdStart, len(r.Abrupt), len(r.Hits))
}

func checkAudioTransitions(path string, file *os.File, probe videoProbe, options AudioOptions) (*AudioReport, error) {
	demuxers := videoDemuxers
	if options.Path != "" {
		audio, err := openVideo(options.Path)
		if err != nil {
			return nil, fmt.Errorf("audio file: %w", err)
		}
		defer audio.Close()
		path, file, demuxers = options.Path, audio, audioDemuxers
		if probe, err = probeMedia(file, demuxers, "audio or video"); err != nil {
			return nil, fmt.Errorf("audio file: %w", err)
		}
	}
	stream, index := probe.firstAudio()
	if stream == nil {
		return nil, errors.New("no audio stream to judge; pass the separate mix or music stem with --audio-file")
	}
	if err := stream.checkChannels(); err != nil {
		return nil, err
	}
	var levels []float64
	err := decodeMedia(file, "audio transitions", demuxers, index,
		[]string{"-ar", fmt.Sprint(audioRate), "-f", "s16le"}, func(r io.Reader) (err error) {
			levels, err = audioLevels(r, stream.Channels)
			return err
		})
	if err != nil {
		return nil, err
	}
	if len(levels) < audioWindow {
		return nil, errors.New("audio is shorter than 0.25s, too short to judge")
	}
	r := judgeAudio(levels, options.Hits)
	r.Source = path
	return r, storyFailure("audio transitions", r.Problems)
}

// audioLevels returns the RMS amplitude (0 to 1) of each whole chunk across all
// channels, so sound that is out of phase between speakers does not cancel.
func audioLevels(r io.Reader, channels int) ([]float64, error) {
	raw := make([]byte, int(audioRate*audioChunk)*channels*2)
	var levels []float64
	for {
		_, err := io.ReadFull(r, raw)
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return levels, nil // a last slice under 25 ms has no comparable level
		}
		if err != nil {
			return nil, err
		}
		if float64(len(levels))*audioChunk >= decodeSeconds {
			return nil, errors.New("audio is longer than the four-hour limit; check it in parts")
		}
		sum := 0.0
		for i := 0; i < len(raw); i += 2 {
			v := float64(int16(binary.LittleEndian.Uint16(raw[i:]))) / 32768
			sum += v * v
		}
		levels = append(levels, math.Sqrt(sum/float64(len(raw)/2)))
	}
}

func rms(levels []float64) float64 {
	sum := 0.0
	for _, v := range levels {
		sum += v * v
	}
	return math.Sqrt(sum / float64(len(levels)))
}

func decibels(amplitude float64) float64 {
	return max(audioFloor, 20*math.Log10(max(amplitude, 1e-9)))
}

func judgeAudio(levels []float64, hits []Hold) *AudioReport {
	r := &AudioReport{Duration: float64(len(levels)) * audioChunk, MaxStep: audioMaxStep, Hits: hits, Abrupt: []AudioStep{}, Problems: []string{}}
	// A declared hit covers both of its edges, each at most one window away.
	declared := func(at float64) bool {
		for _, h := range hits {
			if at >= h.Start-audioWindow*audioChunk && at <= h.End+audioWindow*audioChunk {
				return true
			}
		}
		return false
	}

	start := 0
	for start < audioWindow-1 && decibels(levels[start]) < audioLeadIn {
		start++
	}
	opening := levels[start:min(start+audioOpening, len(levels))]
	r.Opening = decibels(rms(opening))
	if r.Opening > audioColdStart && !fadesIn(opening) && !declared(0) {
		r.ColdStart = true
		r.Problems = append(r.Problems, fmt.Sprintf("0.00s: cold start at %.1f dBFS with no fade in; let the music breathe in from quiet", r.Opening))
	}

	heard := 0 // last audible chunk, so a closing fade is not a hole
	for i, level := range levels {
		if decibels(level) > audioInaudible {
			heard = i
		}
	}
	holes := audioHoles(levels, heard)
	for _, hole := range holes {
		if !declared(hole.At) {
			r.Abrupt = append(r.Abrupt, hole.AudioStep)
		}
	}
	// Compare the 0.25 s before and after every chunk edge. A fixed grid would
	// split a step that falls inside a window into two smaller ones and miss it.
	last, steps := -2, []AudioStep{}
	for edge := audioWindow; edge+audioWindow <= len(levels); edge++ {
		from, to := decibels(rms(levels[edge-audioWindow:edge])), decibels(rms(levels[edge:edge+audioWindow]))
		if math.Abs(max(from, audioInaudible)-max(to, audioInaudible)) <= audioMaxStep {
			continue
		}
		// The fall into a hole is already reported as one.
		if to < from && slices.ContainsFunc(holes, func(h audioHole) bool { return edge > h.edge-audioWindow && edge < h.edge+audioWindow }) {
			continue
		}
		at, ramp := audioEdge(levels, edge)
		if ramp || declared(at) {
			continue
		}
		step := AudioStep{"step", at, from, to, to - from}
		n := len(steps) - 1
		switch {
		case last != edge-1 || (steps[n].Change > 0) != (step.Change > 0):
			steps = append(steps, step)
		case math.Abs(step.Change) > math.Abs(steps[n].Change):
			steps[n] = step // neighbouring edges see one event; keep its full size
		}
		last = edge
	}
	r.Abrupt = append(r.Abrupt, steps...)
	slices.SortStableFunc(r.Abrupt, func(a, b AudioStep) int { return cmp.Compare(a.At, b.At) })
	for _, s := range r.Abrupt {
		if s.Kind == "silence" {
			r.Problems = append(r.Problems, fmt.Sprintf("%.2fs: sound falls %.1f dB into digital silence (%.1f to %.1f dBFS) and later returns; hold a quiet tail or room tone, or declare --allow-silence-hit START-END:REASON", s.At, -s.Change, s.From, s.To))
			continue
		}
		verb := "jumps"
		if s.Change < 0 {
			verb = "drops"
		}
		r.Problems = append(r.Problems, fmt.Sprintf("%.2fs: level %s %.1f dB (%.1f to %.1f dBFS); ramp it over 0.4s or more, or declare --allow-silence-hit START-END:REASON", s.At, verb, math.Abs(s.Change), s.From, s.To))
	}
	r.Status = storyStatus(r.Problems)
	return r
}

// audioHole is a place where the track stops and later returns.
type audioHole struct {
	AudioStep
	edge int // first chunk of the silence
}

// audioHoles compares levels with fixed limits, not with each other: a quiet
// track that stops changes by less than a step, and a slow fade never steps.
func audioHoles(levels []float64, heard int) []audioHole {
	var out []audioHole
	window := func(edge int) float64 { return decibels(rms(levels[edge:][:audioWindow])) }
	audible, from := false, 0.0
	for edge := 0; edge+audioWindow <= heard; edge++ {
		level := window(edge)
		switch {
		case level > audioInaudible:
			audible, from = true, level
		case level < audioSilent && audible && edge >= audioWindow:
			// After a cut the last audible window already holds some silence.
			from = max(from, window(edge-audioWindow))
			at, _ := audioEdge(levels, edge)
			out = append(out, audioHole{AudioStep{"silence", at, from, level, level - from}, edge})
			audible = false
		}
	}
	return out
}

// audioEdge finds the steepest 50 ms within 0.25 s of an edge and reports
// whether the change is a ramp. Decibels alone cannot tell: even a slow fade from
// digital silence gains far more than 14 dB in its first window. A ramp spreads
// its amplitude over time, while a step spends nearly all of it at once.
func audioEdge(levels []float64, edge int) (at float64, ramp bool) {
	window := func(start int) float64 {
		if start < 0 || start+audioWindow > len(levels) {
			return 0
		}
		return rms(levels[start:][:audioWindow])
	}
	quiet, loud, sign := window(edge-audioWindow), window(edge), 1.0
	beyond := edge + audioWindow
	if quiet > loud {
		quiet, loud, sign = loud, quiet, -1
		beyond = edge - 2*audioWindow
	}
	loud = max(loud, window(beyond)) // where a longer ramp is heading
	steepest := 0.0
	for j := edge - audioWindow; j+2 < edge+audioWindow; j++ {
		if change := sign * (levels[j+2] - levels[j]); change > steepest {
			steepest, at = change, float64(j+1)*audioChunk
		}
	}
	return at, steepest <= audioRampStep*(loud-quiet)
}

// fadesIn accepts an opening that climbs from quiet in small steps.
func fadesIn(opening []float64) bool {
	peak, largest := opening[0], 0.0
	for i := 1; i < len(opening); i++ {
		peak = max(peak, opening[i])
		largest = max(largest, opening[i]-opening[i-1])
	}
	return opening[0] <= peak/4 && largest <= peak/2
}
