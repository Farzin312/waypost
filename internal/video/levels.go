package video

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
)

type LevelOptions struct {
	Path                    string
	IfPresent               bool
	MaxPeak, MaxDrift, Tail float64
}

type LevelReport struct {
	Status        string   `json:"status"`
	Source        string   `json:"source"`
	Integrated    float64  `json:"integrated_lufs"`
	Peak          float64  `json:"true_peak_dbtp"`
	Duration      float64  `json:"audio_duration_seconds"`
	VideoDuration float64  `json:"video_duration_seconds"`
	Delta         float64  `json:"av_drift_seconds"`
	MaxPeak       float64  `json:"max_true_peak_dbtp"`
	MaxDrift      float64  `json:"max_av_drift_seconds"`
	Tail          float64  `json:"allow_audio_tail_seconds"`
	Problems      []string `json:"problems"`
}

func hasAudio(p videoProbe) bool {
	s, _ := p.firstAudio()
	return s != nil
}

func (c Checks) audioPath() string {
	if c.Levels != nil && c.Levels.Path != "" {
		return c.Levels.Path
	}
	if c.Audio != nil {
		return c.Audio.Path
	}
	return ""
}

// Open a separate mix once for both checks. An explicit check or a supplied
// file must produce a measurement even when the picture has no audio track.
func (r *StoryReports) runSound(path string, file *os.File, probe videoProbe, duration float64, c Checks) (failures []error) {
	external := c.audioPath()
	var err error
	if external != "" {
		path = external
		file, err = openVideo(path)
		if err != nil {
			return []error{fmt.Errorf("audio file: %w", err)}
		}
		defer file.Close()
		probe, err = probeMedia(file, audioDemuxers, "audio or video")
		if err != nil {
			return []error{fmt.Errorf("audio file: %w", err)}
		}
	}
	present := external != "" || hasAudio(probe)
	if c.Audio != nil && (present || !c.Audio.IfPresent) {
		options := *c.Audio
		options.Path = external
		r.AudioTransitions, err = checkAudioTransitions(path, file, probe, options)
		failures = append(failures, err)
	}
	if c.Levels != nil && (present || !c.Levels.IfPresent) {
		options := *c.Levels
		options.Path = external
		r.AudioLevels, err = checkLevels(path, file, probe, duration, options)
		failures = append(failures, err)
	}
	return failures
}

func checkLevels(path string, file *os.File, probe videoProbe, duration float64, o LevelOptions) (*LevelReport, error) {
	s, index := probe.firstAudio()
	if s == nil {
		return nil, errors.New("no audio stream to judge; pass a mix with --audio-file")
	}
	if err := s.checkChannels(); err != nil {
		return nil, err
	}
	demuxers := videoDemuxers
	if o.Path != "" {
		demuxers = audioDemuxers
	}
	r := &LevelReport{Source: path, VideoDuration: duration, MaxPeak: o.MaxPeak, MaxDrift: o.MaxDrift, Tail: o.Tail, Problems: []string{}}
	if length := ExactNumber(s.Duration, false); length != nil {
		r.Duration, _ = length.Float64()
	} else {
		// A container duration may describe the picture instead. Count decoded
		// samples across every channel, without rounding to analysis windows.
		err := decodeMedia(file, "audio duration", demuxers, index, []string{"-ar", "48000", "-f", "s16le"}, func(out io.Reader) error {
			rate := int64(audioRate * s.Channels * 2)
			count, err := io.Copy(io.Discard, io.LimitReader(out, decodeSeconds*rate+1))
			if err != nil {
				return err
			}
			if count == 0 || count > decodeSeconds*rate || count%int64(s.Channels*2) != 0 {
				return errors.New("invalid or excessive decoded audio duration")
			}
			r.Duration = float64(count) / float64(rate)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	// ebur128 emits metadata at 100 ms intervals. Flush the last partial
	// window so a clipped last sample cannot disappear. Discard input tags.
	const filter = `ametadata=mode=delete,apad=pad_dur=0.1,ebur128=peak=true:metadata=1,ametadata=mode=print:file='pipe\:1'`
	if err := decodeMedia(file, "audio levels", demuxers, index, []string{"-af", filter, "-f", "null"}, r.readLevels); err != nil {
		return nil, err
	}
	r.judge()
	return r, storyFailure("audio levels", r.Problems)
}

func (r *LevelReport) readLevels(out io.Reader) error {
	lines := bufio.NewScanner(out)
	peaks, values := 0, 0
	// Padding adds one 100 ms block. Only the peak detector needs it.
	// Integrated loudness uses the last complete block of original sound.
	last := -70.0 // EBU R128 absolute gate before the first full window
	for lines.Scan() {
		key, value, _ := strings.Cut(lines.Text(), "=")
		if key != "lavfi.r128.I" && key != "lavfi.r128.true_peak" {
			continue
		}
		n, err := strconv.ParseFloat(value, 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return errors.New("invalid loudness measurement")
		}
		if key == "lavfi.r128.I" {
			values++
			r.Integrated, last = last, n
		} else {
			if n < 0 {
				return errors.New("invalid peak amplitude")
			}
			peaks++
			r.Peak = decibels(n)
		}
		if values > decodeSeconds*10+1 {
			return errors.New("audio exceeds the four-hour limit")
		}
	}
	if err := lines.Err(); err != nil {
		return err
	}
	if values == 0 || values != peaks {
		return errors.New("incomplete ebur128 true peak or loudness measurement")
	}
	return nil
}

func (r *LevelReport) judge() {
	r.Delta = r.Duration - r.VideoDuration
	if r.Peak > r.MaxPeak {
		r.Problems = append(r.Problems, fmt.Sprintf("true peak %.3f dBTP exceeds %g dBTP", r.Peak, r.MaxPeak))
	}
	if r.Delta < -r.MaxDrift-1e-9 || r.Delta > r.MaxDrift+r.Tail+1e-9 {
		r.Problems = append(r.Problems, fmt.Sprintf("A/V duration drift %+.6fs outside [%g, %g]s", r.Delta, -r.MaxDrift, r.MaxDrift+r.Tail))
	}
	r.Status = storyStatus(r.Problems)
}
