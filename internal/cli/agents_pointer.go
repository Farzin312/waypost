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

func planAgentsPointer(repo string, preserve bool) (string, []repowrite.Mutation, error) {
	const file = "AGENTS.md"
	block := strings.Join([]string{
		agentsBeginMarker,
		"## Waypost Contract",
		"",
		preparationPointer,
		"- Run `waypost context --changed` to orient and resume work.",
		"- Use `waypost spec --component ID` and `waypost history` for contracts, changes and possible reuse. Create an original when it better fits the brief.",
		"- Inspect architecture with `waypost graph` and reconcile policy with `waypost sync --apply`.",
		"- Run `waypost skills` before creating or changing skills or repo agents.",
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
		previous := "\n" + previousPreparationPointer + "\n"
		switch {
		case strings.Contains(body, previous):
			updated = text[:start] + strings.Replace(body, previous, "\n"+preparationPointer+"\n", 1) + text[end:]
		case strings.Contains(body, "waypost prepare"):
			return "unchanged", nil, nil
		default:
			updated = text[:end] + preparationPointer + "\n" + text[end:]
		}
	default:
		updated = text[:start] + block + text[end+len(agentsEndMarker):]
	}
	if updated == text {
		return "unchanged", nil, nil
	}
	return status, []repowrite.Mutation{{Path: file, Old: existing, New: []byte(updated)}}, nil
}
