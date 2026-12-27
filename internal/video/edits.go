package video

import (
	"fmt"
	"math"
	"slices"
	"sort"
)

// MaxDeclaredEdits leaves room for every declared splice on a seam strip.
const MaxDeclaredEdits = sheetMost / 3

// DeclaredEdit is a requested inspection point on the source presentation clock.
// DetectedCut is present only when the detector independently found a nearby cut.
type DeclaredEdit struct {
	Requested   float64  `json:"requested_seconds"`
	Index       int      `json:"index"`
	Time        float64  `json:"time_seconds"`
	DetectedCut *float64 `json:"detected_cut_seconds,omitempty"`
}

func resolveEdits(requests, times, hard []float64) ([]DeclaredEdit, error) {
	if len(requests) == 0 {
		return nil, nil
	}
	requests = slices.Clone(requests)
	slices.Sort(requests)
	requests = slices.Compact(requests)
	if len(requests) > MaxDeclaredEdits {
		return nil, fmt.Errorf("--edit-at accepts at most %d distinct times", MaxDeclaredEdits)
	}
	var edits []DeclaredEdit
	for _, at := range requests {
		i := sort.Search(len(times), func(i int) bool {
			return at <= editLimit(times, i)
		})
		if i == 0 || at <= 0 || math.IsNaN(at) {
			return nil, fmt.Errorf("--edit-at %g needs a preceding frame", at)
		}
		if i == len(times) {
			return nil, fmt.Errorf("--edit-at %g is past the last frame at %gs", at, microseconds(times[i-1]))
		}
		if len(edits) > 0 && edits[len(edits)-1].Index == i {
			continue // keep the earliest request for this frame
		}
		edit := DeclaredEdit{Requested: at, Index: i, Time: microseconds(times[i])}
		j, _ := slices.BinarySearch(hard, edit.Time)
		best := math.Inf(1)
		for _, cut := range hard[max(0, j-1):min(len(hard), j+1)] {
			if gap := math.Abs(cut - edit.Time); gap < best && matchesEdit(cut, edit.Time) {
				best = gap
				edit.DetectedCut = new(microseconds(cut))
			}
		}
		edits = append(edits, edit)
	}
	return edits, nil
}

// editLimit covers millisecond timestamp rounding (e.g. Matroska), but
// stops strictly before half the gap to either adjacent presentation.
func editLimit(times []float64, i int) float64 {
	gap := math.Inf(1)
	if i > 0 {
		gap = times[i] - times[i-1]
	}
	if i+1 < len(times) {
		gap = min(gap, times[i+1]-times[i])
	}
	at := microseconds(times[i])
	return min(microseconds(at+0.0005), math.Nextafter(at+gap/2, at))
}

// Allow for floating point subtraction at the inclusive one-sample boundary.
func matchesEdit(cut, at float64) bool {
	return math.Abs(cut-at) <= 1.0/cutFPS+1e-12
}
