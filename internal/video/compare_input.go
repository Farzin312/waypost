package video

import (
	"bufio"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"math/big"
	"os"
	"slices"
	"strconv"
	"strings"
)

// Each still demuxer reads one picture from the open file. An animated picture
// uses another demuxer and is refused.
const (
	stillDemuxers = "png_pipe,jpeg_pipe,webp_pipe"

	// maxComparePixels bounds decoded frame memory before RGBA flattening and scaling.
	maxComparePixels = 64_000_000
)

// comparedInput is one side of a comparison, opened once for every measurement.
type comparedInput struct {
	name   string
	file   *os.File
	source *CompareSource

	demuxers string
	stream   int
	fps      float64
	aspect   *big.Rat  // exact unrounded display aspect ratio
	times    []float64 // a still has one frame at 0
	duration float64
}

func checkComparePixels(width, height int) error {
	if !ValidSize(width, height) {
		return fmt.Errorf("invalid picture size %dx%d", width, height)
	}
	if int64(width)*int64(height) > maxComparePixels {
		return fmt.Errorf("picture %dx%d exceeds %d pixel comparison limit", width, height, maxComparePixels)
	}
	return nil
}

func openCompared(name string, source *CompareSource) (*comparedInput, error) {
	file, err := openVideo(source.Path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	in := &comparedInput{name: name, file: file, source: source}
	if err := in.identify(); err != nil {
		file.Close()
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return in, nil
}

// identify goes by the content, so a wrong file extension changes nothing.
func (in *comparedInput) identify() error {
	probe, err := probeMedia(in.file, stillDemuxers+","+videoDemuxers, "PNG, JPEG, still WebP, MOV/MP4, Matroska/WebM or AVI")
	if err != nil {
		return err
	}
	if slices.Contains(strings.Split(stillDemuxers, ","), probe.Format.Name) {
		in.demuxers, in.source.Kind = stillDemuxers, "still"
		if len(probe.Streams) != 1 {
			return errors.New("no usable picture found")
		}
		if err := checkComparePixels(probe.Streams[0].Width, probe.Streams[0].Height); err != nil {
			return err
		}
		return nil
	}
	var r Report
	if in.stream, err = r.check(probe, Expectation{}); err != nil {
		return err
	}
	if err := checkComparePixels(r.Width, r.Height); err != nil {
		return err
	}
	in.demuxers, in.source.Kind, in.fps = videoDemuxers, "video", r.FPS
	return nil
}

// measureShape asks ffmpeg for the first picture after it applied any rotation,
// because the tiles come from the same step. The header of this format carries
// the pixel shape as well.
func (in *comparedInput) measureShape() error {
	var height int
	var aspect *big.Rat
	err := decodeMedia(in.file, "comparison", in.demuxers, in.stream, []string{
		"-vf", "format=gray", "-frames:v", "1", "-f", "yuv4mpegpipe",
	}, func(out io.Reader) (err error) {
		lines := bufio.NewReader(out)
		header, err := lines.ReadSlice('\n')
		if err != nil {
			return errors.New("ffmpeg decoded no complete picture")
		}
		if height, aspect, err = parseShape(string(header)); err != nil {
			return err
		}
		_, err = io.Copy(io.Discard, lines)
		return err
	})
	if err != nil {
		return fmt.Errorf("%s: %w", in.name, err)
	}
	aspectFloat, _ := aspect.Float64()
	in.aspect = aspect
	in.source.Width, in.source.Height = max(1, int(math.Round(aspectFloat*float64(height)))), height
	in.source.Aspect = microseconds(aspectFloat)
	return nil
}

// parseShape returns the height in pixels and the exact rational display aspect.
func parseShape(header string) (height int, aspect *big.Rat, err error) {
	width := 0
	pixelNum, pixelDen := int64(1), int64(1)
	fields := strings.Fields(header)
	if len(fields) == 0 || fields[0] != "YUV4MPEG2" {
		return 0, nil, errors.New("ffmpeg returned an unexpected picture header")
	}
	for _, field := range fields[1:] {
		switch value := field[1:]; field[0] {
		case 'W':
			width, _ = strconv.Atoi(value)
		case 'H':
			height, _ = strconv.Atoi(value)
		case 'A':
			// 0:0 means the file does not say, and then pixels are square.
			x, y, _ := strings.Cut(value, ":")
			across, errX := strconv.ParseInt(x, 10, 64)
			down, errY := strconv.ParseInt(y, 10, 64)
			if errX == nil && errY == nil && across > 0 && down > 0 {
				pixelNum, pixelDen = across, down
			}
		}
	}
	if err := checkComparePixels(width, height); err != nil {
		return 0, nil, errors.New("invalid picture shape")
	}
	num := new(big.Int).Mul(big.NewInt(int64(width)), big.NewInt(pixelNum))
	den := new(big.Int).Mul(big.NewInt(int64(height)), big.NewInt(pixelDen))
	aspect = new(big.Rat).SetFrac(num, den)
	minRat, maxRat := big.NewRat(1, 65535), big.NewRat(65535, 1)
	if aspect.Cmp(minRat) < 0 || aspect.Cmp(maxRat) > 0 {
		return 0, nil, errors.New("invalid picture shape")
	}
	return height, aspect, nil
}

// measureClock reads every presentation time. A picture that changes shape part
// way would be stretched into the first shape, so it is refused.
func (in *comparedInput) measureClock() error {
	if in.source.Kind == "still" {
		in.times, in.source.Frames = []float64{0}, 1
		return nil
	}
	var first string
	times, duration, err := scanFrames(in.file, in.stream, in.fps, ",width,height,sample_aspect_ratio", func(frame int, printed string) error {
		var shape []string
		for field := range strings.SplitSeq(printed, "|") {
			key, _, _ := strings.Cut(field, "=")
			if key == "width" || key == "height" || key == "sample_aspect_ratio" {
				shape = append(shape, field)
			}
		}
		now := strings.Join(shape, "|")
		if frame == 0 {
			first = now
		}
		if now != first {
			return fmt.Errorf("the picture changes shape at frame %d, split it there and compare each part", frame)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("%s: %w", in.name, err)
	}
	if duration > decodeSeconds {
		return fmt.Errorf("%s: duration %gs exceeds %ds limit", in.name, microseconds(duration), decodeSeconds)
	}
	in.times, in.duration = times, duration
	in.source.Frames, in.source.Duration = len(times), microseconds(duration)
	return nil
}

// flatten puts a transparent picture on the dark ground before anything is
// scaled, so colour stored under transparent pixels never leaks into an edge.
var flatten = fmt.Sprintf("format=rgba,split[ground][picture];[ground]lutrgb=r=%d:g=%d:b=%d:a=255[ground];[ground][picture]overlay=format=rgb",
	compareGround.R, compareGround.G, compareGround.B)

// tiles decodes each frame once, at exactly this size, and returns them in the
// order of indices.
func (in *comparedInput) tiles(indices []int, width, height int) ([]*image.RGBA, error) {
	unique := slices.Clone(indices)
	slices.Sort(unique)
	unique = slices.Compact(unique)
	filter := fmt.Sprintf("%s,scale=%d:%d,setsar=1,format=rgb24", flatten, width, height)
	if in.source.Kind == "video" {
		// As on a sheet of source frames, number and time both have to agree.
		const rounding = 1.5e-6
		selectors := make([]string, len(unique))
		for i, n := range unique {
			selectors[i] = fmt.Sprintf("eq(n,%d)*between(t,%.7f,%.7f)", n, in.times[n]-rounding, in.times[n]+rounding)
		}
		filter = "setpts=PTS-STARTPTS,select='" + strings.Join(selectors, "+") + "'," + filter
	}
	var decoded []*image.RGBA
	err := decodeInput(in.file, "comparison", in.demuxers, in.stream, []string{"-reinit_filter", "0"}, []string{
		"-vf", filter, "-fps_mode", "passthrough", "-frames:v", strconv.Itoa(len(unique)), "-c:v", "ppm", "-f", "image2pipe",
	}, func(out io.Reader) (err error) {
		decoded, err = readTilesWithin(out, len(unique), compareTile)
		return err
	})
	if err == nil && len(decoded) != len(unique) {
		err = fmt.Errorf("decoded %d of %d frames at their measured times", len(decoded), len(unique))
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", in.name, err)
	}
	tiles := make([]*image.RGBA, len(indices))
	for i, n := range indices {
		j, _ := slices.BinarySearch(unique, n)
		tiles[i] = decoded[j]
	}
	return tiles, nil
}
