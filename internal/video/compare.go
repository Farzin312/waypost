package video

import (
	"errors"
	"fmt"
	"math"
	"math/big"
)

// A comparison lays a reference beside a candidate so a reviewer can see where
// they differ. It measures which frames belong together and how the pictures
// are shaped. It never says whether they match: no score can tell a deliberate
// change from a mistake.
const (
	compareTile = 480 // longest side of one picture

	// MaxComparePairs is the most rows on one comparison.
	MaxComparePairs = 32

	comparePairs = 8 // rows when the caller names no times

	notJudged = "NOT judged"
)

// CompareOptions says which frames to compare, and where the sheet is written.
type CompareOptions struct {
	Path              string
	At                []float64 // two videos only; none means evenly spaced
	Frame             *FramePick
	AllowAspectChange bool
	MaxDurationDiff   *float64 // two videos only
}

// CompareReport is evidence for a reviewer, in the shape the command prints as
// JSON. Status is "compared" or "FAIL" and never a pass.
type CompareReport struct {
	Status         string         `json:"status"`
	Alignment      string         `json:"alignment"`
	Mode           string         `json:"mode,omitempty"`
	Output         string         `json:"output,omitempty"` // only once it is written
	Overlay        bool           `json:"overlay"`
	AspectChanged  bool           `json:"aspect_changed"`
	Reference      CompareSource  `json:"reference"`
	Candidate      CompareSource  `json:"candidate"`
	TileWidth      int            `json:"tile_width,omitempty"`
	TileHeight     int            `json:"tile_height,omitempty"`
	UncomparedTail float64        `json:"uncompared_tail_seconds,omitempty"`
	Pairs          []ComparedPair `json:"pairs"`
	Note           string         `json:"note,omitempty"`
	Error          string         `json:"error,omitempty"`
}

// CompareSource describes one input. Width and Height are the upright picture in
// square pixels, so they can differ from the encoded size.
type CompareSource struct {
	Path     string  `json:"path"`
	Kind     string  `json:"kind,omitempty"` // still or video
	Width    int     `json:"width,omitempty"`
	Height   int     `json:"height,omitempty"`
	Aspect   float64 `json:"display_aspect,omitempty"`
	Duration float64 `json:"duration_seconds,omitempty"` // none for a still
	Frames   int     `json:"frame_count,omitempty"`
}

// ComparedPair is one row. Target is absent when no time was asked for, and a
// still counts as frame 0 at 0 seconds.
type ComparedPair struct {
	Target    *float64 `json:"target_seconds,omitempty"`
	RefIndex  int      `json:"ref_index"`
	RefTime   float64  `json:"ref_time_seconds"`
	CandIndex int      `json:"cand_index"`
	CandTime  float64  `json:"cand_time_seconds"`
}

// Compare writes one sheet that shows both inputs. The report is complete even
// when the error says what failed, and then no sheet was written.
func Compare(reference, candidate string, options CompareOptions) (CompareReport, error) {
	r := CompareReport{
		Status: "compared", Alignment: notJudged, Pairs: []ComparedPair{},
		Reference: CompareSource{Path: reference}, Candidate: CompareSource{Path: candidate},
	}
	err := r.compare(options)
	if err != nil {
		r.Status, r.Error = "FAIL", err.Error()
		r.Overlay = false
	}
	return r, err
}

func (r *CompareReport) compare(options CompareOptions) error {
	ref, err := openCompared("reference", &r.Reference)
	if err != nil {
		return err
	}
	defer ref.file.Close()
	cand, err := openCompared("candidate", &r.Candidate)
	if err != nil {
		return err
	}
	defer cand.file.Close()
	if err := r.choose(options); err != nil {
		return err
	}

	// Refuse an unusable target and a different shape before the slow scans.
	target, err := checkedTarget(options.Path, sheetInput{"reference", ref.file}, sheetInput{"candidate", cand.file})
	if err != nil {
		return fmt.Errorf("--out: %w", err)
	}
	defer target.folder.Close()
	for _, in := range []*comparedInput{ref, cand} {
		if err := in.measureShape(); err != nil {
			return err
		}
	}
	if err := r.judgeShape(ref.aspect, cand.aspect, options.AllowAspectChange); err != nil {
		return err
	}
	for _, in := range []*comparedInput{ref, cand} {
		if err := in.measureClock(); err != nil {
			return err
		}
	}
	if err := r.checkDurations(options.MaxDurationDiff); err != nil {
		return err
	}
	if err := r.pair(ref, cand, options); err != nil {
		return err
	}
	sheet, err := r.draw(ref, cand)
	if err != nil {
		return err
	}
	if err := target.encode(sheet); err != nil {
		return fmt.Errorf("--out: %w", err)
	}
	r.Output = options.Path
	return nil
}

// choose names the mode and refuses an option that this mode would ignore.
func (r *CompareReport) choose(options CompareOptions) error {
	r.Mode = r.Reference.Kind + "-" + r.Candidate.Kind
	switch {
	case r.Mode == "video-still":
		return errors.New("a video reference cannot be compared with a still candidate: pass the still as <reference> and the video as <candidate>")
	case r.Mode != "video-video" && len(options.At) > 0:
		return fmt.Errorf("--at needs two videos, and this is %s", r.Mode)
	case r.Mode != "video-video" && options.MaxDurationDiff != nil:
		return fmt.Errorf("--max-duration-diff-sec needs two videos, and this is %s", r.Mode)
	case r.Mode != "still-video" && options.Frame != nil:
		return fmt.Errorf("--frame needs a still reference and a video candidate, and this is %s", r.Mode)
	case r.Mode == "still-video" && options.Frame == nil:
		return errors.New("a still reference and a video candidate need --frame first, last or INDEX")
	}
	return nil
}

// judgeShape decides between an overlay and two padded columns. An edge overlay
// of two shapes would need a stretch, which invents differences. Exact rational
// arithmetic keeps boundary pairs such as 100x100 vs 98x100 inclusive at 2%.
func (r *CompareReport) judgeShape(refRat, candRat *big.Rat, allow bool) error {
	diff := new(big.Rat).Sub(refRat, candRat)
	diff.Abs(diff)
	larger := refRat
	if candRat.Cmp(refRat) > 0 {
		larger = candRat
	}
	gapRat := new(big.Rat).Quo(diff, larger)
	gap, _ := gapRat.Float64()
	limit := big.NewRat(2, 100)
	r.AspectChanged = gapRat.Cmp(limit) > 0
	ref, cand := r.Reference.Aspect, r.Candidate.Aspect
	switch {
	case r.AspectChanged && !allow:
		return fmt.Errorf("display aspects differ by %.2f%% (reference %.4f, candidate %.4f, limit 2%%): fix the framing, or use --allow-aspect-change to see both without an overlay", gap*100, ref, cand)
	case r.AspectChanged:
		r.Note = fmt.Sprintf("display aspects differ by %.2f%%: each picture is padded inside an equal box, never stretched, and there is no edge overlay", gap*100)
	case gap*compareTile >= 0.5: // enough to move an edge by a pixel
		r.Note = fmt.Sprintf("display aspects differ by %.2f%%: the candidate was scaled to the reference shape, so edges can shift slightly", gap*100)
	}
	r.Overlay = !r.AspectChanged
	return nil
}

func (r *CompareReport) checkDurations(limit *float64) error {
	if r.Mode != "video-video" {
		return nil
	}
	gap := microseconds(math.Abs(r.Reference.Duration - r.Candidate.Duration))
	r.UncomparedTail = gap
	if limit != nil && gap > *limit {
		return fmt.Errorf("durations differ by %gs (reference %gs, candidate %gs), more than --max-duration-diff-sec %g", gap, r.Reference.Duration, r.Candidate.Duration, *limit)
	}
	return nil
}
