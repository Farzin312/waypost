package cli

import (
	"bytes"
	"fmt"
	"image"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestVideoFaultInputs(t *testing.T) {
	for _, flags := range []string{
		"--max-dup-frames 4", "--check-cadence --max-dup-frames 1", "--check-cadence --max-dup-frames 2.5",
		"--max-av-drift-sec 0.2", "--allow-audio-tail-sec 1", "--max-true-peak-dbtp -1",
		"--check-audio-levels --max-true-peak-dbtp -Inf", "--check-audio-levels --max-true-peak-dbtp NaN",
		"--check-audio-levels --max-av-drift-sec -1", "--check-audio-levels --allow-audio-tail-sec -1",
		"--profile gameplay --check-cadence=false --max-dup-frames 4", "--profile hybrid --check-cuts=false --max-polarity-flips 1",
		"--seam-strip ./same.png --contact-sheet same.png", "--seam-strip a.gif", "--seam-strip=", "--seam-strip a.jpg --contact-sheet a.jpg",
	} {
		err := runVideo(append([]string{"check", "missing.mp4"}, strings.Fields(flags)...), io.Discard)
		if err == nil || strings.Contains(err.Error(), "missing.mp4") {
			t.Errorf("%s: %v", flags, err)
		}
	}
	err := runVideo([]string{"check", "missing.mp4", "--profile", "unlisted"}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), profileNames) {
		t.Fatal(err)
	}
}

func TestVideoProfilesRealMedia(t *testing.T) {
	media := motionMedia(t)
	film := media("animation.mp4", "-f", "lavfi", "-i", "testsrc2=s=320x180:r=24:d=3", "-f", "lavfi", "-i", "sine=d=3:r=48000", "-c:a", "aac")
	for _, tc := range []struct {
		name, mode           string
		ratio, still         float64
		flips                int
		cadence, transitions bool
	}{
		{"painted-cinema", "animated", .85, 3, 1, true, false},
		{"gameplay", "animated", .85, 3, -1, true, false},
		{"motion-gfx", "readable-hold", .65, 5, -1, false, false},
		{"documentary", "documentary", .70, 6, -1, false, true},
		{"hybrid", "mixed-edit", .75, 4, 2, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := storyCheck(t, "", film, "--profile", tc.name)
			if r.Motion == nil || r.Motion.Mode != tc.mode || r.Motion.MinAnimatedRatio != tc.ratio || r.Motion.MaxStillSeconds != tc.still ||
				(r.Cuts != nil) != (tc.flips >= 0) || r.Cuts != nil && r.Cuts.MaxFlips != tc.flips ||
				(r.Cadence != nil) != tc.cadence || r.Seams == nil || r.AudioLevels == nil || (r.AudioTransitions != nil) != tc.transitions {
				t.Fatalf("%+v", r)
			}
		})
	}
	r := storyCheck(t, "", film, "--check-audio-transitions=false", "--max-polarity-flips", "0", "--min-animated-ratio", "0", "--max-still-sec", "0", "--profile", "hybrid", "--check-seams=false", "--check-cadence=false", "--check-audio-levels=false")
	if r.Motion.MinAnimatedRatio != 0 || r.Motion.MaxStillSeconds != 0 || r.Cuts.MaxFlips != 0 || r.AudioTransitions != nil || r.AudioLevels != nil || r.Seams != nil || r.Cadence != nil {
		t.Fatalf("%+v", r)
	}
	silent := media("silent.mkv", "-i", film, "-an", "-c:v", "copy")
	r = storyCheck(t, "", silent, "--profile", "documentary", "--motion-mode", "still-ok")
	if r.Motion != nil || r.AudioTransitions != nil || r.AudioLevels != nil {
		t.Fatalf("%+v", r)
	}
	storyCheck(t, "no audio stream", silent, "--profile", "gameplay", "--require-motion=false", "--check-audio-levels")
}

// Lossless source frames make the location and length of each edit exact.
func faultClip(t *testing.T) func(string, int, string) string {
	media := motionMedia(t)
	return func(name string, rate int, expression string) string {
		return media(name+".mkv", "-f", "lavfi", "-i", fmt.Sprintf("nullsrc=s=200x100:r=%d:d=2,geq=lum='%s':cb=128:cr=128", rate, expression), "-c:v", "ffv1")
	}
}

func TestVideoSeamsRealMedia(t *testing.T) {
	clip := faultClip(t)
	for _, tc := range []struct {
		name, expr, kind string
		frames           int
	}{
		{"sliver", "if(lt(N,60),75,if(lt(N,65),200,110))", "orphan trim sliver", 5},
		{"white", "if(eq(N,60),235,110)", "white flash", 1},
		{"black", "if(between(N,60,61),16,110)", "black flash", 2},
		{"letterbox", "if(gte(N,60)*(lt(Y,6)+gte(Y,94)),16,110)", "letterbox bar jump", 1},
		{"pillarbox", "if(lt(N,60)*(lt(X,12)+gte(X,188)),16,110)", "pillarbox bar jump", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			film := clip(tc.name, 60, tc.expr)
			r := storyCheck(t, tc.kind, film, "--check-seams")
			if len(r.Seams.Faults) != 1 || r.Seams.Faults[0].Frames != tc.frames || r.Seams.Faults[0].At != 1 {
				t.Fatalf("%+v", r.Seams)
			}
			if strings.HasSuffix(tc.kind, "jump") {
				return
			}
			storyCheck(t, "", film, "--check-seams", "--allow-cut-jump", "1:deliberate insert")
			if tc.name == "sliver" {
				return
			}
			storyCheck(t, "dead "+tc.name, film, "--check-cadence")
			storyCheck(t, "", film, "--check-seams", "--check-cadence", "--allow-hold", "1-1.1:flash card")
		})
	}
}

func TestVideoCadenceRealMedia(t *testing.T) {
	clip := faultClip(t)
	film := clip("stuck", 30, "if(between(N,30,32),110,50+N*2)")
	r := storyCheck(t, "stutter", film, "--check-cadence")
	if r.Cadence.MaxDup != 3 || len(r.Cadence.Faults) != 1 || r.Cadence.Faults[0].Frames != 3 || r.Cadence.Faults[0].At != 1 {
		t.Fatalf("%+v", r.Cadence)
	}
	storyCheck(t, "", film, "--check-cadence", "--max-dup-frames", "4")
	storyCheck(t, "", film, "--check-cadence", "--allow-hold", "1-1.1:pause")
	storyCheck(t, "flicker", clip("strobe", 24, "90+60*mod(N,2)"), "--check-cadence")
	storyCheck(t, "texture boil", clip("texture", 24, "90+40*mod(floor(X/8)+N,2)"), "--check-cadence")
	storyCheck(t, "", clip("twos", 24, "60+floor(N/2)*5"), "--check-cadence")
	storyCheck(t, "", clip("fades", 24, "if(lt(N,10),16,if(gt(N,37),235,50+N*3))"), "--check-cadence")
}

func TestVideoLevelsRealMedia(t *testing.T) {
	media := motionMedia(t)
	film := media("silent.mp4", "-f", "lavfi", "-i", "testsrc2=s=160x90:r=24:d=2")
	track := func(name, expr, duration string) string {
		return media(name+".wav", "-f", "lavfi", "-i", "aevalsrc='"+expr+"':d="+duration+":s=48000", "-c:a", "pcm_s16le")
	}
	check := func(failure, mix string, extra ...string) {
		t.Helper()
		storyCheck(t, failure, append([]string{film, "--check-audio-levels", "--audio-file", mix}, extra...)...)
	}
	clipped := track("clipped", "1.8*sin(2*PI*440*t)", "2")
	check("true peak", clipped)
	check("", clipped, "--max-true-peak-dbtp", "6")
	check("true peak", track("last", "if(gt(t,2.01),1,0)", "2.04"))
	tail := track("tail", "0.2*sin(2*PI*440*t)", "2.75")
	check("duration drift", tail)
	check("", tail, "--allow-audio-tail-sec", "0.5")
	check("duration drift", tail, "--allow-audio-tail-sec", "0.5", "--max-av-drift-sec", "0.24")
	check("duration drift", track("short", "0", "1.5"), "--allow-audio-tail-sec", "10")
	check("", track("silent", "0", "2"))
	short := track("brief", "0.125*sin(2*PI*440*t)", "0.34")
	brief := storyCheck(t, "", film, "--check-audio-levels", "--audio-file", short, "--max-av-drift-sec", "2").AudioLevels
	if brief.Integrated != -70 || math.Abs(brief.Peak+18.06) > .1 {
		t.Fatalf("padding changed a sub-400 ms measurement: %+v", brief)
	}
	joined := media("long.mkv", "-i", film, "-i", tail, "-c", "copy")
	a := storyCheck(t, "duration drift", joined, "--check-audio-levels").AudioLevels
	if math.Abs(a.Delta-.75) > .002 || math.Abs(a.Peak+13.98) > .1 || a.Integrated < -20 || a.Integrated > -14 {
		t.Fatalf("%+v", a)
	}
	storyCheck(t, "", film, "--profile", "documentary", "--motion-mode", "any", "--audio-file", tail, "--allow-audio-tail-sec", "1")
}

func TestVideoSeamStripRealMedia(t *testing.T) {
	clip := faultClip(t)
	film := clip("flash", 60, "if(eq(N,60),235,110)")
	dir := t.TempDir()
	path := filepath.Join(dir, "strip.png")
	r := storyCheck(t, "white flash", film, "--check-seams", "--seam-strip", path)
	if r.Strip == nil || r.Strip.Frames != 3 || r.Strip.Seams != 1 {
		t.Fatalf("%+v", r)
	}
	sheet := readSheet(t, path, "png")
	const width = sheetTile + sheetGap
	if sheet.Bounds().Size() != image.Pt(3*width, 160+sheetLabel) {
		t.Fatal(sheet.Bounds())
	}
	for i, stamp := range []string{"0.875", "1.000", "1.125"} {
		got := readTime(sheet, image.Pt(i*width+sheetGap, sheetGap))
		red, _, _, _ := sheet.At(i*width+100, 100).RGBA()
		if got != stamp || (red>>8 > 220) != (i == 1) {
			t.Errorf("tile %d at %s, red=%d", i, got, red>>8)
		}
	}
	cut := clip("cut", 24, "if(lt(N,24),55,180)")
	jpg := filepath.Join(dir, "strip.JPEG")
	storyCheck(t, "", cut, "--seam-strip", jpg)
	readSheet(t, jpg, "jpeg")
	for _, link := range []string{filepath.Join(dir, "link.jpg"), filepath.Join(dir, "linked")} {
		dst := path
		output := link
		if filepath.Ext(link) == "" {
			dst = dir
			output = link + string(os.PathSeparator) + "../strip.jpg"
		}
		if err := os.Symlink(dst, link); err != nil {
			t.Skip(err)
		}
		storyCheck(t, "seam strip", cut, "--seam-strip", output)
	}
	flat := clip("flat", 24, "110")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var text bytes.Buffer
	if err := runVideo([]string{"check", flat, "--seam-strip", path}, &text); err != nil || !strings.Contains(text.String(), "seams=0, no seam strip written") {
		t.Fatal(err, text.String())
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Fatal("changed an existing file", err)
	}
	missing := filepath.Join(dir, "absent.jpg")
	if r := storyCheck(t, "", flat, "--seam-strip", missing); r.Strip.Frames != 0 || r.Strip.Seams != 0 {
		t.Fatal(r.Strip)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestVideoStripLimitAndTiming(t *testing.T) {
	media := motionMedia(t)
	dir := t.TempDir()
	many := media("many.mkv", "-f", "lavfi", "-i", "nullsrc=s=200x100:r=24:d=9,geq=lum='60+120*mod(floor(N/6),2)':cb=128:cr=128", "-c:v", "ffv1")
	out := filepath.Join(dir, "many.jpg")
	r := storyCheck(t, "", many, "--seam-strip", out)
	if r.Strip.Seams != 35 || r.Strip.Frames != 96 || !strings.Contains(r.Strip.Note, "first 32 of 35") {
		t.Fatalf("%+v", r.Strip)
	}
	if size := readSheet(t, out, "jpeg").Bounds().Size(); size != image.Pt(3*(sheetTile+sheetGap), 32*(160+sheetLabel)) {
		t.Fatal(size)
	}
	r = storyCheck(t, "", many, "--seam-strip", out, "--edit-at", "8.875")
	if r.Strip.Seams != 36 || r.Strip.Frames != 96 || r.Strip.Times[94] != 8.875 || r.Strip.Times[91] != 7.75 ||
		!strings.Contains(r.Strip.Note, "kept 1 declared edit") || !strings.Contains(r.Strip.Note, "omitted 4 detected seam") {
		t.Fatalf("late edit missing: %+v", r.Strip)
	}
	if got := readTime(readSheet(t, out, "jpeg"), image.Pt(sheetTile+2*sheetGap, 31*(160+sheetLabel)+sheetGap)); got != "8.875" {
		t.Fatalf("last row centred on %q", got)
	}
	// A gap in the presentation clock moves the flash away from frame_number / average_rate.
	vfr := media("vfr.mkv", "-f", "lavfi", "-i", "nullsrc=s=200x100:r=24:d=2,geq=lum='if(eq(N,24),235,110)':cb=128:cr=128", "-vf", "setpts='PTS+if(gte(N,12),12,0)'", "-fps_mode", "passthrough", "-c:v", "ffv1")
	r = storyCheck(t, "white flash", vfr, "--check-seams", "--seam-strip", out, "--edit-at", "1.49")
	if len(r.DeclaredEdits) != 1 || r.DeclaredEdits[0].Index != 24 || r.Strip.Seams != 1 || r.Strip.Times[1] != 1.5 {
		t.Fatal(r.Strip)
	}
}

func TestVideoSheetAliases(t *testing.T) {
	film := faultClip(t)("cut", 24, "if(lt(N,24),55,180)")
	dir := t.TempDir()
	t.Chdir(dir)
	for _, existing := range []bool{false, true} {
		if existing {
			mustWriteFile(t, "same.png", "original")
		}
		var out bytes.Buffer
		err := runVideo([]string{"check", film, "--seam-strip", filepath.Join(dir, "same.png"), "--contact-sheet", "same.png"}, &out)
		if err == nil || !strings.Contains(err.Error(), "separate paths") {
			t.Errorf("aliased outputs accepted: %v, %s", err, out.String())
		}
		data, err := os.ReadFile("same.png")
		if !existing && !os.IsNotExist(err) || existing && (err != nil || string(data) != "original") {
			t.Errorf("wrote an aliased output, existing=%v", existing)
		}
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		storyCheck(t, "separate paths", film, "--seam-strip", "New.png", "--contact-sheet", "new.png")
		if _, err := os.Stat("new.png"); !os.IsNotExist(err) {
			t.Fatal("case alias written", err)
		}
	}
	if err := os.Link("same.png", "linked.png"); err != nil {
		t.Fatal(err)
	}
	storyCheck(t, "separate paths", film, "--seam-strip", "linked.png", "--contact-sheet", "same.png")
	if err := os.Mkdir("other", 0755); err != nil {
		t.Fatal(err)
	}
	storyCheck(t, "", film, "--seam-strip", "other/same.png", "--contact-sheet", "same.png")
	readSheet(t, "other/same.png", "png")
	readSheet(t, "same.png", "png")
}

func TestVideoDeclaredSplice(t *testing.T) {
	film := faultClip(t)("subtle", 24, "if(lt(N,24),110,115)")
	path := filepath.Join(t.TempDir(), "splice.png")
	r := storyCheck(t, "", film, "--check-seams", "--edit-at", "0.99", "--seam-strip", path)
	if len(r.DeclaredEdits) != 1 || r.DeclaredEdits[0].Requested != .99 || r.DeclaredEdits[0].Index != 24 ||
		r.DeclaredEdits[0].Time != 1 || r.DeclaredEdits[0].DetectedCut != nil {
		t.Fatalf("declared edits %+v", r.DeclaredEdits)
	}
	if len(r.Seams.HardCuts) != 0 || r.Strip == nil || r.Strip.Seams != 1 || r.Strip.Frames != 3 || r.Strip.Times[1] != 1 {
		t.Fatalf("seams %+v, strip %+v", r.Seams, r.Strip)
	}
	readSheet(t, path, "png")
}

func TestVideoDeclaredCut(t *testing.T) {
	film := faultClip(t)("splice", 60, "if(lt(N,60),55,180)")
	path := filepath.Join(t.TempDir(), "splice.png")
	r := storyCheck(t, "", film, "--profile", "painted-cinema", "--motion-mode", "any",
		"--seam-strip", path, "--edit-at", "1.01", "--edit-at", "1.01", "--edit-at", "1.005")
	if len(r.DeclaredEdits) != 1 || len(r.Seams.HardCuts) != 1 || r.Seams.HardCuts[0] != 1 ||
		len(r.Cuts.HardCuts) != 1 || r.Strip.Seams != 1 || r.Strip.Frames != 3 {
		t.Fatalf("edits %+v, cuts %+v, seams %+v, strip %+v", r.DeclaredEdits, r.Cuts, r.Seams, r.Strip)
	}
	edit := r.DeclaredEdits[0]
	if edit.Requested != 1.005 || edit.Index != 61 || edit.Time != 1.017 || edit.DetectedCut == nil || *edit.DetectedCut != 1 || r.Strip.Times[1] != edit.Time {
		t.Fatalf("edit %+v, strip %+v", edit, r.Strip)
	}
	var text bytes.Buffer
	if err := runVideo([]string{"check", film, "--check-seams", "--edit-at", "1", "--edit-at", ".5"}, &text); err != nil ||
		!strings.Contains(text.String(), "INFO declared edits: count=2 detected=1") {
		t.Fatal(text.String(), err)
	}
	r = storyCheck(t, "", film, "--seam-strip", path, "--check-seams=false", "--edit-at", "1")
	if r.Seams != nil || len(r.DeclaredEdits) != 1 || r.DeclaredEdits[0].DetectedCut == nil || r.Strip.Seams != 1 {
		t.Fatalf("strip only: %+v", r)
	}
	mustWriteFile(t, path, "kept")
	r = storyCheck(t, "past the last frame", film, "--seam-strip", path, "--edit-at", "1.999")
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "kept" || r.Strip != nil {
		t.Fatalf("invalid request changed the strip: %v, %+v", err, r.Strip)
	}
}

func TestVideoEditInputs(t *testing.T) {
	many := "--check-seams"
	for i := 1; i <= 33; i++ {
		many += fmt.Sprintf(" --edit-at %d", i)
	}
	for flags, why := range map[string]string{
		"--edit-at 1":              "needs --check-seams or --seam-strip",
		"--check-cuts --edit-at 1": "needs --check-seams or --seam-strip",
		"--profile painted-cinema --check-seams=false --edit-at 1": "needs --check-seams or --seam-strip",
		"--check-seams --edit-at 0":                                "positive seconds",
		"--check-seams --edit-at -1":                               "positive seconds",
		"--check-seams --edit-at NaN":                              "positive seconds",
		"--check-seams --edit-at 1e2":                              "positive seconds",
		many:                                                       "at most 32 distinct",
	} {
		err := runVideo(append([]string{"check", "missing.mp4"}, strings.Fields(flags)...), io.Discard)
		if err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: got %v, want %q", flags, err, why)
		}
	}
}

func TestVideoStripKeepsSliverAtDeclaredExit(t *testing.T) {
	film := faultClip(t)("sliver", 30, "if(lt(N,30),75,if(eq(N,30),200,110))")
	r := storyCheck(t, "orphan trim sliver", film, "--check-seams", "--edit-at", "1.033", "--seam-strip", filepath.Join(t.TempDir(), "strip.png"))
	if r.Strip == nil || r.Strip.Frames != 6 || r.Strip.Times[1] != 1 || r.Strip.Times[4] != 1.033 {
		t.Fatalf("strip %+v, seams %+v", r.Strip, r.Seams)
	}
}
