# Make a video with Waypost

Start with the promise to one viewer. If the brief says “a quiet film to unwind
to,” rapid cuts that improve a tutorial could spoil the film. Pick the intended
effect first. Choose the technique and tools after that.

```sh
waypost prepare --apply --episode one-lump
```

In a new repository this creates base policy and a single working page at
`episodes/one-lump.md`. `--video` starts with `episodes/first.md` if there are no
episode notes. Repeating a slug preserves what you wrote. With several episodes,
choose the slug yourself or resume an existing page. Add a short channel note
to the existing agent instructions only once something actually repeats, such
as the audience, recurring subjects, sound palette or rights constraints.

## Still Image vs. Real Motion

Decide this for every shot before choosing a tool. Write the shot as one
sentence. If it has a verb the viewer should see performed, animate or film it.

| Use a still or 2.5D plate only for | Real motion is mandatory for |
| --- | --- |
| A document, map, ledger or receipt the viewer inspects | Game and video openings, trailers and marquee cutscenes |
| A museum or archival photo being studied | Living environments: water, wind, weather, crowds, vehicles |
| Thumbnails and posters | Creatures and combat |
| Reduced-motion plates for accessibility | Character acting |
| Animatics marked WIP | Any shot whose sentence contains a verb the viewer should see performed |
| A declared dramatic hold of 2 seconds or less, or a longer one logged with a written reason | |

**Cost and convenience are never valid reasons to fake motion with a Ken Burns
slideshow.** If real motion is out of reach, cut the shot, shorten it or change
what it shows.

## Choose the motion architecture for the story

Passing a motion check only proves pixels moved — not that the film flows cleanly.
Match the production architecture to the story before rendering:

| Story or shot type | Right motion architecture | Avoid |
| --- | --- | --- |
| **Epic opening, anime/stylized fight, chase, fluid water/storms, unbroken visual flow** | **Continuous multi-shot sequences (`15–20 s` acts)** guided by clean plain-ground character/prop design sheets (design references only, never pinned to a static textured painting) with time-coded camera moves, action anticipation, impact beats, follow-through, and momentum matched across act joins | Chaining 6–8 separate `5 s` single-still I2V clips from dense textured paintings (creates jagged stop-start cuts, boiling water grain, and recycled static framings) |
| **Exact frame-locked handoff into/out of real footage or a 3D engine frame** | **Short frame-locked beat (`5–8 s`)** from a clean, low-noise frame designed specifically for movement | Overusing frame-locked clips to build a whole story sequence, or feeding noisy paper texture into fluid water/sky shots |
| **Live game reveals, interactive scenes, countable clues, customized avatars** | **Live 3D engine (`Sequencer` / Blender)** | Pre-rendering state that conflicts with live gameplay or player appearance |
| **Explainers, typography, diagrams, UI walkthroughs, exact loops** | **Code motion (HyperFrames / Remotion / Manim) or real `2×` screen capture** | Synthetic video that garbles text or drifts layout |
| **Documentary proof, nature truth, archival art study** | **Real cleared video or honest museum/archival stills (logged holds)** | Synthetic faces/places presented as truth, or Ken Burns slideshows on living environments |

For action and stylized water, review decoded frames (not just thumbnails) for
temporal grain boil, jagged water shimmer, rubbery weapons, repeated static
compositions, and broken momentum across cuts before scaling up to final resolution.

## Opening sequence and shot-to-shot flow

Good shots can still make a broken opening. Before rendering, write one line per
shot: where it is, what time and weather it is, and what in this shot causes the
next one. If the only link is "and then", reorder the shots or cut one.

- **Say where we are.** Tie each opening shot to the place the story starts in.
  A beautiful view of somewhere else is a second opening.
- **Bridge every cut.** Carry at least one thing across it: light, weather,
  camera direction, a moving object, a sound or a question the next shot answers.
- **Turn the light once.** Day may fall into night when the story takes us there.
  Sunrise, storm at midnight, then bright noon needs a reason the viewer can see,
  such as a door, a dawn or a title card. Without one, remove the round trip.
- **Judge it moving.** A contact sheet shows the light. Only the assembled cut
  shows whether one shot leads to the next.

## Music openings and transitions

- **Let the music breathe in.** Start from quiet with a fade, a solo pickup or a
  room tone. Full volume in the first 0.15 seconds sounds like a fault.
- **Ramp every change.** Ducks, crossfades and exits take 0.4 seconds or longer.
  An editor or script that switches gain from 0.72 to 0.12 in one frame makes a
  hole, even when both numbers are right.
- **Keep a tail.** When the score rests, leave a reverb tail or room tone. Use
  digital silence only as a planned dramatic hit, and write down why.
- **Hold the mood.** Join cues by key, pulse or a shared sound. When the mood must
  turn, turn it on a picture event.

## Narration pace, pitch and breath

- **Pace.** Cinematic storytelling sits around 115 to 145 words per minute. If a
  line does not fit, cut words or lengthen the shot. Do not speed up the voice.
- **Breath.** Leave 0.45 to 0.60 seconds between thoughts, and more after a line
  that should land. Time the gaps from the recordings, not from the subtitles.
- **One narrator.** Keep the same warm register across takes. Listen to the first
  line straight after the last: a take recorded alone often comes back higher.

## Choose how the cut should work

| Viewer intent | Try first | Evidence worth collecting |
| --- | --- | --- |
| Settle into an atmosphere | Let one sound lead a change in light, texture or scale. Try a long hold. | Watch the transition at normal speed. Did the mood survive the cut and the loop? |
| Learn or build | Demonstrate the result, then isolate the difficult move and leave time to follow. | A new viewer can repeat the move without your help. |
| Understand a claim | Separate observation from interpretation. Pair each claim with evidence and its limits. | A reviewer can trace it to the original source and explain the uncertainty. |
| Enjoy a visual story | Stage a choice, delay its consequence, then pay off a detail from the opening. | A viewer can tell what changed without an explanatory caption. |
| Decide or act | Show the problem, a credible demonstration and one next step. | A viewer can explain both the value and the tradeoff. |

## One working page, one editor timeline

1. **Write for the ear and the frame.** Draft the spoken words or sound cues beside the image. Read aloud or record scratch audio. Time a paper edit. Check the opening against the title and thumbnail. For an interview, start from accurate selects and timecodes.
2. **Prove the hardest few seconds.** Use a rough animatic, a test shoot or a small render. For stop motion, lock exposure, framing, focus and lighting. Photograph the setup for continuity. Test holds and repeated frames at delivery speed before estimating the number of poses. For a screencast, test legibility on a phone. For motion graphics, render the hardest transition with real text. For 3D, measure render time and check motion and lighting across adjacent frames.
3. **Edit the sequence before polishing shots.** Assemble the whole cut. Mark the paper edit as superseded and link the current timeline. Watch uninterrupted, then listen without picture. Note where curiosity drops or meaning changes. Try the smallest revision and compare it with the previous cut. Finish color, mix and captions once the timing holds.
4. **Keep the project recoverable.** Track scripts, source links, licenses, decisions and small reproducible inputs in Git. Back up original media and editor projects with stable references. Keep proxies, caches and exports out of Git unless the project already manages them there. Split off a handoff sheet only when a collaborator needs one.
5. **Review the delivery.** Watch the actual export on the intended display and phone speakers. Review captions, descriptions of essential visuals, flashes, credits, consent, music rights and current platform disclosure rules. Check that the opening delivers what the packaging promises. Publishing remains a separate decision.

Use the project's existing editor or renderer. Detected Remotion or
HyperFrames tooling earns render advice. Only a video request creates a page. A React composition can
live beside a web app. Waypost uses the nearest package to decide whether
a new file needs UI setup. A player or web interface still needs UI checks.
An existing repository-wide UI check can still scan the composition.
Use workspace contracts when the player and film need different rules.
A movie asset alone triggers neither setup nor a script.

Keep originals backed up outside Git. The guard skips common camera, audio
and video files with a binary header. Text with those extensions still gets
scanned within the size limit. Committed media larger than 8 MiB is excluded
by extension alone. `.ts` and `.mts` remain source extensions. Keep camera
clips with those names outside the source tree or exclude their specific
directory with `guard_policy.ignore_paths`.

```sh
waypost video check cut.mp4 --size 1920x1080 --fps 24 --require-audio
```

By default this optional local check reads metadata only and says
`motion NOT checked`. It needs ffprobe with the fd protocol and accepts MOV/MP4,
Matroska/WebM or AVI. Supply only requirements you know. Frame rate is an exact
average (use `30000/1001` when appropriate). Optional `--duration` compares
exact seconds, using container duration if stream duration is missing. Audio
presence says nothing about intelligibility or silence. Repository verification
cannot approve a script, a film or its rights.

A slideshow of stills has perfectly good metadata. When a cut should move, check
the picture as well. This also needs ffmpeg with the fd protocol:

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
`--allow-hold START-END:REASON` for each intentional still. The reason is
required and appears in the JSON report.

The check samples two frames a second, works out what one camera move explains
and counts only what moves on its own. It catches frozen frames and Ken Burns
pans, zooms and rotations over a still. Black and plain frames are reported as
`unknown`, never as motion or as a freeze. A clip that is mostly unknown fails.

A pass is not proof of animation. Layered 2.5D parallax can pass, as can grain,
flicker or particles over a still. Keep a source log for each shot and watch
the cut. The check can also call a quiet live shot still when only
something small or faint moves. Watch it, then declare the hold with that reason.

### Check the sound, the cuts and the narration

Three more checks look at the assembled film. Each is off until you ask for it,
and one run reports every failure.

```sh
waypost video check prologue.mp4 \
  --check-audio-transitions --audio-file score-stem.ogg \
  --allow-silence-hit "15.6-18.5:the lamps go out" \
  --check-cuts --allow-cut-jump "33.0:the storm ends and it is morning" \
  --voice-manifest cinema-manifest.json
```

| Check | Fails on | Adjust or declare |
| --- | --- | --- |
| `--check-audio-transitions` | a level change over 14 dB between neighbouring 0.25 s windows that is a step, not a ramp; a fall into digital silence (under -70 dBFS) that later returns, however quiet or slow; an opening 0.15 s above -14 dBFS with no fade in | `--audio-file PATH`, `--allow-silence-hit START-END:REASON` |
| `--check-cuts` | more than one flip between bright and dark | `--max-polarity-flips N`, `--allow-cut-jump SECONDS:REASON` |
| `--voice-manifest PATH` | a line over 155 words per minute, a pause under 0.40 s, a line more than 28 Hz from that speaker's median pitch | `--max-wpm`, `--min-gap-sec`, `--max-pitch-jump-hz` |

The limits are where a line is clearly broken. Aim for the ranges above.
Declarations repeat, need a reason and appear in the report. Each
`--allow-cut-jump` explains one flip, the nearest within 0.75 s. `--json` (or
`--format json`) adds `audio_transitions`, `cuts` and `voice`, each with a
`status` and a list of `problems`.

**Point the sound check at the music stem.** In a full mix, a narrator starting
to speak over a quiet bed is also a sudden rise, and wind or rain can hide a hole
in the score. Without `--audio-file` the check uses the film's own sound. A
struck note after a rest can trip it too. Listen, then declare it.

**The cut check only knows brightness.** It samples two frames a second, so a cut
time is within half a second and a very fast edit can be missed. Slow changes
count as flips too. Mid tones, fades through black and flashes shorter than a
second do not. It cannot see a jump in place, weather or meaning between two
shots of equal brightness.

**The voice manifest** is a JSON list of
`{"file", "text", "startSec", "speaker"}`, or a manifest with `clips` or `videos`
whose entry for this film has `storyLines` and `voiceCues` (directly or under
`audio`). A cue takes a missing text or speaker from the line nearest its start. Recordings are looked for beside the
manifest and the film and in their `Audio` folders. A path with a folder can also
start at any parent up to the repository root. Absolute paths, `..` and symlinks are
refused.
`speaker` defaults to `narrator`. Length comes from the decoded sound. Lines under
four words get no pace limit, and a line with too little voice to measure is
counted as `pitch_not_measured`.

## Catch it in review, fix it, check again

A reviewer who sees only stills and separate stems will miss all of this.

1. Run the checks on the assembled cut and keep the report with the review.
2. Watch the cut at normal speed with sound. Watch every join, then listen once
   without picture for music transitions, rushed lines and changes of voice.
3. Write each break as a time, what happens and what should happen.
4. Block delivery until each break is fixed or declared with a reason someone
   else accepts. A declaration explains a choice. It is not a way to pass.
5. Fix the source (the gain curve, the take or the shot order), export again and
   repeat from step 1. Checking the old export proves nothing.

A pass means none of these faults was measured. It does not mean the film is good.

After release, compare observed dips and rewatches with the cut. A replay may
reflect delight or confusion. Test one explanation in the next episode before
making a channel-wide rule.

See [a 52-second paper edit](../examples/one-lump.md), [Kurzgesagt's production process](https://kurzgesagt.org/youtube/),
[Aardman's approach to dialogue and animation](https://www.vfxvoice.com/aardman-goes-back-to-stop-motion-basics-with-early-man/),
[W3C media planning](https://www.w3.org/WAI/media/av/planning/) and
[YouTube's retention guide](https://support.google.com/youtube/answer/9314415?hl=en).
