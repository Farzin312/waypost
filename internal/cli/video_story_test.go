package cli

import (
	"bytes"
	"encoding/json"
	"flag"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestVideoStoryInputs(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, flags := range [][]string{
		{"--audio-file", "mix.m4a"}, {"--allow-silence-hit", "1-2:hush"}, {"--check-audio-transitions=false", "--audio-file", "mix.m4a"},
		{"--check-audio-transitions", "--audio-file", ""}, {"--check-audio-transitions", "--allow-silence-hit", "1-2"}, {"--check-audio-transitions", "--allow-silence-hit", "2-1:hush"},
		{"--max-polarity-flips", "2"}, {"--allow-cut-jump", "3:storm"}, {"--check-cuts", "--max-polarity-flips", "-1"}, {"--check-cuts", "--max-polarity-flips", "1.5"},
		{"--check-cuts", "--allow-cut-jump", "3"}, {"--check-cuts", "--allow-cut-jump", "3: "}, {"--check-cuts", "--allow-cut-jump", "NaN:storm"},
		{"--max-wpm", "140"}, {"--min-gap-sec", "0.5"}, {"--max-pitch-jump-hz", "20"}, {"--voice-manifest", ""}, {"--voice-manifest", "v.json", "--max-wpm", "Inf"},
		{"--sheet-fps", "2"}, {"--sheet-range", "1-2"}, {"--contact-sheet", ""}, {"--contact-sheet", "sheet"}, {"--contact-sheet", "sheet.gif"}, {"--contact-sheet", "sheet.mp4"},
		{"--contact-sheet", "s.jpg", "--sheet-fps", "0"}, {"--contact-sheet", "s.jpg", "--sheet-fps", "-1"}, {"--contact-sheet", "s.jpg", "--sheet-fps", "NaN"},
		{"--contact-sheet", "s.jpg", "--sheet-fps", "0.0000000001"}, {"--contact-sheet", "s.jpg", "--sheet-fps", "0.00009"}, {"--contact-sheet", "s.jpg", "--sheet-fps", "1000.1"},
		{"--contact-sheet", "s.jpg", "--sheet-range", "5"}, {"--contact-sheet", "s.jpg", "--sheet-range", "5-5"}, {"--contact-sheet", "s.jpg", "--sheet-range", "6-5"}, {"--contact-sheet", "s.jpg", "--sheet-range", "-1-5"},
	} {
		if err := runVideo(append([]string{"check", "missing.mp4"}, flags...), io.Discard); err == nil || strings.Contains(err.Error(), "missing.mp4") {
			t.Errorf("%v should fail before opening input, got %v", flags, err)
		}
	}
}

// storyCheck runs the real command and returns its JSON report.
func storyCheck(t *testing.T, failure string, args ...string) videoReport {
	t.Helper()
	var out bytes.Buffer
	err := runVideo(append([]string{"check"}, append(args, "--json")...), &out)
	var r videoReport
	if decodeErr := json.Unmarshal(out.Bytes(), &r); decodeErr != nil {
		t.Fatal(decodeErr, out.String(), err)
	}
	if failure == "" && (err != nil || r.Status != "PASS") || failure != "" && (err == nil || r.Status != "FAIL" || !strings.Contains(err.Error(), failure)) {
		t.Fatalf("want failure %q, got %v\n%s", failure, err, out.String())
	}
	return r
}

func TestVideoAudioTransitionsRealMedia(t *testing.T) {
	media := motionMedia(t)
	film := media("film.mp4", "-f", "lavfi", "-i", "color=gray:size=64x48:rate=24:duration=2")
	score := func(name, gain string) string {
		return media(name, "-f", "lavfi", "-i", "aevalsrc='0.5*sin(2*PI*220*t)*("+gain+")|0.5*sin(2*PI*220*t)*("+gain+")':d=8:s=48000")
	}
	swell := "min(1,t/1.2)"
	hole := score("hole.wav", swell+"*if(between(t,3,5),0,1)")
	for _, test := range []struct {
		name, path, failure string
		flags               []string
		steps               int
		cold                bool
	}{
		{"swell, half-second duck and closing fade", score("smooth.ogg", swell+"*(1-0.88*clip((t-3)/0.5,0,1)+0.88*clip((t-5)/0.5,0,1))*clip((8-t)/1,0,1)"), "", nil, 0, false},
		{"fade up from silence in 0.4s", score("rise.wav", "clip((t-2.1)/0.4,0,1)"), "", nil, 0, false},
		{"square-wave duck", score("duck.wav", swell+"*if(between(t,3.1,5.1),0.12,0.72)"), "2 problems", nil, 2, false},
		{"hole cut into the score", hole, "digital silence", nil, 2, false},
		{"declared hole", hole, "", []string{"--allow-silence-hit", "3-5:the lamp goes out"}, 0, false},
		{"gentle fade into a hole", score("sink.wav", swell+"*(1-clip((t-2)/1,0,1)+clip((t-5)/1,0,1))"), "digital silence", nil, 1, false},
		{"quiet score that stops and returns", score("quiet.wav", "0.009*if(between(t,3,5),0,1)"), "digital silence", nil, 1, false},
		{"slow fade into silence and back", score("slow.wav", swell+"*pow(10,-5*(clip((t-1.5)/2,0,1)-clip((t-6)/1.5,0,1)))"), "digital silence", nil, 1, false},
		{"quiet score that ends", score("ends.wav", "0.009*lt(t,5)"), "", nil, 0, false},
		{"cold start", score("cold.wav", "1"), "cold start", nil, 0, true},
		{"cold start after a sliver of silence", score("late.wav", "gte(t,0.17)"), "cold start", nil, 0, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			r := storyCheck(t, test.failure, append([]string{film, "--check-audio-transitions", "--audio-file", test.path}, test.flags...)...)
			a := r.AudioTransitions
			if a == nil || len(a.Abrupt) != test.steps || a.ColdStart != test.cold || a.Source != test.path || r.Audio || r.Cuts != nil || r.Voice != nil {
				t.Fatalf("%+v", a)
			}
		})
	}

	t.Run("the film's own sound", func(t *testing.T) {
		storyCheck(t, "--audio-file", film, "--check-audio-transitions")
		scored := media("scored.mkv", "-i", film, "-i", hole, "-c:v", "copy", "-c:a", "flac")
		if a := storyCheck(t, "digital silence", scored, "--check-audio-transitions").AudioTransitions; a.Source != scored {
			t.Fatalf("%+v", a)
		}
	})
	t.Run("out-of-phase stereo is not silence", func(t *testing.T) {
		wide := media("wide.wav", "-f", "lavfi", "-i", "aevalsrc='0.5*sin(2*PI*220*t)*min(1,t)|-0.5*sin(2*PI*220*t)*min(1,t)':d=3:s=48000")
		storyCheck(t, "", film, "--check-audio-transitions", "--audio-file", wide)
	})
	t.Run("a playlist is not an audio file", func(t *testing.T) {
		playlist := filepath.Join(t.TempDir(), "mix.wav")
		mustWriteFile(t, playlist, "ffconcat version 1.0\nfile '"+hole+"'\n")
		storyCheck(t, "audio file: ffprobe failed", film, "--check-audio-transitions", "--audio-file", playlist)
	})
}

func TestVideoCutsRealMedia(t *testing.T) {
	media := motionMedia(t)
	film := func(name string, shots ...string) string {
		var args []string
		graph := ""
		for i, shot := range shots {
			colour, seconds, _ := strings.Cut(shot, "/")
			args = append(args, "-f", "lavfi", "-i", "color="+colour+":size=320x180:rate=24:duration="+seconds)
			graph += "[" + string(rune('0'+i)) + "]"
		}
		return media(name, append(args, "-filter_complex", graph+"concat=n="+string(rune('0'+len(shots))))...)
	}
	const day, dusk, night = "0xE0D0A0", "0x905840", "0x101830"
	pingPong := film("pingpong.mp4", day+"/3", night+"/3", day+"/3")
	for _, test := range []struct {
		name, path, failure string
		flags               []string
		flips, undeclared   int
	}{
		{"day, night, day", pingPong, "cuts: 2 problems", nil, 2, 2},
		{"declared return to day", pingPong, "", []string{"--allow-cut-jump", "6:the storm ends as the door opens"}, 2, 1},
		{"accepted by the caller", pingPong, "", []string{"--max-polarity-flips", "2"}, 2, 2},
		{"day through dusk to night", film("dusk.mp4", day+"/3", dusk+"/3", night+"/3"), "", nil, 1, 1},
		{"fade through black", film("black.mp4", day+"/3", "black/2", day+"/3"), "", nil, 0, 0},
		{"lightning", film("flash.mp4", night+"/3", "white/0.4", night+"/3"), "", nil, 0, 0},
		{"slow turn there and back", media("turn.mp4", "-f", "lavfi", "-i", "color=white:size=320x180:rate=24:duration=12", "-vf",
			"geq=lum='140+100*cos(2*PI*T/12)':cb=128:cr=128"), "(gradual)", nil, 2, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			c := storyCheck(t, test.failure, append([]string{test.path, "--check-cuts"}, test.flags...)...).Cuts
			if c == nil || len(c.Flips) != test.flips || c.Undeclared != test.undeclared {
				t.Fatalf("%+v", c)
			}
		})
	}
	c := storyCheck(t, "cuts: 2 problems", pingPong, "--check-cuts", "--max-polarity-flips", "0").Cuts
	if len(c.HardCuts) != 2 || len(c.Shots) != 3 || c.Shots[1].Band != "dark" || c.Flips[1].At != 6 || c.Flips[1].Kind != "cut" || c.Shots[0].Warmth <= c.Shots[1].Warmth {
		t.Fatalf("%+v", c)
	}
}

// Which films pass, and which declarations explain a flip, depend on the exact
// half second that a frame falls in. Finding more cuts must not move that.
func TestVideoFlipsKeepTheirHalfSeconds(t *testing.T) {
	media := motionMedia(t)
	day := func(name, rate, seconds, filter string) string {
		return media(name, "-f", "lavfi", "-i", "color=0xe0d0a0:size=320x180:rate="+rate+":duration="+seconds, "-vf", filter)
	}
	night := func(name, frames string) string {
		return day(name, "30", "4", "drawbox=c=0x101830:t=fill:enable=between(n\\,"+frames+")")
	}
	fades := day("fades.mp4", "24", "9", "fade=out:s=68:n=4:c=0x905840,fade=out:s=122:n=22:c=0x101830")
	dusk := day("dusk.mp4", "24", "9", "drawbox=c=0x905840:t=fill:enable=gte(n\\,72),drawbox=c=0x101830:t=fill:enable=gte(n\\,144)")
	for _, test := range []struct {
		name, path, failure string
		flags               []string
		flips               []float64
	}{
		{"30 fps, night on frames 37 to 53", night("late.mp4", "37\\,53"), "cuts: 2 problems", nil, []float64{1, 2}},
		{"30 fps, night on frames 36 to 51", night("early.mp4", "36\\,51"), "", nil, nil},
		{"declared where the light first jumps", fades, "", []string{"--max-polarity-flips", "0", "--allow-cut-jump", "3:planned"}, []float64{3}},
		{"dusk flips when night comes", dusk, "", []string{"--max-polarity-flips", "0", "--allow-cut-jump", "6.75:night falls"}, []float64{6}},
		{"a declaration out of reach", dusk, "cuts: 6.0s", []string{"--max-polarity-flips", "0", "--allow-cut-jump", "3:night falls"}, []float64{6}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var flips []float64
			for _, flip := range storyCheck(t, test.failure, append([]string{test.path, "--check-cuts"}, test.flags...)...).Cuts.Flips {
				flips = append(flips, flip.At)
			}
			if !slices.Equal(flips, test.flips) {
				t.Fatalf("flips at %v, want %v", flips, test.flips)
			}
		})
	}
}

// Shots are told apart by what is in them, so the dark ones count too, and a
// camera or a flash inside one shot does not.
func TestVideoFindsCutsAndDissolves(t *testing.T) {
	media := motionMedia(t)
	const dim = ",lutrgb=r=val*0.22:g=val*0.22:b=val*0.22"
	film := func(name, graph string) string {
		return media(name, "-filter_complex", graph+",format=yuv420p")
	}
	source := func(kind, seconds string) string { return kind + "=size=320x180:rate=24:duration=" + seconds }
	// One wide still that a camera can cross.
	wide := source("testsrc2", "1") + "[a];" + source("smptebars", "1") + "[b];" + source("testsrc", "1") + "[c];" + source("yuvtestsrc", "1") + "[d];" + source("smptehdbars", "1") +
		"[e];[a][b][c][d][e]hstack=5,trim=end_frame=1,loop=loop=95:size=1,setpts=N/24/TB,crop=320:180:y=0:x="
	for _, test := range []struct {
		name, path      string
		cuts, dissolves []float64
	}{
		{"dark to dark", film("dark.mp4", source("testsrc2", "2")+dim+"[a];"+source("smptebars", "2")+dim+"[b];[a][b]concat"), []float64{2}, nil},
		{"short shots", film("short.mp4", source("testsrc2", "1")+dim+"[a];"+source("smptebars", "0.5")+dim+"[b];"+source("yuvtestsrc", "1")+"[c];[a][b][c]concat=n=3"), []float64{1, 1.5}, nil},
		{"slow pan", film("pan.mp4", wide+"n*8"), nil, nil},
		{"whip pan", film("whip.mp4", wide+"1280*clip((n-40)/8\\,0\\,1)"), nil, nil},
		{"one-frame flash", film("flash1.mp4", source("testsrc2", "4")+dim+",drawbox=c=white:t=fill:enable=eq(n\\,48)"), nil, nil},
		{"two-frame flash", film("flash2.mp4", source("testsrc2", "4")+dim+",drawbox=c=white:t=fill:enable=between(n\\,48\\,49)"), nil, nil},
		{"flash that dies away", film("decay.mp4", source("testsrc2", "4")+dim+",fade=in:48:9:color=white:enable=gte(n\\,48)"), nil, nil},
		{"dissolve", film("dissolve.mp4", source("testsrc2", "3")+dim+"[a];"+source("smptebars", "3")+dim+"[b];[a][b]xfade=fade:duration=1:offset=2"), nil, []float64{2.5}},
		{"fade from black", film("fade.mp4", source("smptebars", "3")+",fade=in:12:24"), nil, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			c := storyCheck(t, "", test.path, "--check-cuts").Cuts
			near := func(a, b float64) bool { return math.Abs(a-b) <= 0.1 }
			if !slices.Equal(c.HardCuts, append([]float64{}, test.cuts...)) || !slices.EqualFunc(c.Dissolves, test.dissolves, near) || len(c.Shots) != len(test.cuts)+1 {
				t.Fatalf("%+v", c)
			}
		})
	}
}

// Mean luma from a real opening that fades up from black, and its mirror image.
// A fade passes through dark on its way and must not count as a night scene.
func TestCutFades(t *testing.T) {
	for _, lumas := range [][]float64{
		{9.6, 66.1, 106.1, 132.2, 130.2, 130.2},
		{130.2, 130.2, 132.2, 106.1, 66.1, 9.6, 66.1, 106.1, 132.2, 130.2},
	} {
		var samples []cutSample
		for _, luma := range lumas {
			samples = append(samples, cutSample{luma: luma})
		}
		if r := judgeCuts(samples, cutOptions{}); len(r.Flips) != 0 {
			t.Errorf("%v flipped: %+v", lumas, r.Flips)
		}
	}
}

func TestDeclaredJumpExplainsOneFlip(t *testing.T) {
	var samples []cutSample
	for _, luma := range []float64{40, 40, 180, 180, 40, 40, 40} { // flips at 1.0 and 2.0 s
		samples = append(samples, cutSample{luma: luma})
	}
	for name, tc := range map[string]struct {
		jumps   []cutJump
		reasons []string
	}{
		"one between two": {[]cutJump{{1.5, "a"}}, []string{"a", ""}},
		"nearest":         {[]cutJump{{1.6, "a"}}, []string{"", "a"}},
		"one each":        {[]cutJump{{1.7, "b"}, {1.3, "a"}}, []string{"a", "b"}},
		"both near one":   {[]cutJump{{1.5, "a"}, {1.1, "b"}}, []string{"b", "a"}},
		"out of reach":    {[]cutJump{{2.8, "a"}}, []string{"", ""}},
	} {
		r := judgeCuts(samples, cutOptions{jumps: tc.jumps})
		var got []string
		undeclared := 0
		for _, flip := range r.Flips {
			got = append(got, flip.Reason)
			if flip.Reason == "" {
				undeclared++
			}
		}
		if !slices.Equal(got, tc.reasons) || r.Undeclared != undeclared || len(r.Problems) != undeclared {
			t.Errorf("%s: %q, undeclared %d, %q", name, got, r.Undeclared, r.Problems)
		}
	}
}

func TestCueTakesTheNearestLine(t *testing.T) {
	lines, _, err := clipVoiceLines([]byte(`{"clips":[{"path":"a.mp4","storyLines":[{"startSec":1.0,"text":"near","speaker":"june"},{"startSec":1.04,"text":"exact","speaker":"ruth"}],
		"audio":{"storyLines":[{"startSec":3,"text":"nested","speaker":"pip"}],"voiceCues":[{"startSec":1.04,"file":"a"},{"startSec":1.0,"file":"b","text":"own words"},{"startSec":3,"file":"c","speaker":"own"}]}}]}`), "a.mp4")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, line := range lines {
		got = append(got, line.Text+"/"+line.Speaker)
	}
	if !slices.Equal(got, []string{"exact/ruth", "own words/june", "nested/own"}) {
		t.Errorf("%q", got)
	}
}

// "false" turns a switch off. As a path it is a file name.
func TestPathNamedFalse(t *testing.T) {
	for _, tc := range []struct {
		args                string
		audio, voice, wrong bool
	}{
		{"--voice-manifest false --max-wpm 140", false, true, false},
		{"--check-audio-transitions --audio-file false", true, false, false},
		{"--check-audio-transitions=false", false, false, false},
		{"--check-audio-transitions=false --audio-file false", false, false, true},
	} {
		f := flag.NewFlagSet("check", flag.ContinueOnError)
		in := videoStoryFlags(f)
		if err := f.Parse(strings.Fields(tc.args)); err != nil {
			t.Fatal(err)
		}
		checks, err := in.checks()
		if (err != nil) != tc.wrong || (checks.audio != nil) != tc.audio || (checks.voice != nil) != tc.voice ||
			tc.voice && checks.voice.path != "false" || tc.audio && checks.audio.path != "false" {
			t.Errorf("%s: %+v, %v", tc.args, checks, err)
		}
	}
}

func TestVideoVoiceRealMedia(t *testing.T) {
	media := motionMedia(t)
	film := media("prologue.mp4", "-f", "lavfi", "-i", "color=gray:size=64x48:rate=24:duration=2")
	dir := filepath.Dir(film)
	if err := os.Mkdir(filepath.Join(dir, "Audio"), 0755); err != nil {
		t.Fatal(err)
	}
	speak := func(name, hertz, seconds string) {
		media(filepath.Join("Audio", name), "-f", "lavfi", "-i", "aevalsrc='(0.2*sin(2*PI*"+hertz+"*t)+0.2*sin(4*PI*"+hertz+"*t)+0.1*sin(6*PI*"+hertz+"*t))*(0.6+0.4*sin(2*PI*3*t))':d="+seconds+":s=48000")
	}
	speak("a.ogg", "160", "4")
	speak("b.ogg", "168", "4")
	speak("c.ogg", "164", "4")
	speak("fast.ogg", "162", "2")
	speak("high.ogg", "203", "4")
	media("Audio/hush.wav", "-f", "lavfi", "-i", "anullsrc", "-t", "2")
	media("Audio/padded.mkv", "-f", "lavfi", "-i", "color=gray:size=64x48:rate=24:duration=5", "-f", "lavfi", "-i", "aevalsrc='0.3*sin(2*PI*160*t)':d=1:s=48000", "-c:a", "pcm_s16le")
	const words = "Some roads out — of town never stop at all." // nine words, 135 wpm over 4 s
	manifest := func(name, body string) string {
		path := filepath.Join(dir, name)
		mustWriteFile(t, path, strings.ReplaceAll(body, "WORDS", words))
		return path
	}
	list := func(name, second, start string) string {
		return manifest(name, `[{"file":"c.ogg","text":"WORDS","startSec":10},{"file":"a.ogg","text":"WORDS","startSec":0.5},{"file":"`+second+`","text":"WORDS","startSec":`+start+`}]`)
	}
	clip := `{"path":"prologue.mp4","storyLines":[{"startSec":0.5,"text":"WORDS"},{"startSec":5.2,"text":"WORDS"}],"audio":{"voiceCues":[{"startSec":0.5,"file":"a.ogg","speaker":"narrator"},{"startSec":5.2,"file":"b.ogg","speaker":"narrator"}]}}`
	for _, test := range []struct {
		name, path, failure string
		flags               []string
		lines               int
	}{
		{"calm", list("calm.json", "b.ogg", "5.2"), "", nil, 3},
		{"rushed", list("fast.json", "fast.ogg", "5.2"), "rushed at 270 wpm", nil, 3},
		{"accepted pace", list("pace.json", "fast.ogg", "5.2"), "", []string{"--max-wpm", "280"}, 3},
		{"crushed pause", list("tight.json", "b.ogg", "4.65"), "only 0.15s", nil, 3},
		{"overlap", list("over.json", "b.ogg", "4.3"), "before the previous line ends", nil, 3},
		{"pitch jump", list("high.json", "high.ogg", "5.2"), "Hz from the narrator median", nil, 3},
		{"two speakers have two registers", manifest("two.json", `[{"file":"a.ogg","text":"WORDS","startSec":0},{"file":"high.ogg","text":"WORDS","startSec":5,"speaker":"ruth"}]`), "", nil, 2},
		{"two takes apart", manifest("pair.json", `[{"file":"a.ogg","text":"WORDS","startSec":0},{"file":"high.ogg","text":"WORDS","startSec":5}]`), "Hz from the narrator median", nil, 2},
		{"cinema manifest", manifest("cinema.json", `{"clips":[{"path":"other.mp4","audio":{}},`+clip+`]}`), "", nil, 2},
		{"media index", manifest("index.json", `{"voices":[{"id":"x"}],"videos":[{"video":"any/where/prologue.mp4","storyLines":[{"startSec":0.5,"text":"WORDS"}],"voiceCues":[{"startSec":0.5,"file":"Audio/a.ogg"}]},{"video":"other.mp4"}]}`), "", nil, 1},
		{"index without recordings", manifest("bare.json", `{"videos":[{"video":"prologue.mp4","storyLines":[{"startSec":0.5,"text":"WORDS"}]}]}`), "no voiceCues", nil, 0},
		{"no entry for this film", manifest("none.json", `{"clips":[{"path":"x.mp4"},{"path":"y.mp4"}]}`), "found 0", nil, 0},
		{"missing recording", list("lost.json", "lost.ogg", "5.2"), "not found", nil, 0},
		{"silent recording", list("hush.json", "hush.wav", "5.2"), "silent", nil, 0},
		{"no start", manifest("start.json", `[{"file":"a.ogg","text":"WORDS"}]`), "needs file, text and startSec", nil, 0},
		{"empty", manifest("empty.json", `[]`), "got 0", nil, 0},
		{"lines under audio", manifest("nested.json", `{"clips":[{"path":"prologue.mp4","audio":{"storyLines":[{"startSec":0.5,"text":"WORDS"}],"voiceCues":[{"startSec":0.5,"file":"a.ogg"}]}}]}`), "", nil, 1},
		{"speakers on the lines", manifest("cast.json", `{"clips":[{"path":"prologue.mp4","storyLines":[{"startSec":0.5,"text":"WORDS","speaker":"june"},{"startSec":5.5,"text":"WORDS","speaker":"ruth"}],
			"audio":{"voiceCues":[{"startSec":0.5,"file":"a.ogg"},{"startSec":5.5,"file":"high.ogg","text":"WORDS"}]}}]}`), "", nil, 2},
		{"padded container", manifest("padded.json", `[{"file":"padded.mkv","text":"One two three four five.","startSec":0}]`), "rushed at 300 wpm", nil, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			r := storyCheck(t, test.failure, append([]string{film, "--voice-manifest", test.path}, test.flags...)...)
			if test.lines == 0 && r.Voice != nil || test.lines > 0 && (r.Voice == nil || len(r.Voice.Lines) != test.lines || r.Voice.NoPitch != 0) {
				t.Fatalf("%+v", r.Voice)
			}
		})
	}

	t.Run("one run reports every failure", func(t *testing.T) {
		var out bytes.Buffer
		err := runVideo([]string{"check", film, "--check-audio-transitions", "--check-cuts", "--voice-manifest", list("all.json", "fast.ogg", "5.2")}, &out)
		if err == nil || !strings.Contains(err.Error(), "--audio-file") || !strings.Contains(err.Error(), "narration") ||
			!strings.Contains(out.String(), "PASS cuts:") || !strings.Contains(out.String(), "FAIL narration:") || strings.Contains(out.String(), "metadata") {
			t.Fatal(out.String(), err)
		}
	})
}

func TestMedianPitch(t *testing.T) {
	voice := func(hertz float64, harmonics []float64, noise float64) []int16 {
		pcm := make([]int16, pitchRate)
		seed := uint32(1)
		for i := range pcm {
			seed = seed*1664525 + 1013904223
			v := noise * (float64(seed>>16)/32768 - 1)
			for h, gain := range harmonics {
				v += gain * math.Sin(2*math.Pi*hertz*float64(h+1)*float64(i)/pitchRate)
			}
			pcm[i] = int16(v * 8000)
		}
		return pcm
	}
	for _, hertz := range []float64{85, 120, 168, 203, 310} {
		for name, harmonics := range map[string][]float64{"plain": {1, 0.6, 0.4, 0.2}, "weak fundamental": {0.1, 1, 0.8, 0.5}} {
			if got := medianPitch(voice(hertz, harmonics, 0.2)); math.Abs(got-hertz) > 2 {
				t.Errorf("%s voice at %g Hz measured %.1f", name, hertz, got)
			}
		}
	}
	if got := medianPitch(voice(0, nil, 1)); got != 0 {
		t.Errorf("noise measured %.1f Hz", got)
	}
	if got := medianPitch(make([]int16, pitchRate)); got != 0 {
		t.Errorf("silence measured %.1f Hz", got)
	}
	if got := medianPitch(nil); got != 0 {
		t.Errorf("empty recording measured %.1f Hz", got)
	}
}

func TestVoiceJudgement(t *testing.T) {
	r := voiceReport{MaxWPM: 155, MinGap: 0.4, MaxJump: 28, Lines: []voiceLineReport{
		{Speaker: "narrator", Text: "Go.", End: 0.2, Duration: 0.2},                                               // too short for a pace
		{Speaker: "narrator", Text: "One two three four.", Start: 0.6, End: 2.6, Duration: 2, Pitch: 160},         // exactly on the floor
		{Speaker: "narrator", Text: "One two — three, 4 five.", Start: 3.1, End: 5.1, Duration: 2, Pitch: 188},    // exactly on the pitch limit
		{Speaker: "narrator", Text: "One two three four five.", Start: 5.4, End: 7.4, Duration: 2, Pitch: 131.99}, // both broken
	}}
	r.judge()
	if len(r.Problems) != 2 || r.NoPitch != 1 || r.Lines[2].Words != 5 || r.Median["narrator"] != 160 || !strings.Contains(r.String(), "pitch_not_measured=1") {
		t.Fatalf("%s\n%s", r.String(), strings.Join(r.Problems, "\n"))
	}
}
