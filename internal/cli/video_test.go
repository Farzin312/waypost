package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestVideoInputs(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, args := range [][]string{{"--help"}, {"check", "-h"}} {
		var out bytes.Buffer
		if err := runVideo(args, &out); err != nil || !strings.Contains(out.String(), videoUsage) {
			t.Fatal(out.String(), err)
		}
	}
	for _, flags := range []string{"--size 640x", "--size 0x10", "--fps 0/0", "--fps NaN", "--fps +Inf", "--duration -1", "--duration 1/2", "--format yaml", "extra",
		"--motion-mode still", "--require-motion --motion-mode still-ok", "--allow-hold 0-6:map", "--max-still-sec 4", "--motion-mode still-ok --min-animated-ratio 0.5",
		"--require-motion --min-animated-ratio 1.1", "--require-motion --min-animated-ratio NaN", "--require-motion --max-still-sec Inf",
		"--require-motion --allow-hold 0-6", "--require-motion --allow-hold 0-6:", "--require-motion --allow-hold 6-6:map", "--require-motion --allow-hold=-1-6:map"} {
		args := append([]string{"check", "missing.mp4"}, strings.Fields(flags)...)
		if err := runVideo(args, io.Discard); err == nil || strings.Contains(err.Error(), "missing.mp4") {
			t.Errorf("%v should fail before opening input, got %v", args, err)
		}
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "movie.mp4")
	mustWriteFile(t, file, "data")
	invalid := []string{dir, "https://example.org/movie.mp4", "file:" + file, "//host/share/file", `\\host\share\file`}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(file, link); err == nil {
		invalid = append(invalid, link)
	}
	for _, path := range invalid {
		if err := runVideo([]string{"check", path}, io.Discard); err == nil || !strings.Contains(err.Error(), "local regular file") {
			t.Errorf("%q got %v", path, err)
		}
	}
	var out bytes.Buffer
	err := runVideo([]string{"check", file, "--format=json"}, &out)
	if err == nil || !strings.Contains(err.Error(), "ffprobe") || !strings.Contains(out.String(), `"status": "FAIL"`) {
		t.Fatal(out.String(), err)
	}
}

func TestVideoMetadata(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX ffprobe shim")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "clip %02d.mp4")
	mustWriteFile(t, file, "media\n")
	shim := filepath.Join(dir, "ffprobe")
	mustWriteFile(t, shim, `#!/bin/sh
set -eu
case "$*" in *"-protocol_whitelist fd "*"-format_whitelist mov,matroska,webm,avi "*"-i fd:") ;; *) exit 2;; esac
read -r input
[ "$input" = "media" ]
printf "%s" "$PROBE"
`)
	if err := os.Chmod(shim, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	const video = `{"codec_type":"video","codec_name":"h264","width":64,"height":48,"avg_frame_rate":"30000/1001","duration":"1.001000"}`
	const cover = `{"codec_type":"video","codec_name":"png","disposition":{"attached_pic":1}}`
	const audio = `{"codec_type":"audio","codec_name":"aac"}`
	check := func(streams, flags, failure string) {
		t.Helper()
		t.Setenv("PROBE", `{"streams":[`+streams+`],"format":{"duration":"2.0"}}`)
		var out bytes.Buffer
		err := runVideo(append([]string{"check", file, "--format=json"}, strings.Fields(flags)...), &out)
		var r videoReport
		if json.Unmarshal(out.Bytes(), &r) != nil {
			t.Fatal(out.String(), err)
		}
		if failure != "" {
			if err == nil || r.Status != "FAIL" || !strings.Contains(r.Error, failure) {
				t.Errorf("%s %s got %s, %v", streams, flags, out.String(), err)
			}
		} else if err != nil || r.Status != "PASS" || !r.Audio || r.Width != 64 || r.Height != 48 || r.FPS != 30000.0/1001 {
			t.Fatal(out.String(), err)
		}
	}
	check(cover+","+video+","+audio, "--size 64x48 --fps 60000/2002 --duration 1.001 --require-audio", "")
	check(strings.Replace(video, "1.001000", "N/A", 1)+","+audio, "--duration 2", "")
	check(video, "--size 65x48", "65x48")
	check(video, "--fps 29.97", "29.97")
	check(video, "--duration 1.00100000000000001", "1.00100000000000001")
	check(video, "--require-audio", "audio")
	check(cover+","+audio, "", "no video")
	check(audio, "", "no video")
	check(strings.Replace(video, "30000/1001", "0/0", 1), "", "frame rate")
	check(strings.Replace(video, "1.001000", "0", 1), "", "duration")
	check(strings.Replace(video, `"width":64`, `"width":0`, 1), "", "size")
	for _, field := range []string{`"nb_frames":"1"`, `"disposition":{"still_image":1}`, `"disposition":{"timed_thumbnails":1}`} {
		check("{"+field+","+video[1:], "", "no video")
	}
	t.Setenv("PROBE", "garbage")
	if err := runVideo([]string{"check", file}, io.Discard); err == nil {
		t.Fatal("malformed metadata passed")
	}
}

func TestVideoProbeLimits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX ffprobe shim")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "clip.mp4")
	mustWriteFile(t, file, "data")
	shim := filepath.Join(dir, "ffprobe")
	t.Setenv("PATH", dir)
	for _, test := range []struct{ script, want string }{
		{"printf '%300000s' x", "output exceeded"},
		{"printf '%300000s' x >&2", "output exceeded"},
		{"echo error >&2; echo '{}'", "ffprobe failed"},
		{"exit 1", "ffprobe failed"},
	} {
		mustWriteFile(t, shim, "#!/bin/sh\n"+test.script+"\n")
		if err := os.Chmod(shim, 0755); err != nil {
			t.Fatal(err)
		}
		err := runVideo([]string{"check", file}, io.Discard)
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("script %q got %v", test.script, err)
		}
	}
}

func TestVideoRealMedia(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("optional ffmpeg not installed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	protocols, err := exec.CommandContext(ctx, "ffprobe", "-hide_banner", "-protocols").Output()
	if err != nil || !bytes.Contains(protocols, []byte("  fd\n")) {
		t.Skip("optional ffprobe with fd support unavailable")
	}
	dir := t.TempDir()
	makeFile := func(name string, args ...string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		args = append([]string{"-v", "error", "-nostdin"}, args...)
		out, err := exec.CommandContext(ctx, "ffmpeg", append(args, path)...).CombinedOutput()
		if err != nil {
			t.Fatalf("generate %s: %v: %s", name, err, out)
		}
		return path
	}
	clip := makeFile("test clip.mp4", "-f", "lavfi", "-i", "color=size=64x48:rate=30000/1001", "-f", "lavfi", "-i", "anullsrc", "-t", "1", "-c:v", "mpeg4", "-c:a", "aac")
	var out bytes.Buffer
	err = runVideo([]string{"check", clip, "--size", "64x48", "--fps", "30000/1001", "--duration", "1.001", "--require-audio"}, &out)
	if err != nil || !strings.HasPrefix(out.String(), "PASS ") {
		t.Fatal(out.String(), err)
	}
	silent := makeFile("silent.mkv", "-i", clip, "-an", "-c", "copy")
	if err := runVideo([]string{"check", silent}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := runVideo([]string{"check", silent, "--require-audio"}, io.Discard); err == nil {
		t.Fatal("accepted silent clip")
	}
	audio := makeFile("audio.m4a", "-i", clip, "-vn", "-c", "copy")
	image := makeFile("frame01.png", "-i", clip, "-frames:v", "1")
	playlist := filepath.Join(dir, "playlist.mp4")
	mustWriteFile(t, playlist, "ffconcat version 1.0\nfile 'silent.mkv'\n")
	hls := filepath.Join(dir, "hls.mp4")
	mustWriteFile(t, hls, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXTINF:1,\nsilent.mkv\n#EXT-X-ENDLIST\n")
	for _, path := range []string{audio, image, playlist, hls} {
		if err := runVideo([]string{"check", path}, io.Discard); err == nil {
			t.Errorf("accepted %q", path)
		}
	}
}

func motionMedia(t *testing.T) func(name string, args ...string) string {
	t.Helper()
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("optional %s not installed", tool)
		}
		protocols, err := exec.CommandContext(t.Context(), tool, "-hide_banner", "-protocols").Output()
		if err != nil || !bytes.Contains(protocols, []byte("  fd\n")) {
			t.Skipf("optional %s with fd support unavailable", tool)
		}
	}
	dir := t.TempDir()
	return func(name string, args ...string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		args = append([]string{"-v", "error", "-nostdin", "-y"}, args...)
		if strings.HasSuffix(name, ".mp4") {
			args = append(args, "-c:v", "mpeg4", "-q:v", "3", "-pix_fmt", "yuv420p")
		}
		out, err := exec.CommandContext(t.Context(), "ffmpeg", append(args, path)...).CombinedOutput()
		if err != nil {
			t.Fatalf("generate %s: %v: %s", name, err, out)
		}
		return path
	}
}

func TestVideoMotionRealMedia(t *testing.T) {
	media := motionMedia(t)
	// Band-limited noise: detail everywhere, like a finely painted plate.
	paint := func(name, size, seed string) string {
		return media(name, "-f", "lavfi", "-i", "color=gray:size="+size, "-vf",
			"format=gray,noise=alls=100:allf=u:all_seed="+seed+",gblur=sigma=2,eq=contrast=5", "-frames:v", "1", "-update", "1")
	}
	plate := paint("plate.png", "1280x720", "7")
	tile := paint("tile.png", "120x120", "11")
	still := []string{"-loop", "1", "-framerate", "24", "-t", "6", "-i", plate}
	zoompan := func(z, x, y string) []string {
		return []string{"-i", plate, "-vf", "zoompan=z='" + z + "':x='" + x + "':y='" + y + "':d=144:s=640x360:fps=24"}
	}

	frozen := media("frozen.mp4", append(still, "-vf", "scale=640:360")...)
	tests := []struct {
		name, path, flags, failure string
		check                      func(*motionReport) bool
	}{
		{"frozen still", frozen, "--require-motion", "still image",
			func(r *motionReport) bool { return r.Frozen >= 5 && r.CameraOnly == 0 && r.Animated == 0 }},
		{"ken burns zoom and pan", media("zoom.mp4", zoompan("1+on*0.002", "(iw-iw/zoom)*on/144", "(ih-ih/zoom)/2")...), "--require-motion", "still image",
			func(r *motionReport) bool { return r.CameraOnly >= 5 && r.Animated == 0 }},
		{"quick pan over a still", media("pan.mp4", zoompan("2", "on*4", "ih/4")...), "--motion-mode documentary --max-still-sec 5", "still image",
			func(r *motionReport) bool { return r.CameraOnly >= 5 && r.Animated == 0 }},
		{"stills cut every two seconds", media("cuts.mp4", append(still, "-vf", "crop=640:360:x='floor(t/2)*300':y=100")...), "--require-motion", "moves independently",
			func(r *motionReport) bool { return r.MaxStaticRun < 3 && r.Frozen >= 4 }},
		{"independent motion", media("animated.mp4", append(still, "-loop", "1", "-framerate", "24", "-t", "6", "-i", tile, "-filter_complex",
			"[0]scale=640:360[b];[1]split=3[p][q][r];[b][p]overlay=x=40+60*t:y=30[c];[c][q]overlay=x=480-60*t:y=210[d];[d][r]overlay=x=260:y=220-30*t")...), "--require-motion", "",
			func(r *motionReport) bool { return r.AnimatedRatio >= 0.85 }},
		{"declared hold", frozen, "--require-motion --allow-hold", "",
			func(r *motionReport) bool {
				return r.DeclaredHold >= 5 && r.Measurable == 0 && r.Holds[0].Reason == "archival map study"
			}},
		{"plain fade", media("fade.mp4", "-f", "lavfi", "-i", "color=gray:size=320x180:rate=24:duration=6", "-vf", "fade=out:0:96"), "--require-motion", "nothing measurable",
			func(r *motionReport) bool { return r.Unknown >= 5 && r.Frozen == 0 && r.Animated == 0 }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			args := append([]string{"check", test.path, "--format=json"}, strings.Fields(test.flags)...)
			if test.name == "declared hold" {
				args = append(args, "0-6:archival map study")
			}
			var out bytes.Buffer
			err := runVideo(args, &out)
			var r videoReport
			if json.Unmarshal(out.Bytes(), &r) != nil || r.Motion == nil || !r.MotionChecked {
				t.Fatal(out.String(), err)
			}
			if test.failure == "" && err != nil || test.failure != "" && (err == nil || !strings.Contains(err.Error(), test.failure)) || !test.check(r.Motion) {
				t.Fatal(out.String(), err)
			}
		})
	}
	t.Run("metadata only", func(t *testing.T) {
		var out bytes.Buffer
		if err := runVideo([]string{"check", frozen}, &out); err != nil || !strings.HasSuffix(out.String(), "; motion NOT checked\n") {
			t.Fatal(out.String(), err)
		}
		out.Reset()
		if err := runVideo([]string{"check", frozen, "--format=json"}, &out); err != nil || !strings.Contains(out.String(), `"motion_checked": false`) || strings.Contains(out.String(), `"motion":`) {
			t.Fatal(out.String(), err)
		}
	})
}

// The pathname must never reach ffmpeg, and a decoder that stops early or
// complains must never look like a judged video.
func TestVideoMotionDecoderSandbox(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shims")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "clip.mp4")
	mustWriteFile(t, file, "media\n")
	shim := func(name, script string) {
		t.Helper()
		path := filepath.Join(dir, name)
		mustWriteFile(t, path, "#!/bin/sh\n"+script+"\n")
		if err := os.Chmod(path, 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	// The probe consumes stdin, so the decoder only sees "media" after a rewind.
	shim("ffprobe", `read -r input
echo '{"streams":[{"codec_type":"audio","codec_name":"aac"},{"codec_type":"video","codec_name":"h264","width":64,"height":48,"avg_frame_rate":"24/1","duration":"2"}]}'`)
	const guard = `case "$*" in *clip.mp4*) exit 2;; esac
case "$*" in *"-protocol_whitelist fd -format_whitelist mov,matroska,webm,avi -i fd: -map 0:1 "*) ;; *) exit 2;; esac
read -r input
[ "$input" = "media" ] || exit 2
`
	for _, test := range []struct{ script, want string }{
		{"head -c 230400 /dev/zero", "nothing measurable"},
		{"head -c 57600 /dev/zero", "nothing measurable"},
		{"exit 0", "no complete video frame"},
		{"head -c 60000 /dev/zero", "incomplete decoded frame"},
		{"head -c 230400 /dev/zero; echo damaged >&2", "could not decode"},
		{"head -c 230400 /dev/zero; exit 1", "could not decode"},
	} {
		shim("ffmpeg", guard+test.script)
		var out bytes.Buffer
		err := runVideo([]string{"check", file, "--require-motion", "--format=json"}, &out)
		if err == nil || !strings.Contains(err.Error(), test.want) || !strings.Contains(out.String(), `"status": "FAIL"`) {
			t.Errorf("script %q got %v", test.script, err)
		}
	}
	if err := os.Remove(filepath.Join(dir, "ffmpeg")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	shim("ffprobe", `echo '{"streams":[{"codec_type":"video","codec_name":"h264","width":64,"height":48,"avg_frame_rate":"24/1","duration":"2"}]}'`)
	if err := runVideo([]string{"check", file, "--require-motion"}, io.Discard); err == nil || !strings.Contains(err.Error(), "requires local ffmpeg") {
		t.Errorf("missing ffmpeg got %v", err)
	}
}

func TestMotionSummary(t *testing.T) {
	options := motionOptions{mode: "animated", minRatio: 0.5, maxStill: 1}
	F, C, A, U, H := motionFrozen, motionCameraOnly, motionAnimated, motionLowTexture, motionHeld
	for _, test := range []struct {
		classes []motionClass
		run     float64
		failure string
	}{
		{[]motionClass{F, C, A, A}, 1, ""},             // exactly at both limits
		{[]motionClass{A, A, A, F, C, F}, 1.5, "1.5s"}, // frozen and camera-only join into one still
		{[]motionClass{A, F, F, H, F, F, A, A, A}, 1, ""},
		{[]motionClass{A, F, F, A, F}, 1, "40.0%"},
		{[]motionClass{A, U, U}, 0, "could not judge most"}, // black never counts as motion
		{[]motionClass{H, U}, 0, "nothing measurable"},
		{[]motionClass{H, H}, 0, ""},
		{nil, 0, "nothing measurable"},
	} {
		r := summariseMotion(test.classes, options)
		err := r.judge()
		if r.MaxStaticRun != test.run || (err == nil) != (test.failure == "") || err != nil && !strings.Contains(err.Error(), test.failure) {
			t.Errorf("%v got %s, %v", test.classes, r, err)
		}
	}
}
