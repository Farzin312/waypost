package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The motion check asks one question: did anything move that the camera did
// not? freezedetect and mpdecimate miss a Ken Burns slideshow because a slow
// zoom changes every pixel. Here one affine camera (pan, zoom, rotation, shear)
// is fitted to each sampled pair and only movement it cannot explain counts.
//
// One camera explains one plane. A still cut into layers that slide at
// different speeds (2.5D parallax) therefore reads as animated. So can a grain,
// flicker or particle overlay on a still. Those need a source log for each shot
// and a person watching.
const (
	motionWidth    = 320
	motionHeight   = 180
	motionFPS      = 2
	motionStep     = 1.0 / motionFPS
	motionMaxPairs = 4 * 3600 * motionFPS // four hours; longer input fails, never truncates
	motionTimeout  = 15 * time.Minute

	motionCols, motionRows = 16, 9
	motionBlock            = 16
	motionLeft             = (motionWidth - motionCols*motionBlock) / 2 // 10%, inside the 8% border
	motionTop              = (motionHeight - motionRows*motionBlock) / 2
	motionSearch           = 10
	motionCoarse           = 4 // whole-frame pan search runs at quarter size

	motionFrozenMAD   = 1.0
	motionTexture     = 36.0
	motionMinBlocks   = 6
	motionResidual    = 1.25
	motionIndependent = 0.04
	motionWarpedMAD   = 2.5
)

type motionClass int

const (
	motionFrozen motionClass = iota
	motionCameraOnly
	motionAnimated
	motionLowTexture
	motionHeld
)

type motionHold struct {
	Start  float64 `json:"start_seconds"`
	End    float64 `json:"end_seconds"`
	Reason string  `json:"reason"`
}

type motionOptions struct {
	mode     string
	minRatio float64
	maxStill float64
	holds    []motionHold
}

type motionReport struct {
	Mode             string       `json:"mode"`
	MinAnimatedRatio float64      `json:"min_animated_ratio"`
	MaxStillSeconds  float64      `json:"max_still_seconds"`
	AnimatedRatio    float64      `json:"animated_ratio"` // of measurable seconds, 0 when there are none
	Measurable       float64      `json:"measurable_seconds"`
	Animated         float64      `json:"animated_seconds"`
	CameraOnly       float64      `json:"camera_only_seconds"`
	Frozen           float64      `json:"frozen_seconds"`
	Unknown          float64      `json:"unknown_seconds"`
	DeclaredHold     float64      `json:"declared_hold_seconds"`
	MaxStaticRun     float64      `json:"max_static_run_seconds"`
	MaxStaticStart   float64      `json:"max_static_run_start_seconds"`
	Holds            []motionHold `json:"declared_holds,omitempty"`
}

func parseMotionHold(value string) (motionHold, error) {
	span, reason, _ := strings.Cut(value, ":")
	from, to, _ := strings.Cut(span, "-")
	start, startErr := motionNumber(from)
	end, endErr := motionNumber(to)
	reason = strings.TrimSpace(reason)
	if startErr != nil || endErr != nil || end <= start || reason == "" {
		return motionHold{}, errors.New("expected START-END:REASON in seconds with a written reason")
	}
	return motionHold{start, end, reason}, nil
}

// motionNumber accepts plain non-negative decimals, so NaN, Inf and exponents
// can never disable a threshold.
func motionNumber(s string) (float64, error) {
	if s == "" || len(s) > 32 || strings.Trim(s, "0123456789.") != "" {
		return 0, errors.New("expected a non-negative decimal")
	}
	return strconv.ParseFloat(s, 64)
}

// analyseMotion reads an already-checked regular file on stdin, exactly like
// probeVideo. The pathname never reaches ffmpeg. MOV external references stay
// off by default; ffmpeg rejects those MOV-only options for Matroska and AVI.
func analyseMotion(file *os.File, stream int, options motionOptions) (*motionReport, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), motionTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-nostdin",
		"-protocol_whitelist", "fd", "-format_whitelist", "mov,matroska,webm,avi",
		"-i", "fd:", "-map", "0:"+strconv.Itoa(stream),
		"-vf", fmt.Sprintf("fps=%d,scale=%d:%d,format=gray", motionFPS, motionWidth, motionHeight),
		"-f", "rawvideo", "pipe:1")
	var diagnostics videoOutput
	cmd.Stdin, cmd.Stderr = file, &diagnostics
	cmd.WaitDelay = time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, errors.New("motion check requires local ffmpeg on PATH with fd support")
		}
		return nil, fmt.Errorf("start ffmpeg: %w", err)
	}
	classes, readErr := classifyMotion(stdout, options.holds)
	if readErr != nil {
		cancel()
	}
	waitErr := cmd.Wait()
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return nil, fmt.Errorf("ffmpeg timed out: %w", ctx.Err())
	case readErr != nil:
		return nil, readErr
	case waitErr != nil || diagnostics.overflow || diagnostics.buf.Len() != 0:
		return nil, errors.New("ffmpeg could not decode the whole video cleanly, so motion was not judged")
	}
	report := summariseMotion(classes, options)
	return report, report.judge()
}

func classifyMotion(r io.Reader, holds []motionHold) ([]motionClass, error) {
	prev, cur := make([]byte, motionWidth*motionHeight), make([]byte, motionWidth*motionHeight)
	var classes []motionClass
	if _, err := io.ReadFull(r, prev); err != nil {
		return nil, errors.New("ffmpeg decoded no complete video frame")
	}
	for {
		_, err := io.ReadFull(r, cur)
		if err == io.EOF {
			return classes, nil
		}
		if err != nil {
			return nil, fmt.Errorf("incomplete decoded frame: %w", err)
		}
		if len(classes) == motionMaxPairs {
			return nil, errors.New("video is longer than the four-hour motion limit; check it in parts")
		}
		start := float64(len(classes)) * motionStep
		held := slices.ContainsFunc(holds, func(h motionHold) bool {
			return h.Start <= start && start+motionStep <= h.End
		})
		class := motionHeld
		if !held {
			class = classifyMotionPair(prev, cur)
		}
		classes = append(classes, class)
		prev, cur = cur, prev
	}
}

func summariseMotion(classes []motionClass, options motionOptions) *motionReport {
	r := &motionReport{Mode: options.mode, MinAnimatedRatio: options.minRatio, MaxStillSeconds: options.maxStill, Holds: options.holds}
	run := 0.0
	for i, class := range classes {
		static := false
		switch class {
		case motionFrozen:
			r.Frozen += motionStep
			static = true
		case motionCameraOnly:
			r.CameraOnly += motionStep
			static = true
		case motionAnimated:
			r.Animated += motionStep
		case motionLowTexture:
			r.Unknown += motionStep
		case motionHeld:
			r.DeclaredHold += motionStep
		}
		if !static {
			run = 0
			continue
		}
		run += motionStep
		if run > r.MaxStaticRun {
			r.MaxStaticRun = run
			r.MaxStaticStart = float64(i+1)*motionStep - run
		}
	}
	r.Measurable = r.Frozen + r.CameraOnly + r.Animated
	if r.Measurable > 0 {
		r.AnimatedRatio = r.Animated / r.Measurable
	}
	return r
}

func (r *motionReport) String() string {
	ratio := "n/a"
	if r.Measurable > 0 {
		ratio = fmt.Sprintf("%.0f%%", math.Floor(r.AnimatedRatio*100))
	}
	return fmt.Sprintf("animated=%s camera_only=%.1fs frozen=%.1fs max_static_run=%.1fs unknown=%.1fs declared_hold=%.1fs",
		ratio, r.CameraOnly, r.Frozen, r.MaxStaticRun, r.Unknown, r.DeclaredHold)
}

func (r *motionReport) judge() error {
	const remedy = "replace the stills with real animation or footage, or declare an intentional hold with --allow-hold START-END:REASON"
	switch {
	case r.Measurable == 0 && r.Unknown == 0 && r.DeclaredHold > 0:
		return nil // every sampled moment is a hold with a written reason
	case r.Measurable == 0:
		return fmt.Errorf("motion check found nothing measurable (%s); the clip is too short or too plain to judge", r)
	case r.Unknown > r.Measurable:
		return fmt.Errorf("motion check could not judge most of the clip (%s); declare intentional blank stretches with --allow-hold START-END:REASON", r)
	case r.MaxStaticRun > r.MaxStillSeconds:
		return fmt.Errorf("still image from %.1fs to %.1fs exceeds the %gs limit for %s (%s); %s",
			r.MaxStaticStart, r.MaxStaticStart+r.MaxStaticRun, r.MaxStillSeconds, r.Mode, r, remedy)
	case r.AnimatedRatio < r.MinAnimatedRatio:
		return fmt.Errorf("only %.1f%% of the measurable video moves independently of the camera, %s needs %g%% (%s); %s",
			r.AnimatedRatio*100, r.Mode, r.MinAnimatedRatio*100, r, remedy)
	}
	return nil
}

type motionVector struct{ x, y, dx, dy float64 }

func classifyMotionPair(prev, cur []byte) motionClass {
	total := 0
	for i, p := range prev {
		total += absDiff(p, cur[i])
	}
	frozen := float64(total)/float64(len(prev)) < motionFrozenMAD

	var textured [][2]int
	for row := range motionRows {
		for col := range motionCols {
			x, y := motionLeft+col*motionBlock, motionTop+row*motionBlock
			if motionVariance(prev, x, y) > motionTexture {
				textured = append(textured, [2]int{x, y})
			}
		}
	}
	switch {
	case frozen && len(textured) == 0:
		return motionLowTexture // black or a plain card: no evidence either way
	case frozen:
		return motionFrozen
	case len(textured) < motionMinBlocks:
		return motionLowTexture
	}

	panX, panY := motionPan(prev, cur)
	var vectors []motionVector
	for _, block := range textured {
		if v, ok := matchMotionBlock(prev, cur, block[0], block[1], panX, panY); ok {
			vectors = append(vectors, v)
		}
	}
	if len(vectors) < motionMinBlocks {
		return motionLowTexture // too much left the frame to judge
	}
	camera := fitMotionCamera(vectors)
	independent := 0
	for _, v := range vectors {
		if camera.residual(v) > motionResidual {
			independent++
		}
	}
	if float64(independent) < motionIndependent*float64(len(vectors)) && camera.warpedMAD(prev, cur) < motionWarpedMAD {
		return motionCameraOnly
	}
	return motionAnimated
}

func absDiff(a, b byte) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

func motionVariance(frame []byte, x, y int) float64 {
	sum, squares := 0, 0
	for row := y; row < y+motionBlock; row++ {
		for _, p := range frame[row*motionWidth+x : row*motionWidth+x+motionBlock] {
			sum += int(p)
			squares += int(p) * int(p)
		}
	}
	const n = motionBlock * motionBlock
	mean := float64(sum) / n
	return float64(squares)/n - mean*mean
}

// motionPan finds the dominant whole-frame shift at quarter size. It only
// centres the block search, so a quick pan across a still stays in range.
func motionPan(prev, cur []byte) (int, int) {
	const w, h = motionWidth / motionCoarse, motionHeight / motionCoarse
	shrink := func(frame []byte) []byte {
		small := make([]byte, w*h)
		for y := range h {
			for x := range w {
				sum := 0
				for dy := range motionCoarse {
					for dx := range motionCoarse {
						sum += int(frame[(y*motionCoarse+dy)*motionWidth+x*motionCoarse+dx])
					}
				}
				small[y*w+x] = byte(sum / (motionCoarse * motionCoarse))
			}
		}
		return small
	}
	a, b := shrink(prev), shrink(cur)
	score := func(dx, dy int) float64 {
		sum, n := 0, 0
		for y := max(0, -dy); y < min(h, h-dy); y++ {
			for x := max(0, -dx); x < min(w, w-dx); x++ {
				sum += absDiff(a[y*w+x], b[(y+dy)*w+x+dx])
				n++
			}
		}
		return float64(sum) / float64(n)
	}
	bestX, bestY, best := 0, 0, score(0, 0)
	for dy := -h / 4; dy <= h/4; dy++ {
		for dx := -w / 4; dx <= w/4; dx++ {
			if s := score(dx, dy); s < best {
				bestX, bestY, best = dx, dy, s
			}
		}
	}
	return bestX * motionCoarse, bestY * motionCoarse
}

func motionSAD(prev, cur []byte, x, y, dx, dy, limit int) int {
	sum := 0
	for row := range motionBlock {
		a := prev[(y+row)*motionWidth+x:][:motionBlock]
		b := cur[(y+dy+row)*motionWidth+x+dx:][:motionBlock]
		for i, p := range a {
			sum += absDiff(p, b[i])
		}
		if sum >= limit {
			return sum
		}
	}
	return sum
}

// matchMotionBlock searches +-motionSearch pixels around the pan, then refines
// the winner below one pixel. It reports false when the block left the frame.
func matchMotionBlock(prev, cur []byte, x, y, panX, panY int) (motionVector, bool) {
	inside := func(dx, dy int) bool {
		return x+dx >= 0 && x+dx+motionBlock <= motionWidth && y+dy >= 0 && y+dy+motionBlock <= motionHeight
	}
	if !inside(panX, panY) {
		return motionVector{}, false
	}
	bestX, bestY := panX, panY
	best := motionSAD(prev, cur, x, y, panX, panY, math.MaxInt)
	for dy := panY - motionSearch; dy <= panY+motionSearch; dy++ {
		for dx := panX - motionSearch; dx <= panX+motionSearch; dx++ {
			if !inside(dx, dy) {
				continue
			}
			if sad := motionSAD(prev, cur, x, y, dx, dy, best); sad < best {
				bestX, bestY, best = dx, dy, sad
			}
		}
	}
	refine := func(stepX, stepY int) float64 {
		if !inside(bestX-stepX, bestY-stepY) || !inside(bestX+stepX, bestY+stepY) {
			return 0
		}
		before := motionSAD(prev, cur, x, y, bestX-stepX, bestY-stepY, math.MaxInt)
		after := motionSAD(prev, cur, x, y, bestX+stepX, bestY+stepY, math.MaxInt)
		slope := max(before, after) - best
		if slope <= 0 {
			return 0
		}
		return max(-0.5, min(0.5, float64(before-after)/float64(2*slope)))
	}
	const centre = float64(motionBlock-1) / 2
	return motionVector{float64(x) + centre, float64(y) + centre, float64(bestX) + refine(1, 0), float64(bestY) + refine(0, 1)}, true
}

// motionCamera maps a pixel (relative to the frame centre) to its displacement.
type motionCamera struct{ x, y [3]float64 }

func (c motionCamera) at(x, y float64) (float64, float64) {
	x, y = x-motionWidth/2, y-motionHeight/2
	return c.x[0]*x + c.x[1]*y + c.x[2], c.y[0]*x + c.y[1]*y + c.y[2]
}

func (c motionCamera) residual(v motionVector) float64 {
	dx, dy := c.at(v.x, v.y)
	return math.Hypot(v.dx-dx, v.dy-dy)
}

// fitMotionCamera is least squares, refitted once without the worst fifth so a
// moving subject does not drag the camera with it.
func fitMotionCamera(vectors []motionVector) motionCamera {
	camera := solveMotionCamera(vectors)
	kept := slices.Clone(vectors)
	slices.SortStableFunc(kept, func(a, b motionVector) int {
		ra, rb := camera.residual(a), camera.residual(b)
		switch {
		case ra < rb:
			return -1
		case ra > rb:
			return 1
		}
		return 0
	})
	return solveMotionCamera(kept[:len(kept)-len(kept)/5])
}

func solveMotionCamera(vectors []motionVector) motionCamera {
	var m [3][5]float64 // normal equations with one right-hand side per axis
	for _, v := range vectors {
		basis := [3]float64{v.x - motionWidth/2, v.y - motionHeight/2, 1}
		for i := range 3 {
			for j := range 3 {
				m[i][j] += basis[i] * basis[j]
			}
			m[i][3] += basis[i] * v.dx
			m[i][4] += basis[i] * v.dy
		}
	}
	n := m[2][2]
	meanX, meanY := m[2][3]/n, m[2][4]/n
	for col := range 3 {
		pivot := col
		for row := col + 1; row < 3; row++ {
			if math.Abs(m[row][col]) > math.Abs(m[pivot][col]) {
				pivot = row
			}
		}
		m[col], m[pivot] = m[pivot], m[col]
		if math.Abs(m[col][col]) < 1e-6 {
			// Blocks on one line cannot fix a full affine; fall back to a pan.
			return motionCamera{[3]float64{0, 0, meanX}, [3]float64{0, 0, meanY}}
		}
		for row := range 3 {
			if row == col {
				continue
			}
			scale := m[row][col] / m[col][col]
			for k := col; k < 5; k++ {
				m[row][k] -= scale * m[col][k]
			}
		}
	}
	var c motionCamera
	for i := range 3 {
		c.x[i], c.y[i] = m[i][3]/m[i][i], m[i][4]/m[i][i]
	}
	return c
}

// warpedMAD is what remains of the interior after undoing the camera. Each pixel
// is compared with the range of the four it lands between (Birchfield-Tomasi)
// rather than one interpolated value: resampling alone leaves a plain MAD of 2
// to 4.5 on a zoomed, finely painted still, which hid real slideshows.
func (c motionCamera) warpedMAD(prev, cur []byte) float64 {
	sum, n := 0, 0
	for y := motionTop; y < motionHeight-motionTop; y++ {
		for x := motionLeft; x < motionWidth-motionLeft; x++ {
			dx, dy := c.at(float64(x), float64(y))
			sx, sy := float64(x)+dx, float64(y)+dy
			if !(sx >= 0 && sy >= 0 && sx < motionWidth-1 && sy < motionHeight-1) {
				continue
			}
			ix, iy := int(sx), int(sy)
			i := iy*motionWidth + ix
			p, q, r, t := cur[i], cur[i+1], cur[i+motionWidth], cur[i+motionWidth+1]
			want := int(prev[y*motionWidth+x])
			sum += max(0, int(min(p, q, r, t))-want, want-int(max(p, q, r, t)))
			n++
		}
	}
	if n == 0 {
		return math.Inf(1)
	}
	return float64(sum) / float64(n)
}
