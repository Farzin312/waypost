package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/Farzin312/waypost/internal/repowrite"
)

const preparationPointer = "- In this project only, infer flags from the brief and run `waypost prepare --apply` before a new build, major phase, first UI, tooling change or requested episode. Repeat when the first manifest or test scripts arrive. Use `--ui on` for a planned interface, `--story` for narrative, `--episode slug` for video and `--ci` for new GitHub CI. Run `waypost doctor` before implementation. Skip setup for routine fixes and discussion-only requests."

// Refresh this exact generated line only inside the managed block.
const previousPreparationPointer = "- In this project only, choose flags from the brief and run `waypost prepare --apply` once before a new build, major phase, first UI or tooling change. Use `--ui on` for a planned interface, `--story` for narrative, `--episode slug` for video and `--ci` for new GitHub CI. Review tools, skills and checks with `waypost doctor`. Skip setup for routine fixes, questions and planning."

const previousContextPointer = "- Run `waypost context --changed` to orient and resume work."
const contextPointer = "- Resume with `waypost context --changed`. Before edits, run `waypost skills route --brief PATH...` for relevant skills and past failures. When uncertain, consult current primary sources using public terms, then test the claim locally."

const skillsPointer = "- After a confirmed review finding, look for the pattern in `waypost outcomes`. Fix the cause and test it. For judgement calls, refine the existing skill or keep a scoped `--remedy-kind review` question. Run `waypost skills --changed` before and after."

// Lines that earlier releases generated. Only these exact ones are refreshed.
var previousSkillsPointers = []string{
	"- When a mistake recurs, record it in `waypost outcomes` until a type, test or check catches it. If only judgement can, correct the line in the skill or agent that allowed it instead of adding one. Run `waypost skills --changed` before and after.",
	"- When a mistake recurs, let a type, test or check catch it. If only judgement can, correct the line in the skill or agent that allowed it instead of adding one. Run `waypost skills --changed` before and after.",
	"- Run `waypost skills` before creating or changing skills or repo agents.",
}

const councilPointer = "- On consequential multi-option forks (architecture, UX, story, strategy), weigh independent perspectives before committing and record rejected options."

const reviewPointer = "- Run `waypost review` before reporting completion; skip when tier is none, otherwise follow its project-adaptive review loop (reproduce findings, fix confirmed issues, re-verify, max 2 passes)."

func planAgentsPointer(repo string, preserve bool) (string, []repowrite.Mutation, error) {
	const file = "AGENTS.md"
	block := strings.Join([]string{
		agentsBeginMarker,
		"## Waypost Contract",
		"",
		preparationPointer,
		contextPointer,
		"- Use `waypost spec --component ID` and `waypost history` for contracts, changes and possible reuse. Create an original when it better fits the brief.",
		"- Inspect architecture with `waypost graph` and reconcile policy with `waypost sync --apply`.",
		skillsPointer,
		councilPointer,
		reviewPointer,
		"- Run `waypost verify` before reporting completion. Policy lives in `.waypost.yaml` and `.waypost.lock`.",
		agentsEndMarker,
	}, "\n")
	existing, err := repowrite.Read(repo, file)
	if err != nil {
		if info, statErr := os.Lstat(filepath.Join(repo, file)); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
			return "", nil, errors.New("AGENTS.md is a symlink, so Waypost left it and its target unchanged. Replace the link with a regular AGENTS.md that keeps the same instructions, then rerun")
		}
		return "", nil, err
	}
	text := string(existing)
	start, end := strings.Index(text, agentsBeginMarker), strings.Index(text, agentsEndMarker)
	status := "updated pointer block (existing instructions preserved)"
	var updated string
	switch {
	case existing == nil:
		updated = "# AGENTS.md\n\n" + block + "\n"
		status = "created with waypost pointer block"
	case start < 0 && end < 0:
		updated = strings.TrimRight(text, "\n") + "\n\n" + block + "\n"
	case start < 0 || end <= start || strings.Count(text, agentsBeginMarker) != 1 || strings.Count(text, agentsEndMarker) != 1:
		return "", nil, errors.New("ambiguous Waypost markers in AGENTS.md. Keep one waypost:begin and waypost:end pair, then rerun")
	case preserve:
		body := text[start:end]
		eol := "\n"
		if strings.Contains(body, "\r\n") {
			eol = "\r\n"
		}
		previous := eol + previousPreparationPointer + eol
		switch {
		case strings.Contains(body, previous):
			body = strings.Replace(body, previous, eol+preparationPointer+eol, 1)
		case !strings.Contains(body, "waypost prepare"):
			if body != "" && !strings.HasSuffix(body, "\n") {
				body += eol
			}
			body += preparationPointer + eol
		}
		body = strings.Replace(body, eol+previousContextPointer+eol, eol+contextPointer+eol, 1)
		for _, old := range previousSkillsPointers {
			body = strings.Replace(body, eol+old+eol, eol+skillsPointer+eol, 1)
		}
		updated = text[:start] + withReviewPointer(withCouncilPointer(body)) + text[end:]
	default:
		updated = text[:start] + block + text[end+len(agentsEndMarker):]
	}
	if updated == text {
		return "unchanged", nil, nil
	}
	return status, []repowrite.Mutation{{Path: file, Old: existing, New: []byte(updated)}}, nil
}

// withCouncilPointer adds the council line to a managed block body unless the
// block already covers it, including in reworded or rewrapped text. Every
// existing line keeps its bytes.
func withCouncilPointer(body string) string {
	return withPointer(body, councilPointer, "consequential multi-option forks", "weigh independent perspectives")
}

// withReviewPointer adds the review line under the same rules.
func withReviewPointer(body string) string {
	return withPointer(body, reviewPointer, "waypost review")
}

// withPointer inserts a line before the verify bullet, or at the end, unless
// the body already contains one of the phrases.
func withPointer(body, pointer string, phrases ...string) string {
	seen := strings.Join(strings.Fields(strings.ToLower(body)), " ")
	for _, phrase := range phrases {
		if strings.Contains(seen, phrase) {
			return body
		}
	}
	newline := "\n"
	if strings.Contains(body, "\r\n") {
		newline = "\r\n"
	}
	offset := 0
	for line := range strings.Lines(body) {
		if strings.HasPrefix(line, "- ") && strings.Contains(line, "waypost verify") {
			return body[:offset] + pointer + newline + body[offset:]
		}
		offset += len(line)
	}
	if !strings.HasSuffix(body, "\n") {
		body += newline
	}
	return body + pointer + newline
}

// refreshAgentsPointer updates an existing managed block after a policy upgrade.
// Projects without a regular AGENTS.md or without Waypost markers opted out of
// the block, so they are left alone. With apply false it only reports.
func refreshAgentsPointer(repo string, apply bool) (string, error) {
	info, err := os.Lstat(filepath.Join(repo, "AGENTS.md"))
	if errors.Is(err, os.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	raw, err := repowrite.Read(repo, "AGENTS.md")
	if err != nil {
		return "", err
	}
	if text := string(raw); !strings.Contains(text, agentsBeginMarker) && !strings.Contains(text, agentsEndMarker) {
		return "", nil
	}
	status, changes, err := planAgentsPointer(repo, true)
	if err != nil || len(changes) == 0 {
		return status, err
	}
	if !apply {
		return "pending pointer block refresh (existing instructions preserved)", nil
	}
	tx, close, err := repowrite.Acquire(repo)
	if err != nil {
		return "", err
	}
	defer close()
	return status, tx.Commit(changes...)
}
