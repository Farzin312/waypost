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
	for _, flags := range []string{"--size 640x", "--size 0x10", "--fps 0/0", "--fps NaN", "--fps +Inf", "--duration -1", "--duration 1/2", "--format yaml", "extra"} {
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
