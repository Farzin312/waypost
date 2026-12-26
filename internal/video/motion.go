package video

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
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
	motionMaxPairs = decodeSeconds * motionFPS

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

// Hold is a stretch the caller declared intentional, with a written reason.
type Hold struct {
	Start  float64 `json:"start_seconds"`
	End    float64 `json:"end_seconds"`
	Reason string  `json:"reason"`
}

// MotionOptions sets how much of a film must move and how long it may stand still.
type MotionOptions struct {
	Mode     string
	MinRatio float64
	MaxStill float64
	Holds    []Hold
}

// MotionReport measures how much of a film moves.
type MotionReport struct {
	Mode             string  `json:"mode"`
	MinAnimatedRatio float64 `json:"min_animated_ratio"`
	MaxStillSeconds  float64 `json:"max_still_seconds"`
	AnimatedRatio    float64 `json:"animated_ratio"` // of measurable seconds, 0 when there are none
	Measurable       float64 `json:"measurable_seconds"`
	Animated         float64 `json:"animated_seconds"`
	CameraOnly       float64 `json:"camera_only_seconds"`
	Frozen           float64 `json:"frozen_seconds"`
	Unknown          float64 `json:"unknown_seconds"`
	DeclaredHold     float64 `json:"declared_hold_seconds"`
	MaxStaticRun     float64 `json:"max_static_run_seconds"`
	MaxStaticStart   float64 `json:"max_static_run_start_seconds"`
	Holds            []Hold  `json:"declared_holds,omitempty"`
}

// ParseHold reads START-END:REASON.
func ParseHold(value string) (Hold, error) {
	span, reason, _ := strings.Cut(value, ":")
	from, to, _ := strings.Cut(span, "-")
	start, startErr := ParseDecimal(from)
	end, endErr := ParseDecimal(to)
	reason = strings.TrimSpace(reason)
	if startErr != nil || endErr != nil || end <= start || reason == "" {
		return Hold{}, errors.New("expected START-END:REASON in seconds with a written reason")
	}
	return Hold{start, end, reason}, nil
}

// ParseDecimal accepts plain non-negative decimals, so NaN, Inf and exponents
// can never disable a threshold.
func ParseDecimal(s string) (float64, error) {
	if s == "" || len(s) > 32 || strings.Trim(s, "0123456789.") != "" {
		return 0, errors.New("expected a non-negative decimal")
	}
	return strconv.ParseFloat(s, 64)
}

func analyseMotion(file *os.File, stream int, options MotionOptions) (*MotionReport, error) {
	var classes []motionClass
	err := decodeMedia(file, "motion", videoDemuxers, stream, []string{
		"-vf", fmt.Sprintf("fps=%d,scale=%d:%d,format=gray", motionFPS, motionWidth, motionHeight),
		"-f", "rawvideo"}, func(r io.Reader) (err error) {
		classes, err = classifyMotion(r, options.Holds)
		return err
	})
	if err != nil {
		return nil, err
	}
	report := summariseMotion(classes, options)
	return report, report.judge()
}

func classifyMotion(r io.Reader, holds []Hold) ([]motionClass, error) {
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
		held := slices.ContainsFunc(holds, func(h Hold) bool {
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

func summariseMotion(classes []motionClass, options MotionOptions) *MotionReport {
	r := &MotionReport{Mode: options.Mode, MinAnimatedRatio: options.MinRatio, MaxStillSeconds: options.MaxStill, Holds: options.Holds}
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

func (r *MotionReport) String() string {
	ratio := "n/a"
	if r.Measurable > 0 {
		ratio = fmt.Sprintf("%.0f%%", math.Floor(r.AnimatedRatio*100))
	}
	return fmt.Sprintf("animated=%s camera_only=%.1fs frozen=%.1fs max_static_run=%.1fs unknown=%.1fs declared_hold=%.1fs",
		ratio, r.CameraOnly, r.Frozen, r.MaxStaticRun, r.Unknown, r.DeclaredHold)
}

func (r *MotionReport) judge() error {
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
