package cli

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/video"
)

const compareTile = 480

// Nothing in the output may read as a grade.
var graded = regexp.MustCompile(`(?i)\bpass\b|score|similar|percent|match|\bssim\b|\bpsnr\b`)

// compare runs the command as JSON. On success it reads the sheet back, and on
// failure it checks that no sheet was written.
func compare(t *testing.T, failure, ref, cand string, args ...string) (video.CompareReport, image.Image) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sheet.png")
	var out bytes.Buffer
	err := runVideo(append([]string{"compare", ref, cand, "--json", "--out", path}, args...), &out)
	var r video.CompareReport
	if decodeErr := json.Unmarshal(out.Bytes(), &r); decodeErr != nil {
		t.Fatal(decodeErr, out.String(), err)
	}
	if r.Alignment != "NOT judged" {
		t.Errorf("alignment is %q", r.Alignment)
	}
	if failure != "" {
		if err == nil || r.Status != "FAIL" || r.Error != err.Error() || !strings.Contains(r.Error, failure) || r.Output != "" || r.Overlay {
			t.Fatalf("want failure %q, got %v\n%s", failure, err, out.String())
		}
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("a failed comparison left a sheet: %v", err)
		}
		return r, nil
	}
	if err != nil || r.Status != "compared" || r.Output != path || r.Error != "" {
		t.Fatalf("%v\n%s", err, out.String())
	}
	var fields map[string]any
	if err := json.Unmarshal(out.Bytes(), &fields); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"status", "alignment", "mode", "output", "overlay", "aspect_changed", "reference", "candidate", "tile_width", "tile_height", "pairs"} {
		if _, ok := fields[name]; !ok {
			t.Errorf("no %q in the report", name)
		}
	}
	for _, private := range []string{path, ref, cand} {
		out = *bytes.NewBufferString(strings.ReplaceAll(out.String(), private, ""))
	}
	if found := graded.FindString(out.String()); found != "" {
		t.Errorf("the report grades the pictures with %q:\n%s", found, out.String())
	}
	sheet := readSheet(t, path, "png")
	columns := map[bool]int{true: 3, false: 2}[r.Overlay]
	want := image.Pt(columns*(r.TileWidth+sheetGap), len(r.Pairs)*(r.TileHeight+sheetLabel))
	if got := sheet.Bounds().Size(); got != want {
		t.Errorf("the sheet is %v, want %v", got, want)
	}
	return r, sheet
}

// tileAt reads a pixel at a fraction of one tile.
func tileAt(r video.CompareReport, sheet image.Image, column, row int, x, y float64) color.RGBA {
	at := image.Pt(column*(r.TileWidth+sheetGap)+int(x*float64(r.TileWidth)), row*(r.TileHeight+sheetLabel)+sheetLabel+int(y*float64(r.TileHeight)))
	return color.RGBAModel.Convert(sheet.At(at.X, at.Y)).(color.RGBA)
}

func near(got, want color.RGBA) bool {
	const most = 24 // lossy pictures
	return absInt(int(got.R)-int(want.R)) <= most && absInt(int(got.G)-int(want.G)) <= most && absInt(int(got.B)-int(want.B)) <= most
}

func absInt(n int) int { return max(n, -n) }

var (
	red    = color.RGBA{255, 0, 0, 255}
	blue   = color.RGBA{0, 0, 255, 255}
	ground = color.RGBA{18, 18, 22, 255}
)

// halves is red on the left and blue on the right.
func halves(width, height int) *image.NRGBA {
	picture := image.NewNRGBA(image.Rect(0, 0, width, height))
	draw.Draw(picture, picture.Rect, image.NewUniform(red), image.Point{}, draw.Src)
	draw.Draw(picture, image.Rect(width/2, 0, width, height), image.NewUniform(blue), image.Point{}, draw.Src)
	return picture
}

func writeStill(t *testing.T, name string, picture image.Image) string {
	t.Helper()
	var out bytes.Buffer
	var err error
	if strings.HasSuffix(name, ".png") {
		err = png.Encode(&out, picture)
	} else {
		err = jpeg.Encode(&out, picture, &jpeg.Options{Quality: 95})
	}
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), name)
	mustWriteFile(t, path, out.String())
	return path
}

// turnJPEG adds the EXIF tag for a camera held on its side: show it a quarter
// turn clockwise.
func turnJPEG(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const exif = "Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x06\x00\x00\x00\x00\x00\x00"
	turned := filepath.Join(t.TempDir(), "turned.jpg")
	mustWriteFile(t, turned, string(raw[:2])+"\xff\xe1\x00"+string(rune(len(exif)+2))+exif+string(raw[2:]))
	return turned
}

// Small WebP files, because Go has no encoder and many ffmpeg builds have none.
const (
	webpClear  = "UklGRi4AAABXRUJQVlA4TCIAAAAvH8ADEBcw//M//wKCIv9HC9ANRNo2KuvveF7PI/ofsOoX"                                                                                                                                      // 32x16, red then transparent white
	webpTurned = "UklGRm4AAABXRUJQVlA4WAoAAAAIAAAAHwAADwAAVlA4TBkAAAAvH8ADAA8Q87//8x8OBAJJ/tIDLBDR/yheAEVYSUYuAAAATU0AKgAAABBFeGlmTWV0YQACARIAAwAAAAEABgAAAhMAAwAAAAEAAQAAAAAAAA=="                                              // 32x16, red then blue, a quarter turn
	webpAnim   = "UklGRqgAAABXRUJQVlA4WAoAAAASAAAAHwAADwAAQU5JTQYAAAAAAAAAAABBTk1GOgAAAAAAAAAAAB8AAA8AAGQAAABWUDhMIgAAAC8fwAMQFzD/8z//AoIi/0cL0A1E2jYq6+94Xs8j+h+w6hdBTk1GOgAAAAAAAAAAAB8AAA8AAGQAAABWUDhMIgAAAC8fwAMQFzD/8z//AoIi/0cL0A1E2jYq6+94Xs8j+h+w6hc=" // 32x16, 2-frame animated WebP
)

func writeWebP(t *testing.T, encoded string) string {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "still.webp")
	mustWriteFile(t, path, string(raw))
	return path
}

func TestVideoCompareInputs(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, args := range [][]string{{"--help"}, {"compare", "--help"}, {"compare", "-h"}} {
		var out bytes.Buffer
		if err := runVideo(args, &out); err != nil || !strings.Contains(out.String(), videoCompareUsage) || strings.Contains(out.String(), videoUsage) != (len(args) == 1) {
			t.Error(args, out.String(), err)
		}
	}
	var many strings.Builder
	for i := range video.MaxComparePairs + 1 {
		fmt.Fprintf(&many, " --at %d", i)
	}
	for flags, want := range map[string]string{
		"":                                       "needs --out",
		"--out s.gif":                            "--out needs a .jpg, .jpeg or .png path",
		"--out s.png extra":                      "usage:",
		"--out s.png --format yaml":              "usage:",
		"--out s.png --at -1":                    "non-negative",
		"--out s.png --at NaN":                   "non-negative",
		"--out s.png --frame middle":             "expected first, last",
		"--out s.png --frame -1":                 "expected first, last",
		"--out s.png --frame 0 --at 1":           "cannot be combined with --at",
		"--out s.png --max-duration-diff-sec":    "needs an argument",
		"--out s.png --max-duration-diff-sec=-1": "non-negative",
		"--out s.png --threshold 0.9":            "not defined",
	} {
		err := runVideo(append([]string{"compare", "missing.png", "missing.mp4"}, strings.Fields(flags)...), io.Discard)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "local regular file") {
			t.Errorf("%q: want %q before opening input, got %v", flags, want, err)
		}
	}
	for _, args := range [][]string{{"compare"}, {"compare", "a.png"}, {"compare", "a.png", "--out", "s.png"}, {"compare", "--out", "s.png", "a.png", "b.png"}, {"contrast"}} {
		if err := runVideo(args, io.Discard); err == nil || !strings.Contains(err.Error(), videoCompareUsage) {
			t.Errorf("%v got %v", args, err)
		}
	}
	// Usage errors print plain text (not JSON), matching video check.
	var usageBuf bytes.Buffer
	if err := runVideo([]string{"compare", "a.png", "b.png", "--json", "--out", "s.png", "--frame", "first", "--at", "0"}, &usageBuf); err == nil || usageBuf.Len() != 0 {
		t.Errorf("usage error under --json: err=%v stdout=%q", err, usageBuf.String())
	}
	file := filepath.Join(t.TempDir(), "still.png")
	mustWriteFile(t, file, "data")
	compare(t, "reference: expected a local regular file", "https://example.org/a.png", file)
}

func TestVideoCompareStills(t *testing.T) {
	t.Parallel()
	media := motionMedia(t)
	picture := halves(320, 160)
	sharp, soft := writeStill(t, "a.png", picture), writeStill(t, "a.jpg", picture)

	t.Run("PNG and JPEG", func(t *testing.T) {
		r, sheet := compare(t, "", sharp, soft)
		if r.Mode != "still-still" || !r.Overlay || r.AspectChanged || r.Note != "" || r.UncomparedTail != 0 || len(r.Pairs) != 1 || r.Pairs[0] != (video.ComparedPair{}) ||
			r.TileWidth != compareTile || r.TileHeight != 240 {
			t.Fatalf("%+v", r)
		}
		for _, source := range []video.CompareSource{r.Reference, r.Candidate} {
			if source.Kind != "still" || source.Width != 320 || source.Height != 160 || source.Aspect != 2 || source.Frames != 1 || source.Duration != 0 {
				t.Errorf("%+v", source)
			}
		}
		for column := range 2 {
			if left, right := tileAt(r, sheet, column, 0, 0.25, 0.5), tileAt(r, sheet, column, 0, 0.75, 0.5); !near(left, red) || !near(right, blue) {
				t.Errorf("column %d shows %v and %v", column, left, right)
			}
		}
		if edge := tileAt(r, sheet, 2, 0, 0.5, 0.5); min(edge.R, edge.G, edge.B) < 180 {
			t.Errorf("a shared edge looks like %v", edge)
		}
	})
	t.Run("a moved edge splits into two colours", func(t *testing.T) {
		at := func(x int) string {
			card := image.NewNRGBA(image.Rect(0, 0, 480, 240))
			draw.Draw(card, card.Rect, image.White, image.Point{}, draw.Src)
			draw.Draw(card, image.Rect(x, 60, 360, 180), image.Black, image.Point{}, draw.Src)
			return writeStill(t, "card.png", card)
		}
		r, sheet := compare(t, "", at(120), at(132))
		if edge := tileAt(r, sheet, 2, 0, 120./480, 0.5); edge.R > 60 || edge.G < 180 || edge.B < 180 {
			t.Errorf("the reference edge looks like %v, want cyan", edge)
		}
		if edge := tileAt(r, sheet, 2, 0, 132./480, 0.5); edge.G > 100 || edge.R < 180 || edge.B < 180 {
			t.Errorf("the candidate edge looks like %v, want magenta", edge)
		}
	})
	t.Run("transparent pixels show the ground", func(t *testing.T) {
		clear := halves(320, 160)
		draw.Draw(clear, image.Rect(160, 0, 320, 160), image.NewUniform(color.NRGBA{255, 255, 255, 0}), image.Point{}, draw.Src)
		for y := range 160 { // hidden colour that would make edges of its own
			for x := 200; x < 320; x += 8 {
				clear.SetNRGBA(x, y, color.NRGBA{0, 255, 0, 0})
			}
		}
		r, sheet := compare(t, "", writeStill(t, "clear.png", clear), writeWebP(t, webpClear))
		for column := range 2 {
			if left, right := tileAt(r, sheet, column, 0, 0.25, 0.5), tileAt(r, sheet, column, 0, 0.75, 0.5); !near(left, red) || right != ground {
				t.Errorf("column %d shows %v and %v", column, left, right)
			}
		}
		for x := 0.6; x < 1; x += 0.01 {
			if edge := tileAt(r, sheet, 2, 0, x, 0.5); edge != ground {
				t.Fatalf("a hidden edge shows at %g: %v", x, edge)
			}
		}
	})
	t.Run("EXIF rotation", func(t *testing.T) {
		// Turned clockwise, the left half ends up on top.
		for name, turned := range map[string]string{"JPEG": turnJPEG(t, soft), "WebP": writeWebP(t, webpTurned)} {
			upright := image.NewNRGBA(image.Rect(0, 0, 160, 320))
			draw.Draw(upright, upright.Rect, image.NewUniform(red), image.Point{}, draw.Src)
			draw.Draw(upright, image.Rect(0, 160, 160, 320), image.NewUniform(blue), image.Point{}, draw.Src)
			r, sheet := compare(t, "", turned, writeStill(t, "upright.png", upright))
			if r.Reference.Aspect != 0.5 || r.Reference.Height != 2*r.Reference.Width || r.TileWidth != 240 || r.TileHeight != compareTile {
				t.Fatalf("%s: %+v", name, r)
			}
			if top, bottom := tileAt(r, sheet, 0, 0, 0.5, 0.25), tileAt(r, sheet, 0, 0, 0.5, 0.75); !near(top, red) || !near(bottom, blue) {
				t.Errorf("%s shows %v above %v", name, top, bottom)
			}
		}
	})
	t.Run("refused", func(t *testing.T) {
		film := media("film.mp4", "-f", "lavfi", "-i", "color=red:size=320x160:rate=24:duration=1")
		sound := media("sound.m4a", "-f", "lavfi", "-i", "sine=d=1", "-i", sharp, "-map", "0", "-map", "1", "-c:v", "copy", "-disposition:v:0", "attached_pic")
		empty, broken, text := filepath.Join(t.TempDir(), "empty.png"), filepath.Join(t.TempDir(), "broken.jpg"), filepath.Join(t.TempDir(), "text.png")
		mustWriteFile(t, empty, "")
		mustWriteFile(t, text, "not a picture")
		raw, err := os.ReadFile(soft)
		if err != nil {
			t.Fatal(err)
		}
		mustWriteFile(t, broken, string(raw[:len(raw)/2]))
		moving := media("moving.apng", "-f", "lavfi", "-i", "testsrc=size=64x48:rate=5:duration=1", "-f", "apng")
		movingWebP := writeWebP(t, webpAnim)
		tooLong := media("six-hours.mkv", "-f", "lavfi", "-i", "color=red:size=32x32:rate=1/10800:duration=21600", "-frames:v", "2")
		for path, want := range map[string]string{
			empty: "candidate: ffprobe failed", text: "candidate: ffprobe failed",
			moving: "candidate: ffprobe failed", movingWebP: "candidate: ffprobe failed",
			broken: "candidate: ", sound: "no video stream found",
		} {
			compare(t, want, sharp, path)
		}
		compare(t, "exceeds 14400s limit", tooLong, tooLong, "--at", "0")
		compare(t, "candidate: expected a local regular file", sharp, filepath.Dir(sharp))
		compare(t, "pass the still as <reference>", film, sharp)
		compare(t, "--frame needs a still reference and a video candidate", sharp, soft, "--frame", "first")
		compare(t, "--at needs two videos", sharp, soft, "--at", "0")
		compare(t, "--max-duration-diff-sec needs two videos", sharp, soft, "--max-duration-diff-sec", "1")
		compare(t, "need --frame first, last or INDEX", sharp, film)
		compare(t, "--at needs two videos", sharp, film, "--at", "0")
		compare(t, "--max-duration-diff-sec needs two videos", sharp, film, "--max-duration-diff-sec", "1")
		compare(t, "--frame needs a still reference", film, film, "--frame", "0")
	})
}

func TestVideoCompareAspect(t *testing.T) {
	t.Parallel()
	media := motionMedia(t)
	wide, square := writeStill(t, "wide.png", halves(320, 160)), writeStill(t, "square.png", halves(200, 200))
	if r, _ := compare(t, "display aspects differ by 50.00%", wide, square); !r.AspectChanged {
		t.Errorf("%+v", r)
	}
	r, sheet := compare(t, "", wide, square, "--allow-aspect-change")
	if r.Overlay || !r.AspectChanged || !strings.Contains(r.Note, "padded") || !strings.Contains(r.Note, "no edge overlay") || r.TileWidth != compareTile || r.TileHeight != compareTile {
		t.Fatalf("%+v", r)
	}
	// The wide picture keeps its shape: ground above and below, never a stretch.
	for y, want := range map[float64]color.RGBA{0.1: ground, 0.24: ground, 0.26: red, 0.74: red, 0.76: ground, 0.9: ground} {
		if got := tileAt(r, sheet, 0, 0, 0.25, y); !near(got, want) {
			t.Errorf("at height %g the wide picture shows %v, want %v", y, got, want)
		}
	}
	if got := tileAt(r, sheet, 1, 0, 0.25, 0.02); !near(got, red) {
		t.Errorf("the square picture is padded: %v", got)
	}
	// Exact 2% (100x100 vs 98x100) stays within the inclusive limit and keeps the overlay.
	if r, _ = compare(t, "", writeStill(t, "s100.png", halves(100, 100)), writeStill(t, "s98.png", halves(98, 100))); !r.Overlay || r.AspectChanged || !strings.Contains(r.Note, "2.00%") {
		t.Errorf("exact 2%% failed: %+v", r)
	}
	// Within 2% the overlay stays, and the report says what was scaled.
	if r, _ = compare(t, "", wide, writeStill(t, "close.png", halves(316, 160)), "--allow-aspect-change"); !r.Overlay || r.AspectChanged || !strings.Contains(r.Note, "1.25%") {
		t.Errorf("%+v", r)
	}

	// 240x180 with pixels a third wider than tall is shown as 320x180.
	pixels := media("pixels.mp4", "-f", "lavfi", "-i", "color=red:size=240x180:rate=24:duration=1,setsar=4/3")
	plain := media("plain.mp4", "-f", "lavfi", "-i", "color=red:size=320x180:rate=24:duration=1")
	r, sheet = compare(t, "", pixels, plain, "--at", "0")
	if r.Reference.Width != 320 || r.Reference.Height != 180 || math.Abs(r.Reference.Aspect-16./9) > 1e-5 || r.Reference.Aspect != r.Candidate.Aspect || r.TileHeight != 270 || !near(tileAt(r, sheet, 0, 0, 0.99, 0.99), red) {
		t.Errorf("%+v", r)
	}
	// A quarter turn swaps the pixel shape as well.
	turned := media("turned.mov", "-display_rotation", "90", "-i", pixels, "-c", "copy")
	if r, _ = compare(t, "", turned, media("tall.mp4", "-f", "lavfi", "-i", "color=red:size=180x320:rate=24:duration=1"), "--at", "0"); math.Abs(r.Reference.Aspect-9./16) > 1e-5 || r.TileWidth != 270 {
		t.Errorf("%+v", r)
	}
}

func TestVideoCompareOutputStaysApart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX links and shims")
	}
	motionMedia(t)
	dir := t.TempDir()
	still := func(name string) (string, string) {
		raw, err := os.ReadFile(writeStill(t, "a.png", halves(64, 32)))
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name)
		mustWriteFile(t, path, string(raw))
		return path, string(raw)
	}
	ref, raw := still("ref.png")
	cand, _ := still("cand.png")
	for name, make := range map[string]func(string) error{
		"alias.png":  func(path string) error { return os.Link(cand, path) },
		"link.png":   func(path string) error { return os.Symlink(ref, path) },
		"away.png":   func(path string) error { return os.Symlink("nowhere.png", path) },
		"folder.png": func(path string) error { return os.Mkdir(path, 0o755) },
		"linked":     func(path string) error { return os.Symlink(".", path) },
	} {
		if err := make(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	for path, want := range map[string]string{
		ref: "would replace the reference", cand: "would replace the candidate", dir + "/alias.png": "would replace the candidate",
		dir + "/./ref.png": "would replace the reference", dir + "/link.png": "is a link, a folder", dir + "/away.png": "is a link, a folder",
		dir + "/folder.png": "is a link, a folder", dir + "/linked/new.png": "is a link or a file", dir + "/missing/new.png": "--out:",
	} {
		if err := runVideo([]string{"compare", ref, cand, "--out", path}, io.Discard); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("--out %s: want %q, got %v", path, want, err)
		}
	}

	// ffmpeg is wrapped, so the target changes while the pictures are read.
	real, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ swap, want string }{
		"the file becomes the reference": {"ln -f ref.png out/new.png", "would replace the reference"},
		"the file becomes the candidate": {"ln -f cand.png out/new.png", "would replace the candidate"},
		"the file becomes a link":        {"ln -sf ../ref.png out/new.png", "is a link, a folder"},
		"the folder is replaced":         {"[ -e moved ] || { mv out moved && mkdir out; }", "changed while"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, folder := range []string{"out", "moved"} {
				if err := os.RemoveAll(filepath.Join(dir, folder)); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Mkdir(filepath.Join(dir, "out"), 0o755); err != nil {
				t.Fatal(err)
			}
			bin := t.TempDir()
			shim := filepath.Join(bin, "ffmpeg")
			mustWriteFile(t, shim, fmt.Sprintf("#!/bin/sh\n(cd '%s' && %s)\nexec '%s' \"$@\"\n", dir, tc.swap, real))
			if err := os.Chmod(shim, 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			if err := runVideo([]string{"compare", ref, cand, "--out", filepath.Join(dir, "out", "new.png")}, io.Discard); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("want %q, got %v", tc.want, err)
			}
			if left, _ := filepath.Glob(filepath.Join(dir, "*", ".waypost-output-*")); len(left) != 0 {
				t.Errorf("left %v", left)
			}
		})
	}
	// A failed comparison never modifies an existing sentinel sheet.
	sentinel := filepath.Join(dir, "sentinel.png")
	mustWriteFile(t, sentinel, "sentinel-bytes")
	if err := runVideo([]string{"compare", ref, writeWebP(t, webpAnim), "--out", sentinel}, io.Discard); err == nil {
		t.Fatal("animated WebP accepted")
	}
	if got, err := os.ReadFile(sentinel); err != nil || string(got) != "sentinel-bytes" {
		t.Errorf("sentinel sheet changed on failure: %q (%v)", string(got), err)
	}
	for _, path := range []string{ref, cand} {
		if got, err := os.ReadFile(path); err != nil || string(got) != raw {
			t.Errorf("%s changed: %v", path, err)
		}
	}
	// An earlier sheet is an ordinary file and is replaced.
	old := filepath.Join(dir, "old.png")
	mustWriteFile(t, old, "old")
	if err := runVideo([]string{"compare", ref, cand, "--out", old}, io.Discard); err != nil {
		t.Fatal(err)
	}
	readSheet(t, old, "png")
}
