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

func planStrip(path string, r *SeamReport, duration float64) *StripReport {
	events := slices.Clone(r.HardCuts)
	for _, f := range r.Faults {
		events = append(events, f.At)
	}
	slices.Sort(events)
	events = slices.Compact(events)
	strip := &StripReport{Path: path, Seams: len(events), Times: []float64{}}
	if len(events) == 0 {
		strip.Note = "seams=0, no seam strip written"
		return strip
	}
	const rows = sheetMost / 3
	if len(events) > rows {
		strip.Note = fmt.Sprintf("seam strip truncated to the first %d of %d seams", rows, len(events))
		events = events[:rows]
	}
	for _, t := range events {
		strip.Times = append(strip.Times, max(0, t-0.125), t, min(duration, t+0.125))
	}
	return strip
}

func writeStrip(file *os.File, stream int, times []float64, strip *StripReport) error {
	target, err := openSheetTarget(strip.Path)
	if err != nil {
		return err
	}
	defer target.folder.Close()
	if err = target.check(file); err != nil || strip.Seams == 0 {
		return err
	}

	// The triptychs can overlap, refer to the same frame or end at EOF.
	// Decode each distinct source index once, then restore the display order.
	indices := make([]int, len(strip.Times))
	labels := make([]string, len(indices))
	for i, t := range strip.Times {
		j, found := slices.BinarySearch(times, t+1e-6)
		if !found {
			j--
		}
		indices[i] = max(0, j)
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
	err = decodeMedia(file, "seam strip", videoDemuxers, stream, []string{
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
