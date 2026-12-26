package video

import (
	"math"
	"slices"
	"strings"
	"testing"
)

func TestMotionSummary(t *testing.T) {
	options := MotionOptions{Mode: "animated", MinRatio: 0.5, MaxStill: 1}
	F, C, A, U, H := motionFrozen, motionCameraOnly, motionAnimated, motionLowTexture, motionHeld
	for _, test := range []struct {
		classes []motionClass
		run     float64
		failure string
	}{
		{[]motionClass{F, C, A, A}, 1, ""},             // exactly at both limits
		{[]motionClass{A, A, A, F, C, F}, 1.5, "1.5s"}, // frozen and camera-only join into one still
		{[]motionClass{A, F, F, H, F, F, A, A, A}, 1, ""},
		{[]motionClass{A, F, F, A, F}, 1, "40.0%"},
		{[]motionClass{A, U, U}, 0, "could not judge most"}, // black never counts as motion
		{[]motionClass{H, U}, 0, "nothing measurable"},
		{[]motionClass{H, H}, 0, ""},
		{nil, 0, "nothing measurable"},
	} {
		r := summariseMotion(test.classes, options)
		err := r.judge()
		if r.MaxStaticRun != test.run || (err == nil) != (test.failure == "") || err != nil && !strings.Contains(err.Error(), test.failure) {
			t.Errorf("%v got %s, %v", test.classes, r, err)
		}
	}
}

// Mean luma from a real opening that fades up from black, and its mirror image.
// A fade passes through dark on its way and must not count as a night scene.
func TestCutFades(t *testing.T) {
	for _, lumas := range [][]float64{
		{9.6, 66.1, 106.1, 132.2, 130.2, 130.2},
		{130.2, 130.2, 132.2, 106.1, 66.1, 9.6, 66.1, 106.1, 132.2, 130.2},
	} {
		var samples []cutSample
		for _, luma := range lumas {
			samples = append(samples, cutSample{luma: luma})
		}
		if r := judgeCuts(samples, CutOptions{}); len(r.Flips) != 0 {
			t.Errorf("%v flipped: %+v", lumas, r.Flips)
		}
	}
}

func TestDeclaredJumpExplainsOneFlip(t *testing.T) {
	var samples []cutSample
	for _, luma := range []float64{40, 40, 180, 180, 40, 40, 40} { // flips at 1.0 and 2.0 s
		samples = append(samples, cutSample{luma: luma})
	}
	for name, tc := range map[string]struct {
		jumps   []CutJump
		reasons []string
	}{
		"one between two": {[]CutJump{{1.5, "a"}}, []string{"a", ""}},
		"nearest":         {[]CutJump{{1.6, "a"}}, []string{"", "a"}},
		"one each":        {[]CutJump{{1.7, "b"}, {1.3, "a"}}, []string{"a", "b"}},
		"both near one":   {[]CutJump{{1.5, "a"}, {1.1, "b"}}, []string{"b", "a"}},
		"out of reach":    {[]CutJump{{2.8, "a"}}, []string{"", ""}},
	} {
		r := judgeCuts(samples, CutOptions{Jumps: tc.jumps})
		var got []string
		undeclared := 0
		for _, flip := range r.Flips {
			got = append(got, flip.Reason)
			if flip.Reason == "" {
				undeclared++
			}
		}
		if !slices.Equal(got, tc.reasons) || r.Undeclared != undeclared || len(r.Problems) != undeclared {
			t.Errorf("%s: %q, undeclared %d, %q", name, got, r.Undeclared, r.Problems)
		}
	}
}

func TestCueTakesTheNearestLine(t *testing.T) {
	lines, _, err := clipVoiceLines([]byte(`{"clips":[{"path":"a.mp4","storyLines":[{"startSec":1.0,"text":"near","speaker":"june"},{"startSec":1.04,"text":"exact","speaker":"ruth"}],
		"audio":{"storyLines":[{"startSec":3,"text":"nested","speaker":"pip"}],"voiceCues":[{"startSec":1.04,"file":"a"},{"startSec":1.0,"file":"b","text":"own words"},{"startSec":3,"file":"c","speaker":"own"}]}}]}`), "a.mp4")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, line := range lines {
		got = append(got, line.Text+"/"+line.Speaker)
	}
	if !slices.Equal(got, []string{"exact/ruth", "own words/june", "nested/own"}) {
		t.Errorf("%q", got)
	}
}

func TestMedianPitch(t *testing.T) {
	voice := func(hertz float64, harmonics []float64, noise float64) []int16 {
		pcm := make([]int16, pitchRate)
		seed := uint32(1)
		for i := range pcm {
			seed = seed*1664525 + 1013904223
			v := noise * (float64(seed>>16)/32768 - 1)
			for h, gain := range harmonics {
				v += gain * math.Sin(2*math.Pi*hertz*float64(h+1)*float64(i)/pitchRate)
			}
			pcm[i] = int16(v * 8000)
		}
		return pcm
	}
	for _, hertz := range []float64{85, 120, 168, 203, 310} {
		for name, harmonics := range map[string][]float64{"plain": {1, 0.6, 0.4, 0.2}, "weak fundamental": {0.1, 1, 0.8, 0.5}} {
			if got := medianPitch(voice(hertz, harmonics, 0.2)); math.Abs(got-hertz) > 2 {
				t.Errorf("%s voice at %g Hz measured %.1f", name, hertz, got)
			}
		}
	}
	if got := medianPitch(voice(0, nil, 1)); got != 0 {
		t.Errorf("noise measured %.1f Hz", got)
	}
	if got := medianPitch(make([]int16, pitchRate)); got != 0 {
		t.Errorf("silence measured %.1f Hz", got)
	}
	if got := medianPitch(nil); got != 0 {
		t.Errorf("empty recording measured %.1f Hz", got)
	}
}

func TestVoiceJudgement(t *testing.T) {
	r := VoiceReport{MaxWPM: 155, MinGap: 0.4, MaxJump: 28, Lines: []VoiceLineReport{
		{Speaker: "narrator", Text: "Go.", End: 0.2, Duration: 0.2},                                               // too short for a pace
		{Speaker: "narrator", Text: "One two three four.", Start: 0.6, End: 2.6, Duration: 2, Pitch: 160},         // exactly on the floor
		{Speaker: "narrator", Text: "One two — three, 4 five.", Start: 3.1, End: 5.1, Duration: 2, Pitch: 188},    // exactly on the pitch limit
		{Speaker: "narrator", Text: "One two three four five.", Start: 5.4, End: 7.4, Duration: 2, Pitch: 131.99}, // both broken
	}}
	r.judge()
	if len(r.Problems) != 2 || r.NoPitch != 1 || r.Lines[2].Words != 5 || r.Median["narrator"] != 160 || !strings.Contains(r.String(), "pitch_not_measured=1") {
		t.Fatalf("%s\n%s", r.String(), strings.Join(r.Problems, "\n"))
	}
}
