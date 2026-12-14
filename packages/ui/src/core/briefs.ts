/**
 * Templates for the optional design briefs. They ask questions and never answer them: no palette, layout,
 * component library or house style belongs here. waypost-ui never reads the files back.
 */
export const SHAPE_PATH = "design/shape.md";
export const STORY_PATH = "design/story.md";

export const SHAPE_MD = `# Shape

> Living UX brief for humans and agents; waypost-ui never reads it for rules. Replace every \`…\` before writing
> product code, mark guesses \`(assumed)\`, and delete lines that don't apply.

## Users & Jobs
- Primary user, situation and device: …
- Job: when …, they want to …, so they can …
- It should feel: …

## Success
- The user can … (observable), measured by …
- Out of scope: …

## Navigation & Flows
- Entry points, and how people move between areas: …
- Critical flow: start … → … → done …; back, cancel or interrupted: …

## States
- First run / empty: … | Loading: … | Success / undo: …
- Error and recovery: … | Offline, partial or no permission: …

## Scale & Fixtures
- Typical vs worst case (row counts, longest text, locales, media): …
- Fixture with that worst case: … (try it: \`waypost-ui proto new <name> --fixture <data.json>\`)

## Hard Screen
- The screen most likely to fail, and why: … (explore it first, in \`design/explore/\`)

## References (Borrow / Avoid)
<!-- 3-5 real links, one line each. Never copy a whole look. -->
- [Product](https://…): borrow … / avoid …

## Riskiest Spike
<!-- The riskiest UI/stack assumption, settled before wiring product code. -->
- Assumption … → proved / rejected by …

## System
- Shells, tokens and art slots live in \`ui/contract.v1.yaml\`. Decisions it can't express: …

## Verification
- [ ] Critical flow completed with the worst-case fixture, by keyboard and by touch, at: … (viewports)
- [ ] Every state above seen on screen, not just coded
- [ ] \`waypost-ui static\` and \`waypost-ui probe --url … --sheet …\` pass; contact sheet reviewed by …
`;

export const STORY_MD = `# Story

> Companion to \`design/shape.md\` for narrative, brand or game work; waypost-ui never reads it for rules.
> Replace every \`…\`. "None" is a valid answer; a blank is not.

## Premise
- Audience arrives thinking or feeling …, and leaves thinking, feeling or able to …
- The one idea they should be able to retell: …

## Beats
<!-- Rename, reorder, add or cut rows. Every beat must change what the audience knows, feels or can do. -->
| Beat | What changes for the audience | What they see | What they do |
| --- | --- | --- | --- |
| Opening | … | … | … |
| Turn | … | … | … |
| Payoff | … | … | … |

## Pacing
- Total length, where it lingers and where it moves fast: …
- Skip, pause, replay, and where a returning visitor lands: …

## Interaction
- What drives progress (scroll, tap, keys, time), and how people learn that: …
- Core loop, if any: action … → feedback … → consequence …; failure and retry: …
- Equivalent path for keyboard, touch and assistive tech: …

## Motion & Reduced Motion
- What each key motion explains (cause, continuity, emphasis): …
- With \`prefers-reduced-motion\`, each beat still lands through: …

## Audio & Alternatives
- Role of sound, what starts it, and how to mute it: …
- Captions, transcript or visual cue carrying the same meaning: …

## Verification
- [ ] Someone new retells the one idea after a single pass
- [ ] Every beat lands muted, with reduced motion, and by keyboard alone
- [ ] Full motion and pacing reviewed live on the slowest target device: … (\`probe\` and \`proto shoot\` capture reduced motion only)
- [ ] Nothing flashes more than three times per second
`;
