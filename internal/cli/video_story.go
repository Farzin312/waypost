package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// The story checks look at the assembled cut: how the sound moves, how the light
// moves from shot to shot, and how the narrator speaks. Each is opt-in. They
// catch breaks a list of good stills and good stems cannot show, and they do not
// judge taste.
type storyChecks struct {
	audio *audioOptions
	cuts  *cutOptions
	voice *voiceOptions
}

type storyReports struct {
	AudioTransitions *audioReport `json:"audio_transitions,omitempty"`
	Cuts             *cutReport   `json:"cuts,omitempty"`
	Voice            *voiceReport `json:"voice,omitempty"`
}

type cutJump struct {
	At     float64 `json:"at_seconds"`
	Reason string  `json:"reason"`
}

type videoStoryInput struct {
	flags *flag.FlagSet
	audio audioOptions
	cuts  cutOptions
	voice voiceOptions
}

func videoStoryFlags(f *flag.FlagSet) *videoStoryInput {
	in := &videoStoryInput{
		flags: f,
		cuts:  cutOptions{maxFlips: 1},
		voice: voiceOptions{maxWPM: 155, minGap: 0.40, maxJump: 28},
	}
	number := func(name, usage string, target *float64) {
		f.Func(name, usage, func(value string) (err error) {
			*target, err = motionNumber(value)
			return err
		})
	}
	f.Bool("check-audio-transitions", false, "fail abrupt level cliffs and a loud cold start")
	f.StringVar(&in.audio.path, "audio-file", "", "judge this audio file (ideally the music stem) instead of the video's own sound")
	f.Func("allow-silence-hit", "declared dramatic silence as START-END:REASON in seconds (repeatable)", func(value string) error {
		hit, err := parseMotionHold(value)
		in.audio.hits = append(in.audio.hits, hit)
		return err
	})
	f.Bool("check-cuts", false, "fail unexplained flips between bright and dark shots")
	f.Func("max-polarity-flips", "undeclared bright/dark flips to accept (default 1)", func(value string) error {
		n, err := strconv.ParseUint(value, 10, 16)
		in.cuts.maxFlips = int(n)
		if err != nil {
			return errors.New("expected a whole number")
		}
		return nil
	})
	f.Func("allow-cut-jump", "declared bright/dark flip as SECONDS:REASON (repeatable)", func(value string) error {
		at, reason, _ := strings.Cut(value, ":")
		seconds, err := motionNumber(at)
		if reason = strings.TrimSpace(reason); err != nil || reason == "" {
			return errors.New("expected SECONDS:REASON with a written reason")
		}
		in.cuts.jumps = append(in.cuts.jumps, cutJump{seconds, reason})
		return nil
	})
	f.StringVar(&in.voice.path, "voice-manifest", "", "JSON list of voice lines, or a cinema manifest with voiceCues and storyLines")
	number("max-wpm", "fastest accepted line in words per minute (default 155)", &in.voice.maxWPM)
	number("min-gap-sec", "shortest accepted pause between lines in seconds (default 0.40)", &in.voice.minGap)
	number("max-pitch-jump-hz", "largest accepted distance from the speaker's median pitch (default 28)", &in.voice.maxJump)
	return in
}

// checks refuses an option whose check was not requested, so a typo can never
// look like a check that ran.
func (in *videoStoryInput) checks() (storyChecks, error) {
	// Only a switch can be given and still be off. For a path, "false" is a name.
	set := map[string]bool{}
	in.flags.Visit(func(f *flag.Flag) {
		toggle, ok := f.Value.(interface{ IsBoolFlag() bool })
		set[f.Name] = !ok || !toggle.IsBoolFlag() || f.Value.String() == "true"
	})
	for _, group := range []struct {
		check   string
		options []string
	}{
		{"check-audio-transitions", []string{"audio-file", "allow-silence-hit"}},
		{"check-cuts", []string{"max-polarity-flips", "allow-cut-jump"}},
		{"voice-manifest", []string{"max-wpm", "min-gap-sec", "max-pitch-jump-hz"}},
	} {
		for _, name := range group.options {
			if _, given := set[name]; given && !set[group.check] {
				return storyChecks{}, fmt.Errorf("--%s needs --%s", name, group.check)
			}
		}
	}
	for name, value := range map[string]string{"audio-file": in.audio.path, "voice-manifest": in.voice.path} {
		if set[name] && value == "" {
			return storyChecks{}, fmt.Errorf("--%s needs a path", name)
		}
	}
	var c storyChecks
	if set["check-audio-transitions"] {
		c.audio = &in.audio
	}
	if set["check-cuts"] {
		c.cuts = &in.cuts
	}
	if set["voice-manifest"] {
		c.voice = &in.voice
	}
	return c, nil
}

func (r *storyReports) run(path string, file *os.File, probe videoProbe, stream int, checks storyChecks) (failures []error) {
	var err error
	if checks.audio != nil {
		r.AudioTransitions, err = checkAudioTransitions(path, file, probe, *checks.audio)
		failures = append(failures, err)
	}
	if checks.cuts != nil {
		r.Cuts, err = checkCuts(file, stream, *checks.cuts)
		failures = append(failures, err)
	}
	if checks.voice != nil {
		r.Voice, err = checkVoice(path, *checks.voice)
		failures = append(failures, err)
	}
	return failures
}

func (r *storyReports) write(w io.Writer) error {
	var b strings.Builder
	section := func(name, summary string, problems []string) {
		fmt.Fprintf(&b, "%s %s: %s\n", storyStatus(problems), name, summary)
		for _, problem := range problems {
			fmt.Fprintf(&b, "  - %s\n", problem)
		}
	}
	if a := r.AudioTransitions; a != nil {
		section("audio transitions", a.String(), a.Problems)
	}
	if c := r.Cuts; c != nil {
		section("cuts", c.String(), c.Problems)
	}
	if v := r.Voice; v != nil {
		section("narration", v.String(), v.Problems)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func storyStatus(problems []string) string {
	if len(problems) > 0 {
		return "FAIL"
	}
	return "PASS"
}

// storyFailure keeps the one-line error short; the report lists each problem.
func storyFailure(name string, problems []string) error {
	switch len(problems) {
	case 0:
		return nil
	case 1:
		return fmt.Errorf("%s: %s", name, problems[0])
	}
	return fmt.Errorf("%s: %d problems, first: %s", name, len(problems), problems[0])
}

func joinFailures(failures []error) error {
	var kept []error
	var text []string
	for _, err := range failures {
		if err != nil {
			kept, text = append(kept, err), append(text, err.Error())
		}
	}
	switch len(kept) {
	case 0:
		return nil
	case 1:
		return kept[0]
	}
	return errors.New(strings.Join(text, "; "))
}
