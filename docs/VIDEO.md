# Make a video with Waypost

Start with the promise to one viewer. If the brief says “a quiet film to unwind
to,” rapid cuts that improve a tutorial could spoil the film. Pick the intended
effect first. Choose the technique and tools after that.

```sh
waypost prepare --apply --episode one-lump
```

In a new repository this creates base policy, a working page at
`episodes/one-lump.md` and `design/voice.md`, which holds how the narrator or
channel speaks. `--video` starts with `episodes/first.md` if there are no
episode notes. Repeating a slug preserves what you wrote. With several episodes,
choose the slug yourself or resume an existing page. Add a short channel note
to the existing agent instructions only once something actually repeats, such
as the audience, recurring subjects, sound palette or rights constraints.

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

This optional local metadata check needs ffprobe with the fd protocol and
accepts MOV/MP4, Matroska/WebM or AVI. Supply only requirements you know.
Frame rate is an exact average (use `30000/1001` when appropriate). Optional
`--duration` compares exact seconds, using container duration if stream duration
is missing. Audio presence says nothing about intelligibility or silence.
Repository verification cannot approve a script, a film or its rights.

After release, compare observed dips and rewatches with the cut. A replay may
reflect delight or confusion. Test one explanation in the next episode before
making a channel-wide rule.

See [a 52-second paper edit](../examples/one-lump.md), [Kurzgesagt's production process](https://kurzgesagt.org/youtube/),
[Aardman's approach to dialogue and animation](https://www.vfxvoice.com/aardman-goes-back-to-stop-motion-basics-with-early-man/),
[W3C media planning](https://www.w3.org/WAI/media/av/planning/) and
[YouTube's retention guide](https://support.google.com/youtube/answer/9314415?hl=en).
