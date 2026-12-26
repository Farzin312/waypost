package cli

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/verify"
)

// A contact sheet puts the whole film, or a few seconds of it, in one picture.
// ffmpeg only decodes: many builds cannot draw text, so the times are drawn here.
const (
	sheetTile    = 320 // longest side of one frame
	sheetColumns = 6
	sheetMost    = 96 // frames on one sheet
	sheetGap     = 4
	sheetDot     = 3 // pixels for each dot of a digit
	sheetLabel   = 5*sheetDot + 2*sheetGap
)

type sheetOptions struct {
	path       string
	fps        float64
	start, end float64 // no end means the whole video
}

type sheetReport struct {
	Path   string  `json:"path"`
	Frames int     `json:"frames"`
	FPS    float64 `json:"fps"`
	Start  float64 `json:"start_seconds"`
	End    float64 `json:"end_seconds"`
	Note   string  `json:"note,omitempty"`
}

func (r *sheetReport) String() string {
	text := fmt.Sprintf("%q frames=%d fps=%.4g range=%g-%gs", r.Path, r.Frames, r.FPS, r.Start, r.End)
	if r.Note != "" {
		text += "; " + r.Note
	}
	return text
}

func sheetPath(path string) bool {
	return slices.Contains([]string{".jpg", ".jpeg", ".png"}, strings.ToLower(filepath.Ext(path)))
}

func writeSheet(file *os.File, stream int, duration float64, options sheetOptions) (*sheetReport, error) {
	if err := sheetTarget(file, options.path); err != nil {
		return nil, fmt.Errorf("contact sheet: %w", err)
	}
	r := &sheetReport{Path: options.path, FPS: options.fps, Start: options.start, End: duration}
	if options.end > 0 {
		r.End = min(options.end, duration)
	}
	length := r.End - r.Start
	if length <= 0 {
		return nil, fmt.Errorf("contact sheet: --sheet-range starts at %gs but the video ends at %gs", r.Start, duration)
	}
	if length*r.FPS > sheetMost {
		r.FPS = sheetMost / length
		r.Note = fmt.Sprintf("spaced out from %g fps to fit %d frames; use --sheet-range for a closer look", options.fps, sheetMost)
	}
	// The small margin keeps 2.0000001 frames from becoming three.
	count := max(1, int(math.Ceil(length*r.FPS-1e-6)))

	// Frame k is the one on screen at start + k/fps. ffmpeg turns the picture
	// upright, so only its own output knows the shape of a frame.
	filter := fmt.Sprintf("trim=start=%.6f:end=%.6f,setpts=PTS-%.6f/TB,fps=%.9f:start_time=0:round=up,scale=iw*sar:ih,scale=%d:%d:force_original_aspect_ratio=decrease,setsar=1,format=rgb24",
		r.Start, r.End, r.Start, r.FPS, sheetTile, sheetTile)
	var tiles []*image.RGBA
	err := decodeMedia(file, "contact sheet", videoDemuxers, stream, []string{
		"-vf", filter, "-frames:v", fmt.Sprint(count), "-c:v", "ppm", "-f", "image2pipe"}, func(out io.Reader) (err error) {
		tiles, err = readTiles(out, count)
		return err
	})
	if err != nil {
		return nil, err
	}
	r.Frames = len(tiles)

	var encoded bytes.Buffer
	sheet := drawSheet(tiles, r.Start, r.FPS)
	if strings.EqualFold(filepath.Ext(r.Path), ".png") {
		err = png.Encode(&encoded, sheet)
	} else {
		err = jpeg.Encode(&encoded, sheet, &jpeg.Options{Quality: 90})
	}
	if err == nil {
		err = verify.WriteArtifact(r.Path, encoded.Bytes())
	}
	if err != nil {
		return nil, fmt.Errorf("contact sheet: %w", err)
	}
	return r, nil
}

// sheetTarget accepts a new file or an earlier picture in a folder that exists.
func sheetTarget(video *os.File, path string) error {
	if info, err := os.Stat(filepath.Dir(path)); err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("%q is not a folder", filepath.Dir(path))
	}
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%q is a link, a folder or a device, not a picture to replace", path)
	}
	if input, err := video.Stat(); err != nil || os.SameFile(info, input) {
		return errors.New("the sheet would replace the video")
	}
	return nil
}

func readTiles(r io.Reader, most int) ([]*image.RGBA, error) {
	in := bufio.NewReader(r)
	var tiles []*image.RGBA
	for {
		if _, err := in.Peek(1); err == io.EOF && len(tiles) > 0 {
			return tiles, nil
		} else if err != nil {
			return nil, errors.New("ffmpeg decoded no complete video frame for the contact sheet")
		}
		var kind string
		var width, height, depth int
		if _, err := fmt.Fscan(in, &kind, &width, &height, &depth); err != nil || kind != "P6" || depth != 255 ||
			width < 1 || height < 1 || width > sheetTile || height > sheetTile || len(tiles) == most {
			return nil, errors.New("ffmpeg returned an unexpected contact sheet frame")
		}
		pixels := make([]byte, 1+width*height*3) // one space ends the header
		if _, err := io.ReadFull(in, pixels); err != nil {
			return nil, fmt.Errorf("incomplete decoded frame: %w", err)
		}
		tile := image.NewRGBA(image.Rect(0, 0, width, height))
		for i := range width * height {
			copy(tile.Pix[i*4:], pixels[1+i*3:][:3])
			tile.Pix[i*4+3] = 255
		}
		tiles = append(tiles, tile)
	}
}

func drawSheet(tiles []*image.RGBA, start, fps float64) *image.RGBA {
	columns := min(sheetColumns, len(tiles))
	rows := (len(tiles) + columns - 1) / columns
	var cell image.Point
	for _, tile := range tiles {
		cell.X, cell.Y = max(cell.X, tile.Rect.Dx()+sheetGap), max(cell.Y, tile.Rect.Dy()+sheetLabel)
	}
	sheet := image.NewRGBA(image.Rect(0, 0, columns*cell.X, rows*cell.Y))
	draw.Draw(sheet, sheet.Rect, image.NewUniform(color.Gray{24}), image.Point{}, draw.Src)
	for i, tile := range tiles {
		at := image.Pt(i%columns*cell.X, i/columns*cell.Y)
		drawTime(sheet, at.Add(image.Pt(sheetGap, sheetGap)), start+float64(i)/fps)
		draw.Draw(sheet, tile.Rect.Add(at.Add(image.Pt(0, sheetLabel))), tile, image.Point{}, draw.Src)
	}
	return sheet
}

// sheetDigits are 3 dots wide and 5 high, one octal digit for each row.
var sheetDigits = map[rune]int{
	'0': 0o75557, '1': 0o26227, '2': 0o71747, '3': 0o71717, '4': 0o55711,
	'5': 0o74717, '6': 0o74757, '7': 0o71111, '8': 0o75757, '9': 0o75717, '.': 0o00002,
}

// drawTime writes seconds, the unit every video option takes.
func drawTime(sheet *image.RGBA, at image.Point, seconds float64) {
	for _, digit := range fmt.Sprintf("%.2f", seconds) {
		for dot := range 15 {
			if sheetDigits[digit]>>(14-dot)&1 == 1 {
				corner := at.Add(image.Pt(dot%3, dot/3).Mul(sheetDot))
				draw.Draw(sheet, image.Rectangle{corner, corner.Add(image.Pt(sheetDot, sheetDot))}, image.White, image.Point{}, draw.Src)
			}
		}
		at.X += 4 * sheetDot
	}
}
