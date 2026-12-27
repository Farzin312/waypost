package cli

import (
	"bytes"
	"image"
	"image/color"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/video"
)

// The layout a reader of the sheet relies on, written out again so that a change
// to the drawing shows here.
const (
	sheetTile    = 320
	sheetColumns = 6
	sheetGap     = 4
	sheetDot     = 3
	sheetDigit   = 4 * sheetDot
	sheetLabel   = 5*sheetDot + 2*sheetGap
)

var sheetDigits = map[rune]int{
	'0': 0o75557, '1': 0o26227, '2': 0o71747, '3': 0o71717, '4': 0o55711,
	'5': 0o74717, '6': 0o74757, '7': 0o71111, '8': 0o75757, '9': 0o75717, '.': 0o00002, ':': 0o02020,
}

func readSheet(t *testing.T, path, format string) image.Image {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	sheet, kind, err := image.Decode(file)
	if err != nil || kind != format {
		t.Fatalf("%s decodes as %q, want %q: %v", path, kind, format, err)
	}
	return sheet
}

// readTime reads the drawn digits back from the pixels.
func readTime(sheet image.Image, at image.Point) (text string) {
	for ; ; at.X += sheetDigit {
		dots := 0
		for dot := range 15 {
			dots <<= 1
			if r, _, _, _ := sheet.At(at.X+dot%3*sheetDot+1, at.Y+dot/3*sheetDot+1).RGBA(); r>>8 > 128 {
				dots |= 1
			}
		}
		if dots == 0 {
			return text
		}
		found := "?"
		for digit, shape := range sheetDigits {
			if shape == dots {
				found = string(digit)
			}
		}
		text += found
	}
}

func TestVideoContactSheet(t *testing.T) {
	media := motionMedia(t)
	// Red, green and blue for a second each, so a frame shows its own time.
	film := media("film.mp4", "-filter_complex", "color=red:size=320x180:rate=24:duration=1[a];color=lime:size=320x180:rate=24:duration=1[b];color=blue:size=320x180:rate=24:duration=1[c];[a][b][c]concat=n=3")
	dir := t.TempDir()
	const wide, high = sheetTile + sheetGap, 180 + sheetLabel
	for _, test := range []struct {
		name, format string
		flags        []string
		size         image.Point
		colours      string
		fps          float64
	}{
		{"whole.jpg", "jpeg", nil, image.Pt(3*wide, high), "rgb", 1},
		{"whole.JPEG", "jpeg", nil, image.Pt(3*wide, high), "rgb", 1},
		{"twice.png", "png", []string{"--sheet-fps", "2"}, image.Pt(6*wide, high), "rrggbb", 2},
		{"rows.png", "png", []string{"--sheet-fps", "3"}, image.Pt(6*wide, 2*high), "rrrgggbbb", 3},
		{"range.jpg", "jpeg", []string{"--sheet-fps", "2", "--sheet-range", "0.5-2.5"}, image.Pt(4*wide, high), "rggb", 2},
		{"past-the-end.jpg", "jpeg", []string{"--sheet-range", "1-90"}, image.Pt(2*wide, high), "gb", 1},
		{"slow.png", "png", []string{"--sheet-fps", "0.1"}, image.Pt(wide, high), "r", 0.1},
		{"capped.png", "png", []string{"--sheet-fps", "50"}, image.Pt(6*wide, 16*high), strings.Repeat("r", 32) + strings.Repeat("g", 32) + strings.Repeat("b", 32), 32},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(dir, test.name)
			report := storyCheck(t, "", append([]string{film, "--contact-sheet", path}, test.flags...)...)
			checkSheetCounts(t, report, len(test.colours), len(test.colours))
			r := report.Sheet
			if r == nil || r.Path != path || r.Frames != len(test.colours) || r.FPS != test.fps || (r.Note != "") != (test.name == "capped.png") {
				t.Fatalf("%+v", r)
			}
			sheet := readSheet(t, path, test.format)
			if sheet.Bounds().Size() != test.size {
				t.Fatalf("size %v, want %v", sheet.Bounds().Size(), test.size)
			}
			for i, want := range test.colours {
				c := color.RGBAModel.Convert(sheet.At(i%sheetColumns*wide+160, i/sheetColumns*high+sheetLabel+90)).(color.RGBA)
				got := 'r'
				if c.G > c.R && c.G > c.B {
					got = 'g'
				} else if c.B > c.R {
					got = 'b'
				}
				if got != want {
					t.Errorf("frame %d is %c, want %c", i, got, want)
				}
			}
		})
	}

	t.Run("a range starts with the frame on screen", func(t *testing.T) {
		for _, kind := range []string{"mp4", "mkv", "avi"} {
			film := media("half."+kind, "-filter_complex", "color=red:size=320x180:rate=24:duration=1[a];color=blue:size=320x180:rate=24:duration=1[b];[a][b]concat")
			for _, test := range []struct{ span, fps, colours string }{
				{"0.99-1.03", "1", "r"}, {"0.99-1.03", "50", "rb"}, {"0.96-0.97", "1", "r"}, {"1.99-2.0", "1", "b"}, {"1-2", "24", strings.Repeat("b", 24)}, {"0.5-1.5", "24", strings.Repeat("r", 12) + strings.Repeat("b", 12)},
			} {
				path := filepath.Join(dir, kind+test.span+"-"+test.fps+".png")
				r := storyCheck(t, "", film, "--contact-sheet", path, "--sheet-range", test.span, "--sheet-fps", test.fps).Sheet
				sheet, got := readSheet(t, path, "png"), ""
				for i := range r.Frames {
					c := color.RGBAModel.Convert(sheet.At(i%sheetColumns*wide+160, i/sheetColumns*high+sheetLabel+90)).(color.RGBA)
					got += map[bool]string{true: "r", false: "b"}[c.R > c.B]
				}
				if got != test.colours {
					t.Errorf("%s %s at %s fps shows %s, want %s", kind, test.span, test.fps, got, test.colours)
				}
			}
		}
	})
	t.Run("a narrow film leaves room for its times", func(t *testing.T) {
		narrow := media("narrow.mkv", "-f", "lavfi", "-i", "color=red:size=16x320:rate=24:duration=3", "-c:v", "ffv1")
		path := filepath.Join(dir, "narrow.png")
		storyCheck(t, "", narrow, "--contact-sheet", path)
		sheet := readSheet(t, path, "png")
		cell := sheet.Bounds().Dx() / 3
		if digits := 4 * 4 * sheetDot; cell < digits+2*sheetGap || sheet.Bounds().Dy() != 320+sheetLabel {
			t.Fatalf("a cell is %d wide in %v", cell, sheet.Bounds())
		}
		for i := range 3 { // nothing crosses into the next cell, and the film is centred
			for y := range sheetLabel {
				if c := color.GrayModel.Convert(sheet.At((i+1)*cell-1, y)).(color.Gray); c.Y > 60 {
					t.Fatalf("time %d reaches the edge of its cell", i)
				}
			}
			if r, _, _, _ := sheet.At(i*cell+(cell-sheetGap)/2, sheetLabel+160).RGBA(); r>>8 < 200 {
				t.Errorf("film %d is not in the middle", i)
			}
		}
	})
	t.Run("each frame has its own time", func(t *testing.T) {
		for _, test := range []struct{ fps, span, times string }{
			{"1000", "0.999-1.001", "0.999 1.000"}, {"150", "1-1.02", "1.000 1.007 1.013"}, {"100", "0.5-0.53", "0.50 0.51 0.52"}, {"2", "0.5-2", "0.50 1.00 1.50"},
		} {
			path := filepath.Join(dir, "times"+test.fps+".png")
			r := storyCheck(t, "", film, "--contact-sheet", path, "--sheet-range", test.span, "--sheet-fps", test.fps).Sheet
			sheet := readSheet(t, path, "png")
			var times []string
			for i := range r.Frames {
				times = append(times, readTime(sheet, image.Pt(i*wide+sheetGap, sheetGap)))
			}
			if got := strings.Join(times, " "); got != test.times {
				t.Errorf("%s at %s fps reads %q, want %q", test.span, test.fps, got, test.times)
			}
		}
	})
	t.Run("a very wide film", func(t *testing.T) {
		strip := media("strip.mkv", "-f", "lavfi", "-i", "color=red:size=4096x4:rate=24:duration=1", "-c:v", "ffv1", "-pix_fmt", "yuv444p")
		path := filepath.Join(dir, "strip.png")
		storyCheck(t, "", strip, "--contact-sheet", path)
		if got := readSheet(t, path, "png").Bounds().Size(); got != image.Pt(wide, 1+sheetLabel) {
			t.Fatalf("size %v", got)
		}
	})
	t.Run("a turned phone film stays upright", func(t *testing.T) {
		turned := media("turned.mov", "-display_rotation", "90", "-i", film, "-c", "copy")
		path := filepath.Join(dir, "turned.png")
		storyCheck(t, "", turned, "--contact-sheet", path)
		if got := readSheet(t, path, "png").Bounds().Size(); got != image.Pt(3*(180+sheetGap), sheetTile+sheetLabel) {
			t.Fatalf("size %v", got)
		}
	})
	t.Run("a failed check still leaves the sheet", func(t *testing.T) {
		path := filepath.Join(dir, "failed.png")
		if r := storyCheck(t, "motion", film, "--require-motion", "--contact-sheet", path); r.Sheet == nil {
			t.Fatal("no sheet")
		}
		readSheet(t, path, "png")
	})
	t.Run("an earlier sheet is replaced", func(t *testing.T) {
		path := filepath.Join(dir, "again.png")
		mustWriteFile(t, path, "old")
		storyCheck(t, "", film, "--contact-sheet", path)
		readSheet(t, path, "png")
	})
	t.Run("refused", func(t *testing.T) {
		kept := filepath.Join(dir, "kept.png")
		mustWriteFile(t, kept, "kept")
		folder := filepath.Join(dir, "folder.png")
		if err := os.Mkdir(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		hidden := filepath.Join(dir, "film.jpg")
		raw, err := os.ReadFile(film)
		if err != nil {
			t.Fatal(err)
		}
		mustWriteFile(t, hidden, string(raw))
		storyCheck(t, "would replace the video", hidden, "--contact-sheet", hidden)
		storyCheck(t, "is a link, a folder", film, "--contact-sheet", folder)
		storyCheck(t, "contact sheet:", film, "--contact-sheet", filepath.Join(dir, "missing", "sheet.png"))
		storyCheck(t, "starts at 9s", film, "--contact-sheet", kept, "--sheet-range", "9-10")
		if runtime.GOOS != "windows" {
			link := filepath.Join(dir, "link.png")
			if err := os.Symlink(kept, link); err != nil {
				t.Fatal(err)
			}
			storyCheck(t, "is a link, a folder", film, "--contact-sheet", link)
		}
		if got, err := os.ReadFile(kept); err != nil || string(got) != "kept" {
			t.Fatalf("%q, %v", got, err)
		}
		if got, err := os.ReadFile(hidden); err != nil || len(got) != len(raw) {
			t.Fatalf("the video changed: %v", err)
		}
	})
}

// A sheet lands in the folder that was named and nowhere else.
func TestContactSheetNeverFollowsALink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX links and shims")
	}
	film := motionMedia(t)("film.mp4", "-f", "lavfi", "-i", "color=red:size=64x48:rate=24:duration=1")
	setup := func(t *testing.T) (dir, kept string) {
		dir = t.TempDir()
		for _, folder := range []string{"source/real/deep", "dest/deep"} {
			if err := os.MkdirAll(filepath.Join(dir, folder), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		kept = filepath.Join(dir, "dest/verified.png")
		mustWriteFile(t, kept, "kept")
		mustWriteFile(t, filepath.Join(dir, "dest/deep/verified.png"), "kept")
		if err := os.Symlink("../dest", filepath.Join(dir, "source/linked")); err != nil {
			t.Fatal(err)
		}
		return dir, kept
	}
	untouched := func(t *testing.T, dir string) {
		t.Helper()
		for _, rel := range []string{"dest/verified.png", "dest/deep/verified.png"} {
			if got, err := os.ReadFile(filepath.Join(dir, rel)); err != nil || string(got) != "kept" {
				t.Errorf("%s holds %.20q, %v", rel, got, err)
			}
		}
		if left, _ := filepath.Glob(filepath.Join(dir, "*", ".waypost-output-*")); len(left) != 0 {
			t.Errorf("left %v", left)
		}
	}
	t.Run("in the folder", func(t *testing.T) {
		dir, _ := setup(t)
		for _, rel := range []string{"source/linked/verified.png", "source/linked/deep/verified.png", "source/linked/new.png"} {
			storyCheck(t, "is a link or a file", film, "--contact-sheet", filepath.Join(dir, rel))
		}
		t.Chdir(filepath.Join(dir, "source"))
		storyCheck(t, "is a link or a file", film, "--contact-sheet", "linked/verified.png")
		untouched(t, dir)
		for _, path := range []string{"here.png", "real/deep/one.png", "../source/real/two.png", "real/../three.png"} {
			storyCheck(t, "", film, "--contact-sheet", path)
			readSheet(t, path, "png")
		}
	})
	t.Run("a link before ..", func(t *testing.T) {
		dir := t.TempDir()
		for _, folder := range []string{"screen/real", "record/day"} {
			if err := os.MkdirAll(filepath.Join(dir, folder), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink("../record/day", filepath.Join(dir, "screen/latest")); err != nil {
			t.Fatal(err)
		}
		mustWriteFile(t, filepath.Join(dir, "screen/check.png"), "kept")
		mustWriteFile(t, filepath.Join(dir, "record/check.png"), "kept")
		t.Chdir(dir)
		for _, path := range []string{"screen/latest/../check.png", "./screen//latest/./../check.png", "screen/real/../latest/../check.png", "screen/latest/../../record/check.png", dir + "/screen/latest/../check.png"} {
			storyCheck(t, "is a link or a file", film, "--contact-sheet", path)
		}
		storyCheck(t, "contact sheet:", film, "--contact-sheet", "screen/missing/../check.png")
		for _, path := range []string{"screen/check.png", "record/check.png"} {
			if got, err := os.ReadFile(path); err != nil || string(got) != "kept" {
				t.Errorf("%s holds %.20q, %v", path, got, err)
			}
		}
		// Going back through real folders still works, also above the start.
		t.Chdir("screen/real")
		for _, path := range []string{"../real/../one.png", "../../record/day/../two.png", dir + "/screen/real/../three.png", "/.." + dir + "/four.png"} {
			storyCheck(t, "", film, "--contact-sheet", path)
			readSheet(t, path, "png")
		}
	})
	// ffmpeg is wrapped, so the path changes while the video is read.
	real, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	for name, swap := range map[string]string{
		"the folder becomes a link": "mv source/real source/moved && ln -s ../dest source/real",
		"the folder is replaced":    "mv source/real source/moved && mkdir source/real",
		"the file becomes a link":   "ln -s ../../dest/verified.png source/real/verified.png",
		"the file becomes a folder": "mkdir source/real/verified.png",
		"the file becomes the film": "ln film.mp4 source/real/verified.png",
	} {
		t.Run(name, func(t *testing.T) {
			dir, _ := setup(t)
			raw, err := os.ReadFile(film)
			if err != nil {
				t.Fatal(err)
			}
			copied := filepath.Join(dir, "film.mp4")
			mustWriteFile(t, copied, string(raw))
			shim := filepath.Join(dir, "bin/ffmpeg")
			mustWriteFile(t, shim, "#!/bin/sh\n(cd '"+dir+"' && "+swap+") || exit 2\nexec '"+real+"' \"$@\"\n")
			if err := os.Chmod(shim, 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", filepath.Dir(shim)+string(os.PathListSeparator)+os.Getenv("PATH"))
			storyCheck(t, "contact sheet:", copied, "--contact-sheet", filepath.Join(dir, "source/real/verified.png"))
			untouched(t, dir)
			if got, err := os.ReadFile(copied); err != nil || !bytes.Equal(got, raw) {
				t.Errorf("the film changed: %v", err)
			}
		})
	}
}

func TestVideoContainerSheetShortfall(t *testing.T) {
	film := motionMedia(t)("tail.mkv", "-f", "lavfi", "-i", "color=gray:s=64x48:r=10:d=1",
		"-f", "lavfi", "-i", "sine=d=3:r=48000", "-c:v", "ffv1", "-c:a", "flac")
	if metadata := storyCheck(t, "", film); metadata.FrameCounts != nil {
		t.Fatal("unexpected counts for a stream with no nb_frames", metadata.FrameCounts)
	}
	out := filepath.Join(t.TempDir(), "tail.png")
	r := storyCheck(t, "", film, "--contact-sheet", out)
	checkSheetCounts(t, r, 3, 1)
	if r.FrameCounts.Reported != nil || r.FrameCounts.Decoded != nil || r.FrameCounts.Timestamps != nil {
		t.Fatal("unmeasured source counts", r.FrameCounts)
	}
	if r.DurationSource != "container" || r.Sheet == nil || r.Sheet.Frames != 1 || !strings.Contains(r.Sheet.Note, "decoded 1 of 3 requested frames") {
		t.Fatalf("duration source %q, sheet %+v", r.DurationSource, r.Sheet)
	}
	readSheet(t, out, "png")
	r = storyCheck(t, "", film, "--contact-sheet", out, "--sheet-fps", "40")
	checkSheetCounts(t, r, 96, 32)
	if !strings.Contains(r.Sheet.Note, "spaced out") || !strings.Contains(r.Sheet.Note, "; decoded 32 of 96 requested frames; last tile at 0.97s") {
		t.Fatal(r.Sheet.Note)
	}
}

func checkSheetCounts(t *testing.T, r video.Report, expected, decoded int) {
	t.Helper()
	c := r.FrameCounts
	if c == nil || c.SheetExpected == nil || *c.SheetExpected != expected || c.SheetDecoded == nil || *c.SheetDecoded != decoded {
		t.Fatalf("want %d requested and %d decoded, got %+v", expected, decoded, c)
	}
	if r.Sheet != nil && (r.Sheet.RequestedFrames != expected || r.Sheet.Frames != decoded) {
		t.Fatalf("wrong sheet counts: %+v", *r.Sheet)
	}
}
