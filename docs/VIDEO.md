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

The JSON `frame_counts` object includes only the counts available for this run.
Waypost excludes streams with `nb_frames` of 0 or 1 as empty or still.
For the selected video stream, `reported` gives its positive integer
`nb_frames`, when available. A difference between this metadata and the
decoded count alone does not fail the check. Waypost never estimates a
count from frame rate and duration.

When Waypost scans the presentation clock, `timestamps` counts the times it
read. For seams, cadence or a seam strip, `decoded` counts complete source
frames. If ffmpeg never starts, Waypost omits `decoded`. If it starts but
returns no complete frames, `decoded` is 0. A mismatch between `timestamps`
and `decoded` fails the check and the report keeps both counts.

### Choose a profile

```sh
waypost video check scene.mp4 --profile painted-cinema --seam-strip joins.jpg
waypost video check capture.mp4 --profile gameplay --max-dup-frames 5
```

Every profile checks seams and measures audio levels when the film has sound
or you supply `--audio-file`. The table lists the additional checks.

| Profile | Motion | Bright/dark flips allowed | Cadence | Audio transitions |
| --- | --- | --- | --- | --- |
| `painted-cinema` | animated | 1 | yes | off |
| `gameplay` | animated | off | yes | off |
| `motion-gfx` | readable-hold | off | off | off |
| `documentary` | documentary | off | off | yes |
| `hybrid` | mixed-edit | 2 | yes | yes |

Explicit options win in any order. For example, `--motion-mode any` turns off
motion and `--check-cadence=false` turns off cadence. A profile skips audio
checks on silent video. An explicit sound check requires a track.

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
| `--motion-mode readable-hold` | at least 65% | 5 s |
| `--motion-mode mixed-edit` | at least 75% | 4 s |
| `--motion-mode any` (default) or `still-ok` | not checked | not checked |

`--min-animated-ratio` and `--max-still-sec` override those limits. Repeat
`--allow-hold START-END:REASON` for each intentional still.

The check samples two frames a second, works out what one camera move explains
and counts only what moves on its own. It catches frozen frames and pans, zooms or
rotations over a still. Black and plain frames are `unknown`, and a clip that is
mostly unknown fails. A pass is not proof of animation: layered parallax, grain,
flicker or particles over a still can pass. A quiet live shot can fail. Watch it,
then declare the hold with that reason.

### Check individual frames

```sh
waypost video check edit.mp4 --check-seams --check-cadence --seam-strip joins.png
waypost video check edit.mp4 --edit-at 2.5 --edit-at 7.125 --seam-strip splices.png
```

These checks use source frames and their presentation times. The scan accepts
up to four hours and 1,728,000 frames. In JSON, `seams` and `cadence` list
faults with the first affected time and the number of frames.

- `--check-seams` flags two hard cuts less than 0.15 s apart, one to three
  near-white or near-black frames at least 40 luma levels away from both
  neighbours, and letterbox or pillarbox bars appearing or disappearing at a cut.
  Both bars must cover at least 6% of the picture dimension each and average
  at most 14 on a 0–255 scale. Use `--allow-cut-jump SECONDS:REASON` for a
  deliberate sliver or flash. Each declaration covers one within 0.75 s.
- `--check-cadence` flags solid black or white frames outside the first and
  last 0.5 s, duplicate runs surrounded by motion, and at least 0.5 s of
  alternating brightness, contrast or texture. The first repeated picture
  counts toward the run. The threshold is 4 frames below 29.97 fps and 3
  otherwise. Set `--max-dup-frames N` to the first run length that fails
  (minimum 2). A repeat changes the average channel by less than 0.5.
- `--allow-hold START-END:REASON` covers a flash, dead frame or stutter within
  the declared span. Check deliberate strobes and rapid cuts in playback.
  These measurements cannot certify flash safety.
- `--edit-at SECONDS` marks a splice to inspect with `--check-seams` or
  `--seam-strip`. Use it when two shots look alike enough that the detector
  might miss the join. It leaves cut detection, shot boundaries and fault
  thresholds unchanged. A missed cut is informational. A fault still fails
  `--check-seams`.
- `--seam-strip PATH` works independently or alongside the checks. Each row
  shows 0.125 s before, at and 0.125 s after a declared edit, hard cut or
  fault, clamped to the film. Labels show seconds to three decimal places.
  Declared edits get rows first and share a row with matching cuts. A fault
  shares that row only if it falls on the same source frame as the edit.
  The earliest remaining detections fill the strip up to 32 rows. Rows appear
  in time order and the report notes any omissions. With no events it says
  `seams=0, no seam strip written` and leaves the path untouched. The same
  file types and path rules apply as for a contact sheet.

You can give up to 32 distinct `--edit-at` times, measured from the first
picture. Waypost picks the first frame at or after each time, allowing up
to 0.5 ms for timestamps rounded to milliseconds. This allowance stays
below half the gap to the nearest adjacent frame. The chosen frame must
have a predecessor. Times beyond the last frame's allowance fail.
Requests that land on the same frame
share one entry in `declared_edits`, with the earliest `requested_seconds`,
the zero-based `index` and the frame's `time_seconds`. If the detector found
a hard cut within 1/24 s of that frame, `detected_cut_seconds` gives the
nearest one.

### Measure the mix

```sh
waypost video check edit.mp4 --check-audio-levels --audio-file mix.wav --allow-audio-tail-sec 1
```

`--check-audio-levels` uses ffmpeg's EBU R128 true peak scan. The
`audio_levels` report gives integrated loudness in LUFS, true peak in dBTP
and audio duration minus picture duration. The peak limit defaults to
`--max-true-peak-dbtp -1`. Silence reads at the measurement floor.
`--max-av-drift-sec` allows 0.25 s in either direction. The example allows
sound to end up to 1.25 s late or 0.25 s early. Duration agreement cannot
detect an offset inside a track. Check lip sync in playback.

### Sound, cuts and narration

Ask for individual checks or use a profile. One run reports every failure.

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

In JSON, `contact_sheet.requested_frames` counts the planned tiles after
clipping the range and applying the 96-tile limit. `contact_sheet.frames`
counts the tiles written. Waypost records `frame_counts.sheet_expected` once
it knows the requested count, even for a source range past the last frame.
It records `frame_counts.sheet_decoded` only if ffmpeg starts, counting
complete tiles even if decoding fails or returns zero tiles. If the timestamp
scan for `--sheet-frames` fails, Waypost omits both sheet counts.

If a sampled sheet falls one tile short, Waypost writes it and reports the
shortfall and last tile time. Two or more missing tiles fail the check and
leave the file untouched when the video stream supplied the duration. If
only the container supplied a duration, sound can outlast the picture, so
Waypost writes the available tiles and notes the gap. An empty decode
always fails.

A sampled sheet can miss the hit in a fight, the pose between two keys or the first
frame after a cut. Ask for that stretch by frame number.

```sh
waypost video check fight.mp4 --contact-sheet hit.png --sheet-frames 118-125
```

`--sheet-frames FIRST-LAST` shows every decoded frame in that range once, so nothing is
sampled, repeated or left out. Frames count from 0 in the order they are shown, and both
ends are included. Use `0-0` for the first frame alone. Each tile reads `INDEX: SECONDS`, as in
`118: 3.937`. The seconds are the frame's own timestamp, counted from the first frame, so
they stay right when the frame rate varies.

- In JSON, `contact_sheet.source_frames` lists each `index` and `time_seconds` in sheet
  order, to the microsecond. `start_seconds` and `end_seconds` are the times of the first
  and last frame shown. There is no `fps`, because nothing was sampled.
- It needs `--contact-sheet` and refuses `--sheet-fps` and `--sheet-range`.
- `requested_frames` counts every frame from `FIRST` through `LAST`. Even one
  missing frame fails the check and leaves the file untouched.
- A range that is reversed, longer than 96 frames or past the last frame fails and leaves
  the picture file as it was. For a range past the end, the error names the last
  frame. Split a longer stretch into several sheets.
- To find a number, multiply the time by the frame rate if the rate is constant. Then
  check the times on the tiles. With a varying rate, start wide and narrow down.
- Waypost reads every timestamp first, so a long film takes a while. The limits are the
  same as for [individual frames](#check-individual-frames). A file whose frames carry no
  timestamps, such as some AVI files with B-frames, is refused.
- Frame numbers belong to this export. A different frame rate changes them.
- Tiles use the first picture’s shape. If a recording switches between landscape and
  portrait, split it at the switch before judging proportions.

## Compare with a reference

A storyboard frame, a rough 3D layout or an approved take only helps if someone
checks the result against it. Put both in one picture:

```sh
waypost video compare board.png shot.mp4 --frame first --out opening.png
waypost video compare animatic.mp4 shot.mp4 --out shot-check.jpg
waypost video compare take-1.mp4 take-2.mp4 --at 0.5 --at 3.25 --out takes.png
waypost video compare plate.png edited.webp --out edit.png
```

Each row shows `REF`, `CAND` and `EDGE`. In the overlay an edge that only the
reference has is cyan, and one that only the candidate has is magenta. Where they
agree the line is close to white. Look for:

- **Double lines everywhere, wider toward the border:** a zoom or a lens change.
- **Double lines with the same gap everywhere:** the frame shifted.
- **Double lines on one thing:** it moved, grew or turned.
- **One colour alone:** something was added or is missing.

Each picture's edges are measured against its own strongest ones, so a pale layout
still shows beside finished art. Texture, grain and lighting make edges too. A busy
overlay is not proof of a mistake.

**It reports `compared`, never a pass**, and says `alignment NOT judged`. A small zoom
can matter more than a full repaint, and no number tells a deliberate change from
a mistake. Look at the sheet and decide.

### Choose the frames

| Reference and candidate | Rows | Options |
| --- | --- | --- |
| still and still | 1 | |
| still and video | 1 | `--frame first`, `last` or `INDEX` (required) |
| video and video | up to 8, spread over the time both cover | `--at SECONDS`, up to 32; `--max-duration-diff-sec N` |

- Stills are PNG, JPEG or WebP. An animated picture is refused. Videos are the same
  kinds that `video check` reads. Pass the still as the reference.
- `--frame first` and `--frame last` check the ends of a shot that has to join
  another. Frames count from 0 in display order, and `last` is the last one that
  decodes, even if the sound runs longer.
- Two videos are paired by time, not by frame number. Each side shows the frame that
  is on screen at that moment by its own timestamps, so the two may have different
  or varying frame rates. At the end of the shared time, each side shows its last
  frame before that point. Times count from the first frame.
- A time or frame past the end fails, and so does a video whose frames carry no usable
  timestamps or change shape part way. Inputs are bounded to 64 megapixels and 4 hours
  (including the final frame's duration). After any input, comparison or `--out` failure,
  `--out` is left as it was.
- If one video is longer, the report gives the rest as `uncompared_tail_seconds`. Use
  `--max-duration-diff-sec` to fail on it.

### When the shapes differ

Pictures are turned upright, transparent areas get a dark ground and non-square
pixels are shown at their real width. If the display aspects then differ by more than
2%, the command fails, because an overlay of two shapes would need a stretch that
moves every edge. For a deliberate change, add `--allow-aspect-change`. The sheet then
has two columns, each picture padded in an equal box and never stretched, with no
overlay. Within 2%, the candidate is scaled to the reference shape and a note says so
when that can move an edge.

### Read the report

`--json` gives `status`, `alignment`, `mode`, `output`, `overlay`, `aspect_changed`,
`tile_width`, `tile_height` and any `uncompared_tail_seconds`, `note` or `error`.
`reference` and `candidate` give the `path`, `kind`, upright `width` and `height` in
square pixels, `display_aspect`, `duration_seconds` and `frame_count`. `pairs` gives
`ref_index`, `ref_time_seconds`, `cand_index` and `cand_time_seconds` for each row, plus
`target_seconds` for two videos. A still counts as frame 0 at 0 seconds. `output` is
present only when the sheet was written.

Those fields, the inputs, the frame options and the exit codes are stable: 0 means the
sheet was written and reported; any input, comparison or `--out` failure exits non-zero
without touching `--out`. Matching `video check`, CLI usage and flag errors write plain
text, while input, comparison and `--out` failures under `--json` emit structured JSON
(`status: "FAIL"`, `alignment: "NOT judged"`). The colours, edge method and layout
may improve, so do not compare sheets byte for byte. `--out` follows the path rules of a
contact sheet and can replace neither input.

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
