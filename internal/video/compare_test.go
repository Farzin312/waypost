package video

import (
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"math"
	"math/big"
	"slices"
	"strings"
	"testing"
)

func TestSheetLettersAreDistinct(t *testing.T) {
	seen := map[int]rune{}
	for letter, dots := range sheetDigits {
		if other, taken := seen[dots]; taken || dots <= 0 || dots > 0o77777 {
			t.Errorf("%q looks like %q (%o)", letter, other, dots)
		}
		seen[dots] = letter
	}
	for _, letter := range "REFCANDEDGESTILL" {
		if sheetDigits[letter] == 0 {
			t.Errorf("no shape for %q", letter)
		}
	}
}

func TestParseFramePick(t *testing.T) {
	for value, want := range map[string]FramePick{"first": {}, "last": {Last: true}, "0": {}, "12": {Index: 12}} {
		if got, err := ParseFramePick(value); err != nil || *got != want {
			t.Errorf("%q gives %v, %v", value, got, err)
		}
	}
	for _, value := range []string{"", "-1", "+1", "1.5", "Last", "2147483648", "0x1", " 1"} {
		if got, err := ParseFramePick(value); err == nil || got != nil {
			t.Errorf("%q accepted as %v", value, got)
		}
	}
}

func clock(rate float64, frames int, places float64) (times []float64) {
	for i := range frames {
		times = append(times, math.Round(float64(i)/rate*places)/places)
	}
	return times
}

func TestFrameOnScreen(t *testing.T) {
	exact, rounded := clock(24, 48, 1e6), clock(24, 48, 1e3)
	for _, test := range []struct {
		name  string
		times []float64
		at    float64
		end   float64
		want  int
	}{
		{"start", exact, 0, 2, 0},
		{"between frames", exact, 0.06, 2, 1},
		{"on a frame", exact, 1, 2, 24},
		{"just before a frame", exact, 0.999, 2, 23},
		{"400us before a frame stays on prior", exact, 0.9996, 2, 23},
		{"before one third stays on frame 7", exact, 0.333, 2, 7},
		{"exact one third selects frame 8", exact, 1. / 3, 2, 8},
		{"a third, in milliseconds", rounded, 1. / 3, 2, 8},
		{"end of the film", exact, 2, 2, 47},
		{"end of a shorter film", clock(24, 72, 1e6), 2, 2, 47},
		{"end in the middle of a frame", exact, 1.02, 1.02, 24},
		{"a long hold", []float64{0, 0.1, 5, 5.1}, 4.9, 6, 1},
		{"thousands of frames a second", clock(5000, 100, 1e6), 0.0004, 1, 2},
		{"one frame", []float64{0}, 0.04, 0.04, 0},
	} {
		if got := frameOnScreen(test.times, test.at, test.end); got != test.want {
			t.Errorf("%s: frame %d, want %d", test.name, got, test.want)
		}
	}
	// A frame is always on screen at its own time.
	for _, rate := range []float64{23.976, 30, 60, 240, 5000} {
		for i, at := range clock(rate, 200, 1e6) {
			if got := frameOnScreen(clock(rate, 200, 1e6), at, 1e9); got != i {
				t.Fatalf("%g fps: frame %d at its own time gives %d", rate, i, got)
			}
		}
	}
}

func TestCompareTimes(t *testing.T) {
	ref, cand := &comparedInput{name: "reference", duration: 2}, &comparedInput{name: "candidate", duration: 3}
	at, err := compareTimes(nil, ref, cand)
	if err != nil || len(at) != comparePairs || at[0] != 0 || at[comparePairs-1] != 2 {
		t.Fatal(at, err)
	}
	if at, err = compareTimes([]float64{1, 0, 1, 2}, ref, cand); err != nil || !slices.Equal(at, []float64{0, 1, 2}) {
		t.Fatal(at, err)
	}
	many := make([]float64, MaxComparePairs+1)
	for i := range many {
		many[i] = float64(i) / 100
	}
	for want, request := range map[string][]float64{
		"past the end of the reference": {2.0004}, "at most 32": many, "0 or later": {-1},
	} {
		if _, err := compareTimes(request, ref, cand); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: want %q, got %v", request, want, err)
		}
	}
	if _, err := compareTimes(append(many[:MaxComparePairs:MaxComparePairs], 0), ref, cand); err != nil {
		t.Errorf("a repeated time counted twice: %v", err)
	}
}

func TestParseShape(t *testing.T) {
	for header, want := range map[string]float64{
		"YUV4MPEG2 W320 H180 F25:1 Ip A1:1 Cmono\n":   320. / 180,
		"YUV4MPEG2 W320 H180 F25:1 Ip A0:0 Cmono\n":   320. / 180,
		"YUV4MPEG2 W576 H720 F25:1 Ip A15:16 Cmono\n": 0.75,
	} {
		_, aspect, err := parseShape(header)
		if err != nil {
			t.Errorf("%q error: %v", header, err)
			continue
		}
		got, _ := aspect.Float64()
		if math.Abs(got-want) > 1e-9 {
			t.Errorf("%q gives %g, want %g", header, got, want)
		}
	}
	for _, header := range []string{"\n", "P6 1 1\n", "YUV4MPEG2 W0 H5\n", "YUV4MPEG2 W5\n", "YUV4MPEG2 W9 H9 A9999999:1\n", "YUV4MPEG2 W10000 H10000\n"} {
		if _, _, err := parseShape(header); err == nil {
			t.Errorf("%q accepted", header)
		}
	}
}

func TestCheckComparePixels(t *testing.T) {
	if err := checkComparePixels(8000, 8000); err != nil {
		t.Errorf("64 MP rejected: %v", err)
	}
	if err := checkComparePixels(10000, 10000); err == nil || !strings.Contains(err.Error(), "pixel comparison limit") {
		t.Errorf("100 MP accepted: %v", err)
	}
}

func TestJudgeShape(t *testing.T) {
	for _, test := range []struct {
		ref, cand     *big.Rat
		allow         bool
		overlay, note bool
		changed       bool
		failure       string
	}{
		{big.NewRat(3, 2), big.NewRat(3, 2), false, true, false, false, ""},
		{big.NewRat(1, 1), big.NewRat(98, 100), false, true, true, false, ""}, // exact 2% inclusive
		{big.NewRat(1, 1), big.NewRat(98, 100), true, true, true, false, ""},  // exact 2% keeps overlay
		{big.NewRat(3, 2), big.NewRat(14715, 10000), false, true, true, false, ""},
		{big.NewRat(3, 2), big.NewRat(14685, 10000), false, false, false, true, "display aspects differ by 2.10%"},
		{big.NewRat(3, 2), big.NewRat(14685, 10000), true, false, true, true, ""},
		{big.NewRat(3, 2), big.NewRat(3, 2), true, true, false, false, ""},
	} {
		rf, _ := test.ref.Float64()
		cf, _ := test.cand.Float64()
		r := CompareReport{Reference: CompareSource{Aspect: microseconds(rf)}, Candidate: CompareSource{Aspect: microseconds(cf)}}
		err := r.judgeShape(test.ref, test.cand, test.allow)
		if (err != nil) != (test.failure != "") || err != nil && !strings.Contains(err.Error(), test.failure) ||
			r.Overlay != test.overlay || (r.Note != "") != test.note || r.AspectChanged != test.changed {
			t.Errorf("%+v: %+v, %v", test, r, err)
		}
	}
}

func card(ground, ink color.Color, at image.Rectangle) *image.RGBA {
	tile := image.NewRGBA(image.Rect(0, 0, 120, 80))
	draw.Draw(tile, tile.Rect, image.NewUniform(ground), image.Point{}, draw.Src)
	draw.Draw(tile, at, image.NewUniform(ink), image.Point{}, draw.Src)
	return tile
}

func TestOverlayEdges(t *testing.T) {
	box := image.Rect(30, 20, 80, 60)
	faint := card(color.Gray{100}, color.Gray{112}, box)
	ink := card(color.White, color.Black, box)
	// Faint and strong edges in the same place agree, whatever their contrast.
	same := overlayEdges(faint, ink)
	if c := same.RGBAAt(30, 40); min(c.R, c.G, c.B) < 180 {
		t.Errorf("matching edges look like %v", c)
	}
	if c := same.RGBAAt(5, 5); c != compareGround {
		t.Errorf("empty ground looks like %v", c)
	}
	moved := overlayEdges(faint, card(color.White, color.Black, box.Add(image.Pt(8, 0))))
	if c := moved.RGBAAt(30, 40); c.R > 60 || c.G < 180 || c.B < 180 {
		t.Errorf("the reference edge is not cyan: %v", c)
	}
	if c := moved.RGBAAt(38, 40); c.G > 100 || c.R < 180 || c.B < 180 {
		t.Errorf("the candidate edge is not magenta: %v", c)
	}
	// Compression noise on a flat card must not be scaled up into lines.
	flat := card(color.Gray{90}, color.Gray{91}, box)
	for i, v := range edgeMap(flat) {
		if v > 0.35 {
			t.Fatalf("one level of noise reads %g at %d", v, i)
		}
	}
	overlayEdges(image.NewRGBA(image.Rect(0, 0, 1, 1)), image.NewRGBA(image.Rect(0, 0, 1, 1)))
}

func TestCompareReportNeverGrades(t *testing.T) {
	r, err := Compare("missing.png", "missing.mp4", CompareOptions{Path: "out.png"})
	if err == nil || r.Status != "FAIL" || r.Alignment != "NOT judged" || r.Error == "" || r.Output != "" || r.Overlay {
		t.Fatalf("%+v, %v", r, err)
	}
	raw, err := json.Marshal(r)
	if err != nil || !strings.Contains(string(raw), `"pairs":[]`) {
		t.Fatal(string(raw), err)
	}
}
