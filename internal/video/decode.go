package video

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"time"
)

// Only single-file demuxers: none of these can open a second file or a URL.
const (
	videoDemuxers = "mov,matroska,webm,avi"
	audioDemuxers = videoDemuxers + ",ogg,wav,flac,mp3,aac,aiff"

	maxAudioChannels = 64 // the count comes from the file and sizes a buffer

	decodeTimeout = 15 * time.Minute
	decodeSeconds = 4 * 3600 // longer input fails, never truncates
)

func probeVideo(file *os.File) (videoProbe, error) {
	return probeMedia(file, videoDemuxers, "MOV/MP4, Matroska/WebM or AVI")
}

func probeMedia(file *os.File, demuxers, kinds string) (videoProbe, error) {
	var probe videoProbe
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return probe, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error",
		"-protocol_whitelist", "fd", "-format_whitelist", demuxers,
		"-enable_drefs", "0", "-use_absolute_path", "0",
		"-show_entries", "stream=codec_name,codec_type,width,height,channels,avg_frame_rate,duration,nb_frames:stream_disposition=attached_pic,still_image,timed_thumbnails:format=duration",
		"-of", "json", "-i", "fd:")
	var out, diagnostics videoOutput
	cmd.Stdin, cmd.Stdout, cmd.Stderr = file, &out, &diagnostics
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	switch {
	case ctx.Err() != nil:
		return probe, fmt.Errorf("ffprobe timed out: %w", ctx.Err())
	case errors.Is(err, exec.ErrNotFound):
		return probe, errors.New("video check requires local ffprobe on PATH with fd support")
	case out.overflow || diagnostics.overflow:
		return probe, errors.New("ffprobe output exceeded limit")
	case err != nil || diagnostics.buf.Len() != 0:
		return probe, fmt.Errorf("ffprobe failed (requires fd support and a valid %s file)", kinds)
	case json.Unmarshal(out.buf.Bytes(), &probe) != nil:
		return probe, errors.New("invalid ffprobe JSON")
	}
	return probe, nil
}

// firstAudio returns the first usable audio stream and its index.
func (p videoProbe) firstAudio() (*videoStream, int) {
	for i := range p.Streams {
		if s := &p.Streams[i]; s.Type == "audio" && s.Codec != "" && s.Codec != "unknown" && s.Channels > 0 {
			return s, i
		}
	}
	return nil, 0
}

func (s *videoStream) checkChannels() error {
	if s.Channels > maxAudioChannels {
		return fmt.Errorf("audio stream claims %d channels (limit %d)", s.Channels, maxAudioChannels)
	}
	return nil
}

// decodeMedia streams one decoded track to read. It reads an already-checked
// regular file on stdin, exactly like probeMedia, so the pathname never reaches
// ffmpeg. MOV external references stay off by default; ffmpeg rejects those
// MOV-only options for other containers. A decoder that stops early or complains
// is an error, because a partly decoded file must never look judged.
func decodeMedia(file *os.File, subject, demuxers string, stream int, output []string, read func(io.Reader) error) error {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), decodeTimeout)
	defer cancel()
	args := append([]string{"-v", "error", "-nostdin",
		"-protocol_whitelist", "fd", "-format_whitelist", demuxers,
		"-i", "fd:", "-map", "0:" + strconv.Itoa(stream)}, output...)
	cmd := exec.CommandContext(ctx, "ffmpeg", append(args, "pipe:1")...)
	var diagnostics videoOutput
	cmd.Stdin, cmd.Stderr = file, &diagnostics
	cmd.WaitDelay = time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return fmt.Errorf("%s check requires local ffmpeg on PATH with fd support", subject)
		}
		return fmt.Errorf("start ffmpeg: %w", err)
	}
	readErr := read(stdout)
	if readErr != nil {
		cancel()
	}
	waitErr := cmd.Wait()
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return fmt.Errorf("ffmpeg timed out: %w", ctx.Err())
	case readErr != nil:
		return readErr
	case waitErr != nil || diagnostics.overflow || diagnostics.buf.Len() != 0:
		return fmt.Errorf("ffmpeg could not decode the whole file cleanly, so %s was not judged", subject)
	}
	return nil
}
