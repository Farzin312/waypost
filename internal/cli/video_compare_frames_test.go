package cli

import (
	"bytes"
	"fmt"
	"image"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/video"
)

// numbered makes a film in which the brightness of each frame gives its number.
func numbered(t *testing.T, media func(string, ...string) string, name, rate string, frames int, args ...string) string {
	t.Helper()
	input := fmt.Sprintf("nullsrc=s=320x160:r=%s,%s", rate, sourceLuma)
	return media(name, append(append([]string{"-f", "lavfi", "-i", input, "-frames:v", fmt.Sprint(frames)}, args...), "-c:v", "ffv1")...)
}

// checkPair compares one row with the clocks that ffprobe gives and with the
// brightness and label of both tiles.
func checkPair(t *testing.T, r video.CompareReport, sheet image.Image, row, refIndex, candIndex int, refTimes, candTimes []float64) {
	t.Helper()
	p := r.Pairs[row]
	if p.RefIndex != refIndex || p.CandIndex != candIndex {
		t.Errorf("row %d pairs %d with %d, want %d with %d", row, p.RefIndex, p.CandIndex, refIndex, candIndex)
		return
	}
	for column, side := range []struct {
		index       int
		at          float64
		times       []float64
		name, still string
	}{{p.RefIndex, p.RefTime, refTimes, "REF", r.Reference.Kind}, {p.CandIndex, p.CandTime, candTimes, "CAND", r.Candidate.Kind}} {
		if side.still == "still" {
			continue
		}
		if want := side.times[side.index] - side.times[0]; math.Abs(side.at-want) > 2e-6 {
			t.Errorf("row %d %s says %g, want %g", row, side.name, side.at, want)
		}
		grey := tileAt(r, sheet, column, row, 0.5, 0.5).R
		if want := float64(sourceStep*(side.index%sourceCycle)) * 255 / 219; math.Abs(float64(grey)-want) > 5 {
			t.Errorf("row %d %s says frame %d but shows grey %d, want %.0f", row, side.name, side.index, grey, want)
		}
		corner := image.Pt(column*(r.TileWidth+sheetGap)+sheetGap+(len(side.name)+1)*sheetDigit, row*(r.TileHeight+sheetLabel)+sheetGap)
		if got, want := readLabel(sheet, corner), fmt.Sprintf("%d: %.3f", side.index, side.at); got != want {
			t.Errorf("row %d %s is labelled %q, want %q", row, side.name, got, want)
		}
	}
}

func TestVideoCompareStillWithVideo(t *testing.T) {
	t.Parallel()
	media := motionMedia(t)
	still := writeStill(t, "still.png", halves(320, 160))
	// The sound outlasts the picture, so the container is longer than the film.
	film := media("film.mkv", "-i", numbered(t, media, "silent.mkv", "24", 30), "-f", "lavfi", "-i", "sine=d=4", "-map", "0:v", "-map", "1:a", "-c:v", "copy")
	times := sourceTimes(t, film)
	for pick, index := range map[string]int{"first": 0, "last": 29, "3": 3, "29": 29} {
		r, sheet := compare(t, "", still, film, "--frame", pick)
		if r.Mode != "still-video" || len(r.Pairs) != 1 || r.Pairs[0].Target != nil || r.Candidate.Frames != 30 || math.Abs(r.Candidate.Duration-1.25) > 0.002 {
			t.Fatalf("%s: %+v", pick, r)
		}
		checkPair(t, r, sheet, 0, 0, index, nil, times)
	}
	compare(t, "--frame 30 goes past the end, the last frame is 29", still, film, "--frame", "30")
}

func TestVideoCompareVideos(t *testing.T) {
	t.Parallel()
	media := motionMedia(t)
	short, long := numbered(t, media, "short.mkv", "24", 48), numbered(t, media, "long.mkv", "24", 72)
	// Where only rows and lengths matter, thin pictures keep the drawing cheap.
	thin := func(name, seconds string) string {
		return media(name, "-f", "lavfi", "-i", "testsrc2=size=320x16:rate=24:duration="+seconds, "-c:v", "ffv1")
	}
	thinShort, thinLong := thin("thin-short.mkv", "2"), thin("thin-long.mkv", "3")
	shortTimes, longTimes := sourceTimes(t, short), sourceTimes(t, long)

	t.Run("spread over the shared span", func(t *testing.T) {
		t.Parallel()
		for _, films := range [][2]string{{short, long}, {long, short}} {
			r, sheet := compare(t, "", films[0], films[1])
			if r.Mode != "video-video" || len(r.Pairs) != 8 || math.Abs(r.UncomparedTail-1) > 0.002 || *r.Pairs[0].Target != 0 || math.Abs(*r.Pairs[7].Target-2) > 0.002 {
				t.Fatalf("%+v", r)
			}
			ref, cand := shortTimes, longTimes
			if films[0] == long {
				ref, cand = cand, ref
			}
			// The same take pairs with itself, also at the end of the shorter one.
			for row, index := range []int{0, 6, 13, 20, 27, 34, 41, 47} {
				checkPair(t, r, sheet, row, index, index, ref, cand)
			}
		}
	})
	t.Run("a variable rate goes by its own clock", func(t *testing.T) {
		t.Parallel()
		vfr := numbered(t, media, "vfr.mkv", "24", 20, "-vf", "setpts='PTS+if(gte(N,5),24,0)+if(gte(N,9),12,0)'", "-fps_mode", "passthrough")
		times := sourceTimes(t, vfr)
		if len(times) != 20 || times[5]-times[4] < 0.9 {
			t.Fatalf("the film does not vary: %v", times)
		}
		// Frame 4 stays on screen for a second. By number, 1 s would be frame 24.
		r, sheet := compare(t, "", vfr, long, "--at", "0", "--at", "1", "--at", "1.25", "--at", "2")
		for row, want := range [][2]int{{0, 0}, {4, 24}, {6, 30}, {12, 48}} {
			checkPair(t, r, sheet, row, want[0], want[1], times, longTimes)
		}
	})
	t.Run("chosen times", func(t *testing.T) {
		t.Parallel()
		r, sheet := compare(t, "", short, long, "--at", "1.5", "--at", "0.5", "--at", "0.51", "--at", "1.5")
		if len(r.Pairs) != 3 || *r.Pairs[0].Target != 0.5 || *r.Pairs[1].Target != 0.51 || *r.Pairs[2].Target != 1.5 {
			t.Fatalf("%+v", r.Pairs)
		}
		for row, index := range []int{12, 12, 36} {
			checkPair(t, r, sheet, row, index, index, shortTimes, longTimes)
		}
		compare(t, "--at 2.5 is past the end of the reference", short, long, "--at", "0", "--at", "2.5")
		compare(t, "--at 2.5 is past the end of the candidate", long, short, "--at", "2.5")
		var many []string
		for i := range video.MaxComparePairs + 1 {
			many = append(many, "--at", fmt.Sprint(float64(i)/24))
		}
		compare(t, "at most 32 distinct times", thinShort, thinLong, many...)
		if r, _ := compare(t, "", thinShort, thinLong, many[2:]...); len(r.Pairs) != video.MaxComparePairs {
			t.Errorf("%d rows", len(r.Pairs))
		}
	})
	t.Run("a very short clip repeats nothing", func(t *testing.T) {
		t.Parallel()
		tiny := numbered(t, media, "tiny.mkv", "24", 3)
		if r, _ := compare(t, "", tiny, long); len(r.Pairs) != 3 || r.Pairs[2].RefIndex != 2 || r.Pairs[2].CandIndex != 2 {
			t.Errorf("%+v", r.Pairs)
		}
	})
	t.Run("lengths", func(t *testing.T) {
		t.Parallel()
		if r, _ := compare(t, "durations differ by 1s", thinShort, thinLong, "--max-duration-diff-sec", "0.5"); math.Abs(r.UncomparedTail-1) > 0.002 {
			t.Errorf("%+v", r)
		}
		compare(t, "", thinShort, thinLong, "--max-duration-diff-sec", "1.01")
		if r, _ := compare(t, "", thinShort, thinShort, "--max-duration-diff-sec", "0"); r.UncomparedTail != 0 {
			t.Errorf("%+v", r)
		}
	})
	t.Run("a film that changes shape", func(t *testing.T) {
		t.Parallel()
		wide := media("wide.mkv", "-f", "lavfi", "-i", "color=red:size=320x160:rate=24:duration=0.5", "-c:v", "mjpeg")
		media("tall.mkv", "-f", "lavfi", "-i", "color=red:size=160x320:rate=24:duration=0.5", "-c:v", "mjpeg")
		list := filepath.Join(filepath.Dir(wide), "list.txt")
		mustWriteFile(t, list, "file wide.mkv\nfile tall.mkv\n")
		compare(t, "candidate: the picture changes shape at frame 12", short, media("joined.mkv", "-f", "concat", "-i", list, "-c", "copy"))
	})
	t.Run("in words", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "sheet.jpg")
		var out bytes.Buffer
		if err := runVideo([]string{"compare", short, long, "--out", path}, &out); err != nil {
			t.Fatal(err)
		}
		readSheet(t, path, "jpeg")
		text := strings.NewReplacer(short, "", long, "", path, "").Replace(out.String())
		if !strings.HasPrefix(text, "compared ") || !strings.Contains(text, "alignment NOT judged") || !strings.Contains(text, "NOT compared: the last 1") || !strings.Contains(text, "of the candidate") || graded.MatchString(text) {
			t.Error(out.String())
		}
	})
}
