package video

import (
	"bufio"
	"bytes"
	"crypto/rand"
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
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// A contact sheet puts the whole film, or a few seconds of it, in one picture.
// ffmpeg only decodes: many builds cannot draw text, so the times are drawn here.
const (
	sheetTile    = 320 // longest side of one frame
	sheetColumns = 6
	sheetMost    = 96 // frames on one sheet
	sheetGap     = 4
	sheetDot     = 3 // pixels for each dot of a digit
	sheetDigit   = 4 * sheetDot
	sheetLabel   = 5*sheetDot + 2*sheetGap

	// SheetSlowest and SheetFastest bound SheetOptions.FPS.
	SheetSlowest = 0.0001 // frames a second; ffmpeg rounds far less to none
	SheetFastest = 1000.0
)

// SheetOptions says which frames go on a contact sheet, and where it is written.
type SheetOptions struct {
	Path       string
	FPS        float64
	Start, End float64     // no end means the whole video
	Frames     *FrameRange // exact source frames instead of FPS, Start and End
}

// SheetReport describes the contact sheet that was written.
type SheetReport struct {
	Path            string  `json:"path"`
	Frames          int     `json:"frames"`
	RequestedFrames int     `json:"requested_frames"`
	FPS             float64 `json:"fps,omitempty"` // none for source frames, which are not sampled
	Start           float64 `json:"start_seconds"`
	End             float64 `json:"end_seconds"`
	Note            string  `json:"note,omitempty"`

	SourceFrames []SourceFrame `json:"source_frames,omitempty"`
}

func (r *SheetReport) String() string {
	if n := len(r.SourceFrames); n > 0 {
		return fmt.Sprintf("%q frames=%d source_frames=%d-%d range=%g-%gs", r.Path, r.Frames, r.SourceFrames[0].Index, r.SourceFrames[n-1].Index, r.Start, r.End)
	}
	text := fmt.Sprintf("%q frames=%d fps=%.4g range=%g-%gs", r.Path, r.Frames, r.FPS, r.Start, r.End)
	if r.Note != "" {
		text += "; " + r.Note
	}
	return text
}

// IsSheetPath reports whether a contact sheet can be written in the format path names.
func IsSheetPath(path string) bool {
	return slices.Contains([]string{".jpg", ".jpeg", ".png"}, strings.ToLower(filepath.Ext(path)))
}

func (target *sheetTarget) writeSheet(file *os.File, stream int, duration float64, durationSource string, options SheetOptions, counts *FrameCounts) (*SheetReport, error) {
	var err error
	r := &SheetReport{Path: options.Path, FPS: options.FPS, Start: options.Start, End: duration}
	if options.End > 0 {
		r.End = min(options.End, duration)
	}
	length := r.End - r.Start
	if length <= 0 {
		return nil, fmt.Errorf("contact sheet: --sheet-range starts at %gs but the video ends at %gs", r.Start, duration)
	}
	if length*r.FPS > sheetMost {
		r.FPS = sheetMost / length
		r.Note = fmt.Sprintf("spaced out from %g fps to fit %d frames; use --sheet-range for a closer look", options.FPS, sheetMost)
	}
	// The small margin keeps 2.0000001 frames from becoming three.
	count := max(1, int(math.Ceil(length*r.FPS-1e-6)))
	r.RequestedFrames = count
	counts.SheetExpected = &count

	// Frame k is the one on screen at start + k/fps, so the frame before the start
	// has to reach the fps filter. Times are compared in microseconds, with one to
	// spare for rounding. Only ffmpeg knows the shape of an upright frame.
	filter := fmt.Sprintf("settb=AVTB,setpts=PTS-%d,fps=%.15g:start_time=0:round=up,%s",
		int64(math.Round(r.Start*1e6))+1, r.FPS, tileScale())
	var tiles []*image.RGBA
	err = decodeMedia(file, "contact sheet", videoDemuxers, stream, []string{
		"-vf", filter, "-frames:v", fmt.Sprint(count), "-c:v", "ppm", "-f", "image2pipe"}, func(out io.Reader) (err error) {
		tiles, err = readTiles(out, count)
		counts.SheetDecoded = new(len(tiles))
		return err
	})
	r.Frames = len(tiles)
	if err != nil {
		return nil, err
	}
	if r.Frames < count {
		short := fmt.Sprintf("decoded %d of %d requested frames", r.Frames, count)
		if durationSource == "video" && count-r.Frames >= 2 {
			return nil, fmt.Errorf("contact sheet: %s", short)
		}
		if r.Note != "" {
			r.Note += "; "
		}
		last := r.Start + float64(r.Frames-1)/r.FPS
		r.Note += fmt.Sprintf("%s; last tile at %ss", short, sheetTime(last, r.FPS))
	}

	if err := target.encode(drawSheet(tiles, r.Start, r.FPS)); err != nil {
		return nil, fmt.Errorf("contact sheet: %w", err)
	}
	return r, nil
}

func tileScale() string {
	return fmt.Sprintf("scale=w='if(gte(dar,1),%[1]d,max(1,round(%[1]d*dar)))':h='if(gte(dar,1),max(1,round(%[1]d/dar)),%[1]d)',setsar=1,format=rgb24", sheetTile)
}

func (target *sheetTarget) encode(sheet *image.RGBA) error {
	var encoded bytes.Buffer
	var err error
	if strings.EqualFold(filepath.Ext(target.path), ".png") {
		err = png.Encode(&encoded, sheet)
	} else {
		err = jpeg.Encode(&encoded, sheet, &jpeg.Options{Quality: 90})
	}
	if err != nil {
		return err
	}
	return target.publish(encoded.Bytes())
}

// sheetTarget is a file name in a folder that stays open, so the sheet lands in
// the folder that was checked even if its path is changed meanwhile.
type sheetTarget struct {
	path, name string
	folder     *os.Root
	inputs     []sheetInput
}

// sheetInput is an open file that the sheet is made from and must never replace.
type sheetInput struct {
	name string
	file *os.File
}

func checkedTarget(path string, inputs ...sheetInput) (*sheetTarget, error) {
	t, err := openSheetTarget(path)
	if err != nil {
		return nil, err
	}
	t.inputs = inputs
	if err := t.check(); err != nil {
		t.folder.Close()
		return nil, err
	}
	return t, nil
}

// Compare opened directories for new outputs, and file identities for
// existing ones. Keep these same directory handles through publication.
func (t *sheetTarget) separateFrom(other *sheetTarget) error {
	conflict := errors.New("--seam-strip and --contact-sheet need separate paths")
	a, err := t.folder.Stat(".")
	if err != nil {
		return err
	}
	b, err := other.folder.Stat(".")
	if err != nil {
		return err
	}
	fold := runtime.GOOS == "darwin" || runtime.GOOS == "windows"
	if os.SameFile(a, b) && (t.name == other.name || fold && strings.EqualFold(t.name, other.name)) {
		return conflict
	}
	first, err := t.folder.Lstat(t.name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	second, err := other.folder.Lstat(other.name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if first != nil && second != nil && os.SameFile(first, second) {
		return conflict
	}
	return nil
}

// openSheetTarget walks to the folder one step at a time and refuses links. It
// takes the path as written: cleaning it first would hide a link before "..".
// Only an administrator can put a link in the root of a Unix disk, and /tmp is
// one on macOS, so those are followed.
func openSheetTarget(path string) (*sheetTarget, error) {
	parts, err := splitSheetPath(path, runtime.GOOS == "windows")
	if err != nil {
		return nil, err
	}
	at := parts.anchor
	base, err := os.OpenRoot(at)
	if err != nil {
		return nil, err
	}
	// Every folder on the way stays open, so ".." goes back to the real one.
	way := []*os.Root{base}
	defer func() {
		for _, folder := range way {
			folder.Close()
		}
	}()
	for steps := parts.steps; len(steps) > 0; {
		step, here := steps[0], way[len(way)-1]
		steps = steps[1:]
		var next *os.Root
		switch {
		case step == ".":
			continue
		case step == ".." && len(way) > 1:
			here.Close()
			way = way[:len(way)-1]
			continue
		case step == "..":
			at = filepath.Join(at, "..") // the root of a disk is its own parent
			next, err = os.OpenRoot(at)
			if err == nil {
				here.Close()
				way[0] = next
				continue
			}
		default:
			if at == "/" && len(way) == 1 {
				if info, err := here.Lstat(step); err == nil && info.Mode()&fs.ModeSymlink != 0 {
					real, err := filepath.EvalSymlinks("/" + step)
					if err != nil {
						return nil, err
					}
					steps = append(strings.Split(real[1:], "/"), steps...)
					continue
				}
			}
			next, err = openFolder(here, step)
		}
		if err != nil {
			return nil, err
		}
		way = append(way, next)
	}
	folder := way[len(way)-1]
	way = way[:len(way)-1]
	return &sheetTarget{path: path, name: parts.name, folder: folder}, nil
}

func openFolder(parent *os.Root, name string) (*os.Root, error) {
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%q is a link or a file, not a folder", filepath.Join(parent.Name(), name))
	}
	folder, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if opened, err := folder.Stat("."); err != nil || !os.SameFile(info, opened) {
		folder.Close()
		return nil, fmt.Errorf("%q changed while opening", filepath.Join(parent.Name(), name))
	}
	return folder, nil
}

// check accepts a new file or an earlier picture.
func (t *sheetTarget) check() error {
	info, err := t.folder.Lstat(t.name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%q is a link, a folder or a device, not a picture to replace", t.path)
	}
	for _, input := range t.inputs {
		if source, err := input.file.Stat(); err != nil || os.SameFile(info, source) {
			return fmt.Errorf("the sheet would replace the %s", input.name)
		}
	}
	return nil
}

// publish checks everything again, because decoding can take minutes.
func (t *sheetTarget) publish(data []byte) error {
	now, err := openSheetTarget(t.path)
	if err != nil {
		return err
	}
	defer now.folder.Close()
	before, beforeErr := t.folder.Stat(".")
	after, afterErr := now.folder.Stat(".")
	if beforeErr != nil || afterErr != nil || !os.SameFile(before, after) {
		return fmt.Errorf("the folder of %q changed while the video was read", t.path)
	}
	temporary := ".waypost-output-" + rand.Text()
	file, err := t.folder.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer t.folder.Remove(temporary)
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close(), t.check()); err != nil {
		return err
	}
	return t.folder.Rename(temporary, t.name)
}

func readTiles(r io.Reader, most int) ([]*image.RGBA, error) {
	return readTilesWithin(r, most, sheetTile)
}

func readTilesWithin(r io.Reader, most, side int) ([]*image.RGBA, error) {
	in := bufio.NewReader(r)
	var tiles []*image.RGBA
	for {
		if _, err := in.Peek(1); err == io.EOF && len(tiles) > 0 {
			return tiles, nil
		} else if err != nil {
			return tiles, errors.New("ffmpeg decoded no complete video frame for the contact sheet")
		}
		var kind string
		var width, height, depth int
		if _, err := fmt.Fscan(in, &kind, &width, &height, &depth); err != nil || kind != "P6" || depth != 255 ||
			width < 1 || height < 1 || width > side || height > side || len(tiles) == most {
			return tiles, errors.New("ffmpeg returned an unexpected contact sheet frame")
		}
		pixels := make([]byte, 1+width*height*3) // one space ends the header
		if _, err := io.ReadFull(in, pixels); err != nil {
			return tiles, fmt.Errorf("incomplete decoded frame: %w", err)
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
	labels := make([]string, len(tiles))
	for i := range labels {
		labels[i] = sheetTime(start+float64(i)/fps, fps)
	}
	return drawTiles(tiles, labels, min(sheetColumns, len(tiles)))
}

func drawTiles(tiles []*image.RGBA, labels []string, columns int) *image.RGBA {
	rows := (len(tiles) + columns - 1) / columns
	var cell image.Point
	for i, tile := range tiles {
		cell.X = max(cell.X, tile.Rect.Dx()+sheetGap, len(labels[i])*sheetDigit+2*sheetGap)
		cell.Y = max(cell.Y, tile.Rect.Dy()+sheetLabel)
	}
	sheet := image.NewRGBA(image.Rect(0, 0, columns*cell.X, rows*cell.Y))
	draw.Draw(sheet, sheet.Rect, image.NewUniform(color.Gray{24}), image.Point{}, draw.Src)
	for i, tile := range tiles {
		at := image.Pt(i%columns*cell.X, i/columns*cell.Y)
		drawTime(sheet, at.Add(image.Pt(sheetGap, sheetGap)), labels[i])
		centre := (cell.X - sheetGap - tile.Rect.Dx()) / 2
		draw.Draw(sheet, tile.Rect.Add(at.Add(image.Pt(centre, sheetLabel))), tile, image.Point{}, draw.Src)
	}
	return sheet
}

// sheetTime gives seconds, the unit every video option takes, fine enough to
// tell neighbouring frames apart.
func sheetTime(seconds, fps float64) string {
	places := 2
	if fps > 100 {
		places = 3
	}
	return strconv.FormatFloat(seconds, 'f', places, 64)
}

// sheetDigits are 3 dots wide and 5 high, one octal digit for each row. The
// letters are the ones that a comparison needs for its columns.
var sheetDigits = map[rune]int{
	'0': 0o75557, '1': 0o26227, '2': 0o71747, '3': 0o71717, '4': 0o55711,
	'5': 0o74717, '6': 0o74757, '7': 0o71111, '8': 0o75757, '9': 0o75717, '.': 0o00002, ':': 0o02020,
	'A': 0o25755, 'C': 0o74447, 'D': 0o65556, 'E': 0o74647, 'F': 0o74644, 'G': 0o74557,
	'I': 0o72227, 'L': 0o44447, 'N': 0o65555, 'R': 0o65655, 'S': 0o34216, 'T': 0o72222,
}

func drawTime(sheet *image.RGBA, at image.Point, text string) {
	for _, digit := range text {
		for dot := range 15 {
			if sheetDigits[digit]>>(14-dot)&1 == 1 {
				corner := at.Add(image.Pt(dot%3, dot/3).Mul(sheetDot))
				draw.Draw(sheet, image.Rectangle{corner, corner.Add(image.Pt(sheetDot, sheetDot))}, image.White, image.Point{}, draw.Src)
			}
		}
		at.X += sheetDigit
	}
}
