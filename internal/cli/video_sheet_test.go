package cli

import (
	"image"
	"image/color"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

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
			r := storyCheck(t, "", append([]string{film, "--contact-sheet", path}, test.flags...)...).Sheet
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

// The digits are drawn by hand, so check that each one is there and its own.
func TestSheetDigits(t *testing.T) {
	seen := map[int]rune{}
	for _, digit := range "0123456789." {
		dots := sheetDigits[digit]
		if other, taken := seen[dots]; taken || dots == 0 {
			t.Errorf("%q looks like %q", digit, other)
		}
		seen[dots] = digit
	}
}
