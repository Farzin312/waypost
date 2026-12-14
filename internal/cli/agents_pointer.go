package cli

import (
	"errors"
	"strings"

	"github.com/Farzin312/waypost/internal/repowrite"
)

const preparationPointer = "- In this project only, choose flags from the brief and run `waypost prepare --apply` once before a new build, major phase, first UI or tooling change. Use `--ui on` for a planned interface, `--story` for narrative, `--episode slug` for video and `--ci` for new GitHub CI. Review tools, skills and checks with `waypost doctor`. Skip setup for routine fixes, questions and planning."

func planAgentsPointer(repo string, preserve bool) (string, []repowrite.Mutation, error) {
	const file = "AGENTS.md"
	block := strings.Join([]string{
		agentsBeginMarker,
		"## Waypost Contract",
		"",
		preparationPointer,
		"- Run `waypost context --changed` to orient and resume work.",
		"- Use `waypost spec --component ID` and `waypost history` for contracts and their changes.",
		"- Inspect architecture with `waypost graph` and reconcile policy with `waypost sync --apply`.",
		"- Run `waypost skills` before creating or changing skills or repo agents.",
		"- Run `waypost verify` before reporting completion. Policy lives in `.waypost.yaml` and `.waypost.lock`.",
		agentsEndMarker,
	}, "\n")
	existing, err := repowrite.Read(repo, file)
	if err != nil {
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
		return "", nil, errors.New("ambiguous Waypost markers in AGENTS.md")
	case preserve:
		if strings.Contains(text[start:end], "waypost prepare") {
			return "unchanged", nil, nil
		}
		updated = text[:end] + preparationPointer + "\n" + text[end:]
	default:
		updated = text[:start] + block + text[end+len(agentsEndMarker):]
	}
	if updated == text {
		return "unchanged", nil, nil
	}
	return status, []repowrite.Mutation{{Path: file, Old: existing, New: []byte(updated)}}, nil
}
