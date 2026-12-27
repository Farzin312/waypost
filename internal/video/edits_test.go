package video

import (
	"math"
	"slices"
	"strings"
	"testing"
)

func TestResolveEdits(t *testing.T) {
	times := []float64{0, .04, .16, .24, 1.0000000000000002}
	requests := []float64{1.0005, .14, .0405, .04, .040501, .14}
	edits, err := resolveEdits(requests, times, []float64{.02, .0351234, 1 + 1.0/cutFPS})
	if err != nil || len(edits) != 3 {
		t.Fatalf("edits %+v: %v", edits, err)
	}
	if e := edits[0]; e.Index != 1 || e.Requested != .04 || e.Time != .04 || e.DetectedCut == nil || *e.DetectedCut != .035123 {
		t.Errorf("nearest cut: %+v", e)
	}
	if e := edits[1]; e.Index != 2 || e.Requested != .040501 || e.Time != .16 || e.DetectedCut != nil {
		t.Errorf("between frames: %+v", e)
	}
	if e := edits[2]; e.Index != 4 || e.Requested != 1.0005 || e.Time != 1 || e.DetectedCut == nil || *e.DetectedCut != 1.041667 {
		t.Errorf("inclusive boundaries: %+v", e)
	}
	if requests[0] != 1.0005 {
		t.Error("sorted caller's requests")
	}
	for _, at := range []float64{-1, 0, 1e-6, 1.0005001, math.NaN(), math.Inf(1)} {
		if got, err := resolveEdits([]float64{.04, at}, times, nil); err == nil || got != nil {
			t.Errorf("accepted %g: %+v", at, got)
		}
	}
}

func TestStripReservesDeclaredRows(t *testing.T) {
	times := make([]float64, 70)
	for i := range times {
		times[i] = float64(i)
	}
	r := &SeamReport{HardCuts: []float64{1, 2.2, 8.01}, Faults: []FrameFault{{At: 4}, {At: 8.02}, {At: 9}}}
	edits, err := resolveEdits([]float64{2, 8}, times, r.HardCuts)
	if err != nil || edits[0].DetectedCut != nil || edits[1].DetectedCut == nil {
		t.Fatal(edits, err)
	}
	// A cut outside the matching tolerance can still show the same frame.
	strip := planStrip("check.png", r, 70, edits, times)
	if strip.Seams != 5 || !slices.Equal(strip.Times, []float64{
		.875, 1, 1.125, 1.875, 2, 2.125, 3.875, 4, 4.125, 7.875, 8, 8.125, 8.875, 9, 9.125,
	}) {
		t.Fatal(strip)
	}
	edits, err = resolveEdits(times[36:68], times, nil)
	if err != nil || len(edits) != 32 {
		t.Fatal(edits, err)
	}
	strip = planStrip("check.png", r, 70, edits, times)
	if strip.Seams != 38 || len(strip.Times) != 96 || strip.Times[1] != 36 || strip.Times[94] != 67 ||
		!strings.Contains(strip.Note, "omitted 6 detected seam") {
		t.Fatal(strip)
	}
	if _, err := resolveEdits(times[36:69], times, nil); err == nil {
		t.Fatal("accepted 33 distinct requests")
	}
}

func TestStripKeepsNearbyFaults(t *testing.T) {
	times := []float64{0, 1, 1.01, 1.02}
	r := &SeamReport{HardCuts: []float64{1}, Faults: []FrameFault{{At: 1.02}}}
	edits, err := resolveEdits([]float64{1.01}, times, r.HardCuts)
	if err != nil {
		t.Fatal(err)
	}
	strip := planStrip("check.png", r, 2, edits, times)
	if strip.Seams != 2 || strip.Times[1] != 1.01 || strip.Times[4] != 1.02 {
		t.Fatal(strip)
	}
}

func TestStripCentresOnResolvedFrame(t *testing.T) {
	// Two distinct presentations can be only one probe tick apart.
	times := []float64{0, .1, .100001, .2}
	edits, err := resolveEdits([]float64{.1}, times, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := stripIndex(times, edits[0].Time); got != edits[0].Index {
		t.Fatalf("strip shows index %d for declared frame %d", got, edits[0].Index)
	}
}

func TestStripKeepsFaultOnLeadingCut(t *testing.T) {
	times := []float64{0, 1, 1.033333}
	r := &SeamReport{HardCuts: times[1:], Faults: []FrameFault{{At: 1}}}
	edits, err := resolveEdits(times[2:], times, r.HardCuts)
	if err != nil {
		t.Fatal(err)
	}
	strip := planStrip("check.png", r, 2, edits, times)
	if strip.Seams != 2 || strip.Times[1] != 1 || strip.Times[4] != 1.033333 {
		t.Fatal(strip)
	}
}

func TestResolveRoundedEdits(t *testing.T) {
	times := make([]float64, 96)
	for i := range times {
		times[i] = math.Round(float64(i)*1000/24) / 1000
	}
	edits, err := resolveEdits([]float64{2.083333, 3.958333}, times, []float64{2.083})
	if err != nil || len(edits) != 2 || edits[0].Index != 50 || edits[0].DetectedCut == nil || edits[1].Index != 95 {
		t.Fatalf("rounded edits %+v: %v", edits, err)
	}
	times = []float64{0, .1, .100001, .2}
	edits, err = resolveEdits(times[1:3], times, nil)
	if err != nil || len(edits) != 2 || edits[0].Index != 1 || edits[1].Index != 2 {
		t.Fatalf("adjacent edits %+v: %v", edits, err)
	}
}
