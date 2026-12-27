package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/video"
)

func TestVideoSourceFrameInputs(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	const sheet = "--contact-sheet s.png --sheet-frames "
	for flags, want := range map[string]string{
		"--sheet-frames 0-3":                    "--sheet-frames needs --contact-sheet",
		"--profile gameplay --sheet-frames 0-3": "--sheet-frames needs --contact-sheet",
		sheet + "0-3 --sheet-fps 1":             "cannot be combined with --sheet-fps",
		"--sheet-fps 24 " + sheet + "0-3":       "cannot be combined with --sheet-fps",
		sheet + "0-3 --sheet-range 0-1":         "cannot be combined with --sheet-range",
		sheet + "3-2":                           "ends before it starts",
		sheet + "0-96":                          "97 frames",
		sheet + "5":                             "expected FIRST-LAST",
		sheet + "0-1.5":                         "expected FIRST-LAST",
	} {
		err := runVideo(append([]string{"check", "missing.mp4"}, strings.Fields(flags)...), io.Discard)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "missing.mp4") {
			t.Errorf("%s: want %q before opening input, got %v", flags, want, err)
		}
	}
	for _, flags := range []string{"0-0", "0-95", "1000-1095"} {
		err := runVideo(append([]string{"check", "missing.mp4"}, strings.Fields(sheet+flags)...), io.Discard)
		if err == nil || !strings.Contains(err.Error(), "missing.mp4") {
			t.Errorf("%s should reach the input, got %v", flags, err)
		}
	}
}

// Each source frame has a brightness of its own, so a tile proves which frame it
// shows without trusting its label.
const (
	sourceStep  = 12
	sourceCycle = 19
	sourceLuma  = "geq=lum='16+12*mod(N,19)':cb=128:cr=128"
)

// sourceTimes asks ffprobe directly for each frame's own timestamp.
func sourceTimes(t *testing.T, film string) (times []float64) {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries", "frame=pts_time", "-of", "json", film).Output()
	if err != nil {
		t.Fatal(err)
	}
	var probe struct {
		Frames []struct {
			PTS string `json:"pts_time"`
		} `json:"frames"`
	}
	if err := json.Unmarshal(out, &probe); err != nil {
		t.Fatal(err)
	}
	for _, frame := range probe.Frames {
		var at float64
		if _, err := fmt.Sscan(frame.PTS, &at); err != nil {
			t.Fatal(err)
		}
		times = append(times, at)
	}
	return times
}

// checkSourceSheet reads the picture back: every tile's label, order and content.
func checkSourceSheet(t *testing.T, path string, r *video.SheetReport, first, last int, times []float64) {
	t.Helper()
	count := last - first + 1
	if r == nil || r.Path != path || r.Frames != count || len(r.SourceFrames) != count || r.FPS != 0 || r.Note != "" ||
		r.Start != r.SourceFrames[0].Time || r.End != r.SourceFrames[count-1].Time {
		t.Fatalf("%+v", r)
	}
	sheet := readSheet(t, path, "png")
	columns := min(sheetColumns, count)
	cell := image.Pt(sheet.Bounds().Dx()/columns, sheet.Bounds().Dy()/((count+columns-1)/columns))
	for i, frame := range r.SourceFrames {
		index, at := first+i, times[first+i]-times[0]
		if frame.Index != index || math.Abs(frame.Time-at) > 2e-6 {
			t.Errorf("tile %d reports %+v, want frame %d at %.6f", i, frame, index, at)
		}
		corner := image.Pt(i%columns*cell.X, i/columns*cell.Y)
		if got, want := readLabel(sheet, corner.Add(image.Pt(sheetGap, sheetGap))), fmt.Sprintf("%d: %.3f", index, at); got != want {
			t.Errorf("tile %d reads %q, want %q", i, got, want)
		}
		grey, _, _, _ := sheet.At(corner.X+160, corner.Y+sheetLabel+80).RGBA()
		want := float64(sourceStep*(index%sourceCycle)) * 255 / 219
		if math.Abs(float64(grey>>8)-want) > 5 {
			t.Errorf("tile %d labelled %d has grey %d, want %.0f", i, index, grey>>8, want)
		}
	}
}

// readLabel reads an index and a time, which one blank digit separates.
func readLabel(sheet image.Image, at image.Point) string {
	index := readTime(sheet, at)
	return index + " " + readTime(sheet, at.Add(image.Pt((len(index)+1)*sheetDigit, 0)))
}

func TestVideoSourceFrameSheet(t *testing.T) {
	media := motionMedia(t)
	source := func(name string, rate string, frames int, args ...string) string {
		input := fmt.Sprintf("nullsrc=s=320x160:r=%s,%s", rate, sourceLuma)
		return media(name, append([]string{"-f", "lavfi", "-i", input, "-frames:v", fmt.Sprint(frames)}, args...)...)
	}
	lossless := []string{"-c:v", "ffv1"}
	h264 := []string{"-c:v", "libx264", "-qp", "4", "-bf", "3", "-b_strategy", "0", "-g", "12", "-pix_fmt", "yuv420p"}
	if encoders, err := exec.CommandContext(t.Context(), "ffmpeg", "-hide_banner", "-encoders").Output(); err != nil || !bytes.Contains(encoders, []byte("libx264")) {
		h264 = []string{"-c:v", "mpeg4", "-q:v", "1", "-bf", "2", "-g", "12"}
	}
	gaps := []string{"-vf", "setpts='PTS+if(gte(N,5),7,0)+if(gte(N,9),20,0)'", "-fps_mode", "passthrough"}
	ntsc := source("ntsc.mov", "30000/1001", 120, h264...)
	for _, test := range []struct {
		name, film string
		frames     int
		spans      [][2]int
	}{
		{"ntsc with B-frames", ntsc, 120, [][2]int{{0, 0}, {10, 17}, {24, 119}, {119, 119}}},
		{"60 fps", source("sixty.mkv", "60", 100, lossless...), 100, [][2]int{{0, 95}, {57, 63}, {99, 99}}},
		{"variable rate", source("vfr.mkv", "24", 30, append(gaps, lossless...)...), 30, [][2]int{{0, 29}, {4, 9}}},
		{"variable rate with B-frames", source("vfr.mov", "24", 30, append(gaps, h264...)...), 30, [][2]int{{3, 10}}},
		{"nonzero start", source("late.mkv", "25", 20, append([]string{"-output_ts_offset", "3.4"}, lossless...)...), 20, [][2]int{{0, 3}, {16, 19}}},
		{"above 1000 fps", source("fast.mov", "2400", 20, h264...), 20, [][2]int{{0, 6}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			times := sourceTimes(t, test.film)
			if len(times) != test.frames {
				t.Fatalf("the film has %d frames, want %d", len(times), test.frames)
			}
			// The film must have the property it is here for.
			kinds, err := exec.CommandContext(t.Context(), "ffprobe", "-v", "error", "-show_entries", "frame=pict_type", "-of", "csv=p=0", test.film).Output()
			if err != nil || strings.Contains(test.name, "B-frames") && !bytes.Contains(kinds, []byte("B")) || test.name == "nonzero start" && times[0] < 3 {
				t.Fatalf("starts at %g with frames %.60q, %v", times[0], kinds, err)
			}
			for _, span := range test.spans {
				path := filepath.Join(t.TempDir(), "sheet.png")
				r := storyCheck(t, "", test.film, "--contact-sheet", path, "--sheet-frames", fmt.Sprintf("%d-%d", span[0], span[1]))
				count := span[1] - span[0] + 1
				checkSheetCounts(t, r, count, count)
				if c := r.FrameCounts; c.Timestamps == nil || *c.Timestamps != len(times) || c.Decoded != nil {
					t.Fatalf("source counts %+v", c)
				}
				checkSourceSheet(t, path, r.Sheet, span[0], span[1], times)
			}
		})
	}

	t.Run("a late picture still starts at zero", func(t *testing.T) {
		if at := sourceTimes(t, media("moved.mkv", "-itsoffset", "2", "-i", ntsc, "-f", "lavfi", "-i", "sine=d=5", "-c:v", "copy", "-c:a", "flac")); at[0] < 1.9 {
			t.Fatalf("the picture starts at %g", at[0])
		}
		film, path := filepath.Join(filepath.Dir(ntsc), "moved.mkv"), filepath.Join(t.TempDir(), "sheet.png")
		r := storyCheck(t, "", film, "--contact-sheet", path, "--sheet-frames", "0-7", "--check-audio-levels", "--max-av-drift-sec", "9")
		checkSourceSheet(t, path, r.Sheet, 0, 7, sourceTimes(t, film))
	})
	t.Run("the picture size changes inside the film", func(t *testing.T) {
		// ffmpeg rebuilds its filters here and would count from zero again.
		dir := filepath.Dir(ntsc)
		for i, size := range []string{"320x160", "160x80"} {
			media(fmt.Sprintf("part%d.mkv", i), "-f", "lavfi", "-i", fmt.Sprintf("nullsrc=s=%s:r=10,geq=lum='16+12*mod(N+%d,19)':cb=128:cr=128", size, i*10), "-frames:v", "10", "-c:v", "mjpeg", "-q:v", "1")
		}
		list := filepath.Join(dir, "parts.txt")
		mustWriteFile(t, list, "file part0.mkv\nfile part1.mkv\n")
		film := media("resized.mkv", "-f", "concat", "-i", list, "-c", "copy")
		times := sourceTimes(t, film)
		if len(times) != 20 {
			t.Fatalf("%d frames", len(times))
		}
		for _, span := range [][2]int{{5, 14}, {12, 13}, {0, 19}} {
			path := filepath.Join(t.TempDir(), "sheet.png")
			r := storyCheck(t, "", film, "--contact-sheet", path, "--sheet-frames", fmt.Sprintf("%d-%d", span[0], span[1]))
			checkSourceSheet(t, path, r.Sheet, span[0], span[1], times)
		}
	})
	t.Run("beside the other frame checks", func(t *testing.T) {
		dir := t.TempDir()
		path, strip := filepath.Join(dir, "sheet.png"), filepath.Join(dir, "strip.png")
		alone := storyCheck(t, "cadence", ntsc, "--check-cadence", "--max-dup-frames", "2", "--check-seams", "--seam-strip", strip)
		both := storyCheck(t, "cadence", ntsc, "--check-cadence", "--max-dup-frames", "2", "--check-seams", "--seam-strip", strip, "--contact-sheet", path, "--sheet-frames", "2-9")
		checkSourceSheet(t, path, both.Sheet, 2, 9, sourceTimes(t, ntsc))
		checkSheetCounts(t, both, 8, 8)
		both.FrameCounts.SheetExpected, both.FrameCounts.SheetDecoded = nil, nil
		both.Sheet = nil
		if !reflect.DeepEqual(alone, both) {
			t.Errorf("the sheet changed another verdict:\n%+v\n%+v", alone, both)
		}
		// The same file by another name is refused, and stays as it was.
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Chdir(dir)
		if r := storyCheck(t, "separate paths", ntsc, "--seam-strip", path, "--contact-sheet", "sheet.png", "--sheet-frames", "0-1"); r.Sheet != nil || r.Strip != nil {
			t.Errorf("%+v", r)
		}
		if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
			t.Errorf("an aliased sheet was written: %v", err)
		}
	})
	t.Run("refused without a picture", func(t *testing.T) {
		dir := t.TempDir()
		kept, fresh := filepath.Join(dir, "kept.png"), filepath.Join(dir, "fresh.png")
		mustWriteFile(t, kept, "kept")
		for _, span := range []string{"119-120", "120-120", "500-510"} {
			for _, path := range []string{kept, fresh} {
				if r := storyCheck(t, "last frame is 119", ntsc, "--contact-sheet", path, "--sheet-frames", span); r.Sheet != nil || r.FrameCounts.SheetDecoded != nil {
					t.Errorf("%s reports %+v, counts %+v", span, r.Sheet, r.FrameCounts)
				}
			}
		}
		raw, err := os.ReadFile(ntsc)
		if err != nil {
			t.Fatal(err)
		}
		hidden := filepath.Join(dir, "film.png")
		mustWriteFile(t, hidden, string(raw))
		storyCheck(t, "would replace the video", hidden, "--contact-sheet", hidden, "--sheet-frames", "0-1")
		if got, err := os.ReadFile(hidden); err != nil || !bytes.Equal(got, raw) {
			t.Fatalf("the video changed: %v", err)
		}
		if got, err := os.ReadFile(kept); err != nil || string(got) != "kept" {
			t.Fatalf("%q, %v", got, err)
		}
		if left, _ := filepath.Glob(filepath.Join(dir, "*")); len(left) != 2 {
			t.Errorf("left %v", left)
		}
		if left, _ := filepath.Glob(filepath.Join(dir, ".waypost-output-*")); len(left) != 0 {
			t.Errorf("left %v", left)
		}
	})
	t.Run("output", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "sheet.png")
		var text, sampled, picked bytes.Buffer
		if err := runVideo([]string{"check", ntsc, "--contact-sheet", path, "--sheet-frames", "3-5"}, &text); err != nil || !strings.Contains(text.String(), "frames=3 source_frames=3-5 range=0.1001-0.166833s") {
			t.Error(err, text.String())
		}
		if err := runVideo([]string{"check", ntsc, "--contact-sheet", path, "--sheet-frames", "0-1", "--json"}, &picked); err != nil || strings.Contains(picked.String(), `"fps": 0`) || strings.Count(picked.String(), `"fps"`) != 1 {
			t.Error(err, picked.String())
		}
		if err := runVideo([]string{"check", ntsc, "--contact-sheet", path, "--json"}, &sampled); err != nil || strings.Contains(sampled.String(), "source_frames") || strings.Count(sampled.String(), `"fps"`) != 2 {
			t.Error(err, sampled.String())
		}
	})
}

// Feed ffmpeg a different length of the same picture. This exercises a clean
// EOF before or after the last timestamp without relying on a corrupt codec.
func TestVideoDecodeCounts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX ffmpeg shim")
	}
	media := motionMedia(t)
	clip := func(name, duration string) string {
		return media(name+".mp4", "-f", "lavfi", "-i", "color=gray:s=64x48:r=10:d="+duration)
	}
	one, two, film, four := clip("one", "1"), clip("two", "2"), clip("three", "3"), clip("four", "4")
	c := storyCheck(t, "", film).FrameCounts
	if c == nil || c.Reported == nil || *c.Reported != 30 || c.Timestamps != nil || c.Decoded != nil || c.SheetExpected != nil || c.SheetDecoded != nil {
		t.Fatalf("metadata counts %+v", c)
	}
	dir := t.TempDir()
	real, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(dir, "ffmpeg")
	mustWriteFile(t, shim, "#!/bin/sh\nexec \"$REAL_FFMPEG\" \"$@\" < \"$PICTURE\"\n")
	if err := os.Chmod(shim, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REAL_FFMPEG", real)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, tc := range []struct {
		picture, failure string
		frames           int
	}{{film, "", 30}, {one, "read 10 of 30 timestamped frames", 10}, {four, "decoded 40 frames for 30 timestamps", 40}} {
		t.Setenv("PICTURE", tc.picture)
		r := storyCheck(t, tc.failure, film, "--check-cadence")
		c := r.FrameCounts
		if c == nil || c.Reported == nil || *c.Reported != 30 || c.Timestamps == nil || *c.Timestamps != 30 || c.Decoded == nil || *c.Decoded != tc.frames {
			t.Fatalf("want 30 timestamps and %d decoded, got %+v", tc.frames, c)
		}
		if tc.failure == "" && r.Cadence.Frames != 30 || tc.failure != "" && r.Cadence != nil {
			t.Fatal(r.Cadence)
		}
	}
	t.Setenv("PICTURE", two)
	path := filepath.Join(dir, "sheet.png")
	r := storyCheck(t, "", film, "--contact-sheet", path)
	checkSheetCounts(t, r, 3, 2)
	if r.Sheet == nil || r.Sheet.Note != "decoded 2 of 3 requested frames; last tile at 1.00s" {
		t.Fatal(r.Sheet)
	}
	readSheet(t, path, "png")
	t.Setenv("PICTURE", one)
	mustWriteFile(t, path, "kept")
	for _, tc := range []struct {
		span, failure     string
		expected, decoded int
	}{
		{"", "decoded 1 of 3 requested frames", 3, 1},
		{"8-10", "decoded 2 of 3 source frames", 3, 2},
		{"12-13", "no complete video frame", 2, 0},
	} {
		for _, output := range []string{path, filepath.Join(dir, "fresh.png")} {
			args := []string{film, "--contact-sheet", output}
			if tc.span != "" {
				args = append(args, "--sheet-frames", tc.span)
			}
			r := storyCheck(t, tc.failure, args...)
			checkSheetCounts(t, r, tc.expected, tc.decoded)
			if r.Sheet != nil || r.DurationSource != "video" {
				t.Fatalf("unexpected sheet or duration source: %+v", r)
			}
			data, err := os.ReadFile(output)
			if output == path && (err != nil || string(data) != "kept") || output != path && !os.IsNotExist(err) {
				t.Fatalf("failed sheet changed %s: %v", output, err)
			}
		}
	}
}
