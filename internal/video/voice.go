package video

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

const (
	voiceMaxSeconds = 600 // one recorded line
	voiceMinWords   = 4   // "Yes." has no meaningful words per minute
)

// VoiceOptions sets the accepted pace, pauses and pitch of a narrator.
type VoiceOptions struct {
	Path                    string
	MaxWPM, MinGap, MaxJump float64
}

// VoiceLineReport measures one recorded line.
type VoiceLineReport struct {
	Speaker  string   `json:"speaker"`
	File     string   `json:"file"`
	Text     string   `json:"text"`
	Start    float64  `json:"start_seconds"`
	End      float64  `json:"end_seconds"`
	Duration float64  `json:"duration_seconds"`
	Words    int      `json:"words"`
	WPM      float64  `json:"wpm"`
	Gap      *float64 `json:"gap_before_seconds,omitempty"`
	Pitch    float64  `json:"f0_hz,omitempty"` // absent when not measurable
}

// VoiceReport measures every line of a voice manifest.
type VoiceReport struct {
	Status   string             `json:"status"`
	Manifest string             `json:"manifest"`
	MaxWPM   float64            `json:"max_wpm"`
	MinGap   float64            `json:"min_gap_seconds"`
	MaxJump  float64            `json:"max_pitch_jump_hz"`
	Median   map[string]float64 `json:"speaker_median_f0_hz"`
	NoPitch  int                `json:"lines_without_pitch"`
	Lines    []VoiceLineReport  `json:"lines"`
	Problems []string           `json:"problems"`
}

func (r *VoiceReport) String() string {
	fastest, tightest := 0.0, math.Inf(1)
	for _, line := range r.Lines {
		if line.Words >= voiceMinWords {
			fastest = max(fastest, line.WPM)
		}
		if line.Gap != nil {
			tightest = min(tightest, *line.Gap)
		}
	}
	s := fmt.Sprintf("lines=%d fastest=%.0fwpm", len(r.Lines), fastest)
	if !math.IsInf(tightest, 1) {
		s += fmt.Sprintf(" tightest_gap=%.2fs", tightest)
	}
	var speakers []string
	for name := range r.Median {
		speakers = append(speakers, name)
	}
	slices.Sort(speakers)
	for _, name := range speakers {
		s += fmt.Sprintf(" %s_median=%.0fHz", name, r.Median[name])
	}
	if r.NoPitch > 0 {
		s += fmt.Sprintf(" pitch_not_measured=%d", r.NoPitch)
	}
	return s
}

func checkVoice(video string, options VoiceOptions) (*VoiceReport, error) {
	lines, err := readVoiceManifest(options.Path, video)
	if err != nil {
		return nil, fmt.Errorf("voice manifest: %w", err)
	}
	r := &VoiceReport{Manifest: options.Path, MaxWPM: options.MaxWPM, MinGap: options.MinGap, MaxJump: options.MaxJump}
	for _, line := range lines {
		duration, pitch, err := measureVoice(line.recording)
		if err != nil {
			return nil, fmt.Errorf("voice line %q: %w", line.recording.path(), err)
		}
		r.Lines = append(r.Lines, VoiceLineReport{Speaker: line.Speaker, File: line.recording.path(), Text: line.Text,
			Start: *line.Start, End: *line.Start + duration, Duration: duration, Pitch: pitch})
	}
	r.judge()
	return r, storyFailure("narration", r.Problems)
}

func measureVoice(recording voiceFile) (duration, pitch float64, err error) {
	file, err := recording.open()
	if err != nil {
		return 0, 0, err
	}
	defer file.Close()
	probe, err := probeMedia(file, audioDemuxers, "audio")
	if err != nil {
		return 0, 0, err
	}
	stream, index := probe.firstAudio()
	if stream == nil {
		return 0, 0, errors.New("no audio stream")
	}
	if err := stream.checkChannels(); err != nil {
		return 0, 0, err
	}
	pcm, err := decodeVoice(file, index)
	if err != nil {
		return 0, 0, err
	}
	if !slices.ContainsFunc(pcm, func(v int16) bool { return v > 32 || v < -32 }) {
		return 0, 0, errors.New("recording is silent")
	}
	// A container can claim more time than its sound fills.
	return float64(len(pcm)) / pitchRate, medianPitch(pcm), nil
}

func decodeVoice(file *os.File, stream int) ([]int16, error) {
	const limit = voiceMaxSeconds * pitchRate * 2
	var raw []byte
	err := decodeMedia(file, "narration", audioDemuxers, stream,
		[]string{"-ac", "1", "-ar", fmt.Sprint(pitchRate), "-f", "s16le"}, func(r io.Reader) (err error) {
			if raw, err = io.ReadAll(io.LimitReader(r, limit+1)); err == nil && len(raw) > limit {
				err = errors.New("one voice line is longer than ten minutes")
			}
			return err
		})
	if err != nil {
		return nil, err
	}
	pcm := make([]int16, len(raw)/2)
	for i := range pcm {
		pcm[i] = int16(binary.LittleEndian.Uint16(raw[i*2:]))
	}
	return pcm, nil
}

// judge fills in everything derived from text, timing and pitch.
func (r *VoiceReport) judge() {
	r.Median, r.Problems = map[string]float64{}, []string{}
	pitches := map[string][]float64{}
	for _, line := range r.Lines {
		if line.Pitch > 0 {
			pitches[line.Speaker] = append(pitches[line.Speaker], line.Pitch)
		} else {
			r.NoPitch++
		}
	}
	for speaker, values := range pitches {
		r.Median[speaker] = lowMedian(values)
	}
	const rounding = 0.0005 // manifests carry milliseconds
	for i := range r.Lines {
		line := &r.Lines[i]
		problem := func(format string, args ...any) {
			r.Problems = append(r.Problems, fmt.Sprintf("line %d (%s, %.2fs) ", i+1, filepath.Base(line.File), line.Start)+fmt.Sprintf(format, args...))
		}
		line.Words = spokenWords(line.Text)
		line.WPM = float64(line.Words) * 60 / line.Duration
		if line.Words >= voiceMinWords && line.WPM > r.MaxWPM {
			problem("is rushed at %.0f wpm (limit %g); re-record it slower or trim the words", line.WPM, r.MaxWPM)
		}
		if i > 0 {
			gap := line.Start - r.Lines[i-1].End
			line.Gap = &gap
			switch {
			case gap < 0:
				problem("starts %.2fs before the previous line ends", -gap)
			case gap < r.MinGap-rounding:
				problem("follows after only %.2fs (floor %gs); give the previous thought room", gap, r.MinGap)
			}
		}
		if median := r.Median[line.Speaker]; line.Pitch > 0 && math.Abs(line.Pitch-median) > r.MaxJump {
			problem("sits at %.0f Hz, %+.0f Hz from the %s median of %.0f Hz (limit %g); match the register of the other takes", line.Pitch, line.Pitch-median, line.Speaker, median, r.MaxJump)
		}
	}
	r.Status = storyStatus(r.Problems)
}

// spokenWords ignores tokens nobody says, such as a dash between spaces.
func spokenWords(text string) int {
	n := 0
	for _, field := range strings.Fields(text) {
		if strings.ContainsFunc(field, func(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) }) {
			n++
		}
	}
	return n
}
