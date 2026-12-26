# Make a video with Waypost

Start with the promise to one viewer. Pick the effect first, then the technique.
Rapid cuts that help a tutorial would spoil a quiet film.

```sh
waypost prepare --apply --episode one-lump
```

In a new repository this creates base policy and one working page at
`episodes/one-lump.md`. `--video` starts with `episodes/first.md` when there are
no episode notes. Repeating a slug keeps what you wrote. A movie file alone
triggers neither setup nor a script. A player or web interface still needs UI
checks, and a repository-wide UI check can also scan a composition that lives
beside an app. A video renderer that Waypost finds in the project earns render advice.

## Who owns what

- **Waypost** measures the finished file. It names no tool or supplier, and it
  cannot approve a script, a film or its rights.
- **User-level or team skills** hold tools, prices and prompting, because those change.
- **The project** holds its story, its look, its source log and its pipeline checks.

## Decide still or motion for every shot

Write the shot as one sentence. If it has a verb the viewer should see performed,
animate or film it.

| A still or layered plate is enough for | Real motion is needed for |
| --- | --- |
| A document, map or photo being studied | Openings, trailers and marquee scenes |
| Thumbnails, posters and reduced-motion versions | Water, wind, weather, crowds and vehicles |
| A rough cut marked WIP | Creatures, combat and acting |
| A dramatic hold up to 2 seconds, or a longer one with a written reason | Any shot whose sentence has a visible verb |

Cost is not a reason to pan over a still where the story needs movement. Cut the
shot, shorten it or show something else.

Match the method to the shot. Fluid action works best as one continuous sequence.
A join with real footage needs a matching first or last frame. Live state belongs
in the running engine. Text, diagrams and exact loops belong in code or a real
screen capture. Claims about the world need real, cleared footage.

## Make the shots lead to each other

Before rendering, write one line per shot: where it is, what time and weather it
is, and what in it causes the next one. If the only link is "and then", reorder
the shots or cut one.

- Carry one thing across every cut: light, weather, camera direction, a moving
  object, a sound or a question.
- Turn day into night once. A round trip needs a reason the viewer can see.
- Let music start from quiet. Ramp every duck, crossfade and exit over 0.4 seconds
  or longer, and leave a tail of reverb or room tone.
- Speak at 115 to 145 words per minute with 0.45 to 0.60 seconds between thoughts.
  If a line does not fit, cut words. Do not speed up the voice.
- Keep one narrator in one register. Listen to the first line straight after the
  last.

## Work on one page and one timeline

1. **Write for the ear and the frame.** Put the words or sound beside the image,
   read them aloud and time a paper edit.
2. **Prove the hardest few seconds** with a rough animatic, a test shoot or a small
   render at delivery speed.
3. **Assemble the whole cut** before polishing any shot. Watch it, then listen
   without the picture. Finish colour, mix and captions once the timing holds.
4. **Keep it recoverable.** Track scripts, source links, licences and small inputs
   in Git. Back up originals and editor projects elsewhere.
5. **Review the delivery** on the intended screen and on phone speakers: captions,
   descriptions, flashes, credits, consent, music rights and disclosure rules.
   Publishing is a separate decision.

## Check the file

```sh
waypost video check cut.mp4 --size 1920x1080 --fps 24 --require-audio
```

By default this reads metadata only and says `motion NOT checked`. It needs
ffprobe with the fd protocol and accepts MOV/MP4, Matroska/WebM or AVI. State only
the requirements you know:

- `--size WIDTHxHEIGHT`
- `--fps` compares the exact average, such as `30000/1001`.
- `--duration` compares exact seconds, and uses the length of the container when
  the stream has none.
- `--require-audio` proves that a track exists, not that it can be heard.
- `--json`, or `--format json`, prints the full report.

### Motion

A slideshow has perfectly good metadata. These checks also need ffmpeg with the fd
protocol:

```sh
waypost video check trailer.mp4 --require-motion
waypost video check history.mp4 --motion-mode documentary \
  --allow-hold "12.0-16.5:archival newspaper study"
```

| Option | Independent motion | Longest undeclared still |
| --- | --- | --- |
| `--require-motion` or `--motion-mode animated` | at least 85% | 3 s |
| `--motion-mode documentary` | at least 70% | 6 s |
| `--motion-mode any` (default) or `still-ok` | not checked | not checked |

`--min-animated-ratio` and `--max-still-sec` override those limits. Repeat
`--allow-hold START-END:REASON` for each intentional still.

The check samples two frames a second, works out what one camera move explains
and counts only what moves on its own. It catches frozen frames and pans, zooms or
rotations over a still. Black and plain frames are `unknown`, and a clip that is
mostly unknown fails. A pass is not proof of animation: layered parallax, grain,
flicker or particles over a still can pass. A quiet live shot can fail. Watch it,
then declare the hold with that reason.

### Sound, cuts and narration

Each check is off until you ask for it, and one run reports every failure.

```sh
waypost video check prologue.mp4 \
  --check-audio-transitions --audio-file score-stem.ogg \
  --allow-silence-hit "15.6-18.5:the lamps go out" \
  --check-cuts --allow-cut-jump "33.0:the storm ends and it is morning" \
  --voice-manifest cinema-manifest.json
```

| Check | Fails on | Adjust or declare |
| --- | --- | --- |
| `--check-audio-transitions` | a step of more than 14 dB between neighbouring 0.25 s windows; a fall under -70 dBFS that later returns, however quiet or slow; an opening 0.15 s above -14 dBFS with no fade in | `--audio-file PATH`, `--allow-silence-hit START-END:REASON` |
| `--check-cuts` | more than one flip between bright and dark | `--max-polarity-flips N`, `--allow-cut-jump SECONDS:REASON` |
| `--voice-manifest PATH` | a line over 155 words per minute, a pause under 0.40 s, a line more than 28 Hz from that speaker's median pitch | `--max-wpm`, `--min-gap-sec`, `--max-pitch-jump-hz` |

These limits mark what is clearly broken. Aim for the ranges above. Declarations
repeat, need a reason and appear in the report. Each `--allow-cut-jump` explains
one flip, the nearest within 0.75 s. The JSON report adds `audio_transitions`,
`cuts` and `voice`, each with a `status` and a list of `problems`.

- **Point the sound check at the music stem.** In a full mix a voice that starts
  over a quiet bed is a sudden rise, and rain can hide a hole in the score. Without
  `--audio-file` the check uses the film's own sound. A struck note after a rest can
  trip it too. Listen, then declare it.
- **The cut check fails on brightness only**, which it samples twice a second, so the
  time of a flip is within half a second. Declare the time in the report. Slow changes
  count as flips. Mid tones and fades through black do not. A flash counts only if two
  samples in a row catch it: one shorter than about half a second does not, and a longer
  one can. It cannot see a jump in place, weather or meaning.
- **It also lists `hard_cuts_seconds` and `likely_dissolves_seconds`** for you to
  watch. A shot under a quarter of a second, or a cut hidden by a flash or a whip pan,
  is missed. Lightning that stays lit can read as a cut, and a fade through a dark
  picture as a dissolve. Whether a dissolve is good is for you to see.
- **The voice manifest** is a JSON list of `{"file", "text", "startSec", "speaker"}`,
  or a manifest with `clips` or `videos` whose entry for this film has `storyLines`
  and `voiceCues`, directly or under `audio`. A cue takes a missing text or speaker
  from the line nearest its start. `speaker` defaults to `narrator`.
- **Recordings** are looked for beside the manifest and the film and in their
  `Audio` folders. A path with a folder can also start at any parent up to the
  repository root. Absolute paths, `..` and symlinks are refused. Length comes from
  the decoded sound. Lines under four words get no pace limit, and a line with too
  little voice counts as `pitch_not_measured`.

### See it in one picture

```sh
waypost video check prologue.mp4 --contact-sheet sheet.jpg
waypost video check prologue.mp4 --contact-sheet fight.png --sheet-fps 4 --sheet-range 19-25
```

The sheet shows one frame a second, six in a row, each the one on screen at the time
in seconds above it, to the millisecond above 100 fps. `--sheet-fps` takes 0.0001 to 1000. A sheet holds 96 frames, so a
longer stretch is spaced out and the report says so. The path must end in `.jpg`,
`.jpeg` or `.png`, in a folder that exists. A file already there is replaced. A link is
refused, and so is a folder reached through one, except a system link such as `/tmp`.
A sheet shows order, framing and continuity,
not timing or sound, so still play the film.

## Catch it, fix it, check again

1. Run the checks on the assembled cut and keep the report with the review.
2. Watch every join at normal speed with sound. Listen once without the picture.
3. Write each break as a time, what happens and what should happen.
4. Sort it as `BLOCKER`, `INCOMPLETE` or `DIRECTION_OR_TASTE`
   ([what they mean](GOVERNANCE.md#sort-what-a-review-finds)). Fix each blocker, or
   declare it with a reason someone else accepts.
5. Fix the source (the gain curve, the take or the shot order), export again and
   start over. Checking the old export proves nothing.

A pass means none of these faults was measured. It does not mean the film is good.

## Keep media out of the way

The guard skips common camera, audio and video files with a binary header. Text
with those extensions is still scanned within the size limit. Committed media above
8 MiB is excluded by extension alone. `.ts` and `.mts` stay source extensions, so
keep camera clips with those names outside the source tree or list their folder in
`guard_policy.ignore_paths`.

See [a 52-second paper edit](../examples/one-lump.md) and
[W3C media planning](https://www.w3.org/WAI/media/av/planning/).
