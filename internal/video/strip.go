package video

import (
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"slices"
	"strings"
)

type StripReport struct {
	Path   string    `json:"path"`
	Seams  int       `json:"seams"`
	Frames int       `json:"frames"`
	Times  []float64 `json:"times_seconds"`
	Note   string    `json:"note,omitempty"`
}

func planStrip(path string, r *SeamReport, duration float64, edits []DeclaredEdit, times []float64) *StripReport {
	events := slices.Clone(r.HardCuts)
	faults := make(map[float64]bool, len(r.Faults))
	for _, f := range r.Faults {
		events = append(events, f.At)
		faults[f.At] = true
	}
	slices.Sort(events)
	events = slices.Compact(events)
	// A row centred on an edit already covers a matching hard cut or a
	// fault on that frame. Keep separate faults on neighbouring frames.
	if len(edits) > 0 {
		events = slices.DeleteFunc(events, func(at float64) bool {
			index := stripIndex(times, at)
			for _, edit := range edits {
				if index == edit.Index || !faults[at] && matchesEdit(at, edit.Time) {
					return true
				}
			}
			return false
		})
	}
	strip := &StripReport{Path: path, Seams: len(events) + len(edits), Times: []float64{}}
	if strip.Seams == 0 {
		strip.Note = "seams=0, no seam strip written"
		return strip
	}
	const rows = sheetMost / 3
	if strip.Seams > rows {
		if len(edits) == 0 {
			strip.Note = fmt.Sprintf("seam strip truncated to the first %d of %d seams", rows, len(events))
		} else {
			strip.Note = fmt.Sprintf("seam strip kept %d declared edit(s) and omitted %d detected seam(s) to fit %d rows", len(edits), strip.Seams-rows, rows)
		}
		events = events[:rows-len(edits)]
	}
	for _, edit := range edits {
		events = append(events, edit.Time)
	}
	slices.Sort(events)
	for _, t := range events {
		strip.Times = append(strip.Times, max(0, t-0.125), t, min(duration, t+0.125))
	}
	return strip
}

func stripIndex(times []float64, at float64) int {
	// Absorb subtraction noise without stepping onto the next probe tick.
	j, found := slices.BinarySearch(times, at+0.5e-6)
	if !found {
		j--
	}
	return max(0, j)
}

func (target *sheetTarget) writeStrip(file *os.File, stream int, times []float64, strip *StripReport) error {
	if strip.Seams == 0 {
		return nil
	}

	// The triptychs can overlap, refer to the same frame or end at EOF.
	// Decode each distinct source index once, then restore the display order.
	indices := make([]int, len(strip.Times))
	labels := make([]string, len(indices))
	for i, t := range strip.Times {
		indices[i] = stripIndex(times, t)
		labels[i] = fmt.Sprintf("%.3f", t)
	}
	unique := slices.Clone(indices)
	slices.Sort(unique)
	unique = slices.Compact(unique)
	selectors := make([]string, len(unique))
	for i, n := range unique {
		selectors[i] = fmt.Sprintf("eq(n,%d)", n)
	}
	filter := "select='" + strings.Join(selectors, "+") + "'," + tileScale()
	var decoded []*image.RGBA
	err := decodeMedia(file, "seam strip", videoDemuxers, stream, []string{
		"-vf", filter, "-fps_mode", "passthrough", "-frames:v", fmt.Sprint(len(unique)), "-c:v", "ppm", "-f", "image2pipe",
	}, func(out io.Reader) (err error) {
		decoded, err = readTiles(out, len(unique))
		return err
	})
	if err != nil {
		return err
	}
	if len(decoded) != len(unique) {
		return errors.New("missing seam strip frames")
	}
	tiles := make([]*image.RGBA, len(indices))
	for i, n := range indices {
		j, _ := slices.BinarySearch(unique, n)
		tiles[i] = decoded[j]
	}
	if err = target.encode(file, drawTiles(tiles, labels, 3)); err != nil {
		return err
	}
	strip.Frames = len(tiles)
	return nil
}
