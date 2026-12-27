package video

import (
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSeamBoundaries(t *testing.T) {
	for _, tc := range []struct {
		start, end float64
		want       int
	}{
		{1, 1.149, 1}, {1, 1.15, 0}, {1, 1.151, 0},
	} {
		s := []frameSignal{{mean: 60}, {at: tc.start, mean: 150, mad: 90, jump: true}, {at: tc.end, mean: 50, mad: 100, jump: true}}
		if got := judgeSeams(s, FrameOptions{}, nil); len(got.Faults) != tc.want {
			t.Errorf("%+v: %+v", tc, got)
		}
	}
	for _, tc := range []struct {
		mean, dev, flank float64
		frames, want     int
	}{
		{242, 18, 202, 3, 1}, {241, 18, 200, 2, 0}, {242, 18.1, 200, 2, 0},
		{12, 12, 52, 1, 1}, {12, 12, 51, 1, 0}, {12, 13, 60, 3, 0}, {12, 12, 52, 4, 0},
	} {
		s := []frameSignal{{mean: tc.flank}}
		for i := range tc.frames {
			s = append(s, frameSignal{at: float64(i+1) / 24, mean: tc.mean, deviation: tc.dev})
		}
		s = append(s, frameSignal{at: 1, mean: tc.flank})
		if got := judgeSeams(s, FrameOptions{}, nil); len(got.Faults) != tc.want {
			t.Errorf("%+v: %+v", tc, got)
		}
	}
	s := []frameSignal{{mean: 100}, {at: 1, mean: 255}, {at: 1.05, mean: 100}, {at: 1.3, mean: 0}, {at: 1.34, mean: 100}}
	got := judgeSeams(s, FrameOptions{Jumps: []CutJump{{At: 1.29, Reason: "planned"}}}, nil)
	if len(got.Faults) != 1 || got.Faults[0].At != 1 {
		t.Fatalf("%+v", got)
	}
}

func TestCadenceThresholds(t *testing.T) {
	for _, tc := range []struct {
		fps, mad     float64
		length, want int
	}{
		{24, .49, 3, 0}, {25, .49, 4, 1}, {30, .49, 3, 1}, {60, .5, 4, 0}, {60, 0, 3, 1},
	} {
		s := []frameSignal{{mean: 100}, {mean: 100, at: 1, mad: 5}}
		for i := 1; i < tc.length; i++ {
			s = append(s, frameSignal{at: 1 + float64(i)/tc.fps, mean: 100, mad: tc.mad})
		}
		s = append(s, frameSignal{at: 2, mean: 100, mad: 5})
		if got := judgeCadence(s, tc.fps, 3, FrameOptions{}); len(got.Faults) != tc.want {
			t.Errorf("%+v: %+v", tc, got)
		}
	}
	for _, n := range []int{11, 12, 13} {
		s := make([]frameSignal, n)
		for i := range s {
			s[i] = frameSignal{at: float64(i) / 24, mean: 90 + float64(i%2)*10, mad: 10}
		}
		if got := judgeCadence(s, 24, float64(n)/24, FrameOptions{}); (len(got.Faults) > 0) != (n >= 12) {
			t.Errorf("%d: %+v", n, got)
		}
	}
}

func TestStripPlanAndWindowsPath(t *testing.T) {
	r := &SeamReport{HardCuts: []float64{.04, .1, 1.99}, Faults: []FrameFault{{At: .04}, {At: 1}}}
	const path = `C:\edits\..\review\seams.png`
	strip := planStrip(path, r, 2, nil, nil)
	if strip.Seams != 4 || len(strip.Times) != 12 || strip.Times[0] != 0 || strip.Times[7] != 1 || strip.Times[11] != 2 {
		t.Fatal(strip)
	}
	parts, err := splitSheetPath(strip.Path, true)
	if err != nil || parts.name != "seams.png" || !slices.Equal(parts.steps, []string{"edits", "..", "review"}) {
		t.Fatal(parts, err)
	}
	for _, bad := range []string{`\\?\C:\seams.jpg`, `\\.\seams.jpg`, `C:\clip.mp4:seams.jpeg`, `\??\seams.png`} {
		if _, err := splitSheetPath(planStrip(bad, r, 2, nil, nil).Path, true); err == nil {
			t.Fatal(bad)
		}
	}
	for i := range 40 {
		r.HardCuts = append(r.HardCuts, 2+float64(i))
	}
	strip = planStrip(path, r, 42, nil, nil)
	if strip.Seams != 44 || len(strip.Times) != 96 || !strings.Contains(strip.Note, "first 32 of 44") {
		t.Fatal(strip)
	}
}

func TestMasteringLimits(t *testing.T) {
	for _, tc := range []struct {
		peak, duration float64
		problems       int
	}{
		{-1, 1.75, 0}, {-1, 2.75, 0}, {-1, 1.749, 1}, {-1, 2.751, 1}, {-.999, 2, 1}, {0, 3, 2},
	} {
		r := LevelReport{VideoDuration: 2, MaxDrift: .25, Tail: .5, MaxPeak: -1, Peak: tc.peak, Duration: tc.duration}
		r.judge()
		if len(r.Problems) != tc.problems {
			t.Errorf("%+v: %+v", tc, r)
		}
	}
	for _, value := range []string{"NaN", "-Inf", "-1", "", "invalid"} {
		r := LevelReport{}
		if err := r.readLevels(strings.NewReader(fmt.Sprintf("lavfi.r128.I=-21\nlavfi.r128.true_peak=%s\n", value))); err == nil {
			t.Error(value)
		}
	}
	var r LevelReport
	if err := r.readLevels(strings.NewReader("lavfi.r128.I=-21\nlavfi.r128.true_peak=0.4\nlavfi.r128.I=-22\nlavfi.r128.true_peak=0.5\n")); err != nil || r.Integrated != -21 || math.Abs(r.Peak+6.02) > .01 {
		t.Fatal(err, r)
	}
}

func TestFrameDurationFields(t *testing.T) {
	for fields, want := range map[string]float64{
		"duration_time=0.04|pkt_duration_time=N/A":  .04,
		"pkt_duration_time=0.02|duration_time=0.04": .04,
		"duration_time=0.04|pkt_duration_time=0.02": .04,
		"duration_time=N/A|pkt_duration_time=0.02":  .02,
		"duration_time=0|pkt_duration_time=0.02":    .02,
		"duration_time=N/A":                         0,
	} {
		if got := frameDuration(fields); got != want {
			t.Errorf("%s: got %g, want %g", fields, got, want)
		}
	}
}

func TestOptionalAudioRequiresUsableStream(t *testing.T) {
	p := videoProbe{Streams: []videoStream{
		{Type: "audio", Codec: "unknown", Channels: 2},
		{Type: "audio", Codec: "aac"},
		{Type: "audio", Channels: 1},
	}}
	if hasAudio(p) {
		t.Error("unusable streams triggered profile checks")
	}
	p.Streams = append(p.Streams, videoStream{Type: "audio", Codec: "aac", Channels: 2})
	if !hasAudio(p) {
		t.Error("missed usable stream")
	}
}

func TestSharedMixPath(t *testing.T) {
	// An explicitly named missing mix must fail even with optional checks.
	missing := filepath.Join(t.TempDir(), "missing.wav")
	c := Checks{Audio: &AudioOptions{Path: missing, IfPresent: true}, Levels: &LevelOptions{IfPresent: true}}
	var r StoryReports
	if err := joinFailures(r.runSound("silent.mkv", nil, videoProbe{}, 1, c)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lost the named mix: %v", err)
	}
}

func requireMediaTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		out, err := exec.CommandContext(t.Context(), tool, "-hide_banner", "-protocols").Output()
		if err != nil || !strings.Contains(string(out), "  fd\n") {
			t.Skipf("optional %s with fd support unavailable", tool)
		}
	}
}

func TestSharedMixRealMedia(t *testing.T) {
	requireMediaTools(t)
	mix := filepath.Join(t.TempDir(), "mix.wav")
	cmd := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-nostdin", "-f", "lavfi", "-i", "sine=d=1:r=48000", mix)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for _, paths := range [][2]string{{mix, ""}, {"", mix}} {
		c := Checks{Audio: &AudioOptions{Path: paths[0]}, Levels: &LevelOptions{Path: paths[1]}}
		var r StoryReports
		err := joinFailures(r.runSound("silent.mkv", nil, videoProbe{}, 1, c))
		if err != nil || r.AudioTransitions == nil || r.AudioLevels == nil || r.AudioTransitions.Source != mix || r.AudioLevels.Source != mix {
			t.Fatalf("mix paths %v: %+v, %v", paths, r, err)
		}
	}
}

func TestTitleCutWithUnchangedBars(t *testing.T) {
	requireMediaTools(t)
	// White title "II" on black, then a lit scene. Both have black mattes.
	dir := t.TempDir()
	film := filepath.Join(dir, "title.mkv")
	const source = "nullsrc=s=200x100:r=24:d=2,geq=lum='if(lt(N,24),16+219*between(Y,32,67)*(between(X,90,95)+between(X,104,109)),if(between(Y,10,89),130,16))':cb=128:cr=128"
	cmd := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-nostdin", "-f", "lavfi", "-i", source, "-c:v", "ffv1", film)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	r, err := Inspect(film, Expectation{}, Checks{Frames: &FrameOptions{Seams: true}})
	if err != nil || r.Seams == nil || len(r.Seams.HardCuts) != 1 || len(r.Seams.Faults) != 0 {
		t.Errorf("unchanged bars: %+v, %v", r.Seams, err)
	}
}

func TestReportedFramesAreMetadata(t *testing.T) {
	for _, value := range []string{"", "N/A", "-2", "2.5", "1e4", "18446744073709551616", "7"} {
		var r Report
		p := videoProbe{Streams: []videoStream{{Type: "video", Codec: "mpeg4", Width: 64, Height: 48, Average: "24", Duration: "4", Frames: value}}}
		if _, err := r.check(p, Expectation{}); err != nil {
			t.Fatal(value, err)
		}
		n := r.FrameCounts.Reported
		if value == "7" && (n == nil || *n != 7) || value != "7" && n != nil {
			t.Errorf("reported count for %q: %v", value, n)
		}
	}
}

func TestReportedCountCannotOverrideMeasuredFrames(t *testing.T) {
	requireMediaTools(t)
	film := filepath.Join(t.TempDir(), "clip.mkv")
	cmd := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-nostdin", "-f", "lavfi", "-i", "color=gray:s=64x48:r=10:d=1", "-c:v", "ffv1", film)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	file, err := openVideo(film)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	probe, err := probeVideo(file)
	if err != nil {
		t.Fatal(err)
	}
	probe.Streams[0].Frames = "42"
	r := Report{File: film}
	stream, err := r.check(probe, Expectation{})
	if err != nil {
		t.Fatal(err)
	}
	if err := joinFailures(r.run(file, probe, stream, Checks{Frames: &FrameOptions{Seams: true}})); err != nil {
		t.Fatal(err)
	}
	c := r.FrameCounts
	if c.Reported == nil || *c.Reported != 42 || c.Timestamps == nil || *c.Timestamps != 10 || c.Decoded == nil || *c.Decoded != 10 {
		t.Fatalf("metadata displaced measured counts: %+v", c)
	}
}

func TestMissingDecoderOmitsCounts(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	file, err := os.CreateTemp(dir, "clip")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	times := []float64{0, .1}
	r := Report{FrameCounts: &FrameCounts{}}
	if failures := r.runFrames(file, 0, times, 1, FrameOptions{Cadence: true}, nil); len(failures) == 0 || r.FrameCounts.Decoded != nil {
		t.Errorf("counts %+v, failures %v", r.FrameCounts, failures)
	}
	target := &sheetTarget{}
	for _, source := range []bool{true, false} {
		counts := &FrameCounts{}
		if source {
			_, err = target.writeSourceSheet(file, 0, times, SheetOptions{Frames: &FrameRange{0, 1}}, counts)
		} else {
			_, err = target.writeSheet(file, 0, 1, "video", SheetOptions{FPS: 2}, counts)
		}
		if err == nil || counts.SheetExpected == nil || counts.SheetDecoded != nil {
			t.Errorf("source %t: counts %+v, error %v", source, counts, err)
		}
	}
}
