package config

import (
	"path"
	"slices"
	"strings"
)

// InstructionScope says when an agent loads an instruction file.
type InstructionScope int

const (
	// NotInstructions marks every other file.
	NotInstructions InstructionScope = iota
	// RootInstructions are loaded by every session of some harness.
	RootInstructions
	// NestedInstructions are loaded with their ancestors, for work in one folder.
	NestedInstructions
	// ScopedInstructions are loaded for the files that they name themselves.
	ScopedInstructions
)

// instructionFiles is the only list of the files that agent harnesses load by
// themselves. Everything that scans, trusts, counts or searches instructions
// uses it, so a harness added here is covered everywhere at once.
//
// A pattern that starts with **/ holds at the root and in every folder.
var instructionFiles = []struct {
	glob  string
	scope InstructionScope // at the root of the repository
}{
	{"**/AGENTS.md", RootInstructions},
	{"**/CLAUDE.md", RootInstructions},
	{"**/CLAUDE.local.md", RootInstructions},
	{"**/GEMINI.md", RootInstructions},
	{".github/copilot-instructions.md", RootInstructions},
	{".github/instructions/**/*.instructions.md", ScopedInstructions},
	{"**/.cursor/rules/**/*.md", ScopedInstructions},
	{"**/.cursor/rules/**/*.mdc", ScopedInstructions},
}

// InstructionGlobs lists the patterns of the files that agent harnesses load.
func InstructionGlobs() []string {
	out := make([]string, 0, len(instructionFiles))
	for _, f := range instructionFiles {
		out = append(out, f.glob)
	}
	return out
}

// Instructions classifies a path. Case is ignored, because many disks open
// agents.md when a harness asks for AGENTS.md.
func Instructions(rel string) InstructionScope {
	for _, f := range instructionFiles {
		if !matchInstruction(strings.Split(f.glob, "/"), strings.Split(rel, "/")) {
			continue
		}
		// .claude/CLAUDE.md is another place for the root file.
		if dir := path.Dir(rel); f.scope == RootInstructions && dir != "." && strings.HasPrefix(f.glob, "**/") && !strings.EqualFold(dir, ".claude") {
			return NestedInstructions
		}
		return f.scope
	}
	return NotInstructions
}

// IsInstructions reports a file that an agent harness loads by itself.
func IsInstructions(rel string) bool { return Instructions(rel) != NotInstructions }

// IsGuidance reports instructions and the repository's own skills and agents.
func IsGuidance(rel string) bool {
	return IsInstructions(rel) || strings.HasPrefix(rel, ".agents/") && strings.HasSuffix(rel, ".md")
}

// matchInstruction compares segments. Only the patterns above use it: ** stands
// for any number of folders, and *.ext for a name with that ending.
func matchInstruction(pattern, name []string) bool {
	if len(pattern) == 0 || len(name) == 0 {
		return len(pattern) == len(name)
	}
	if pattern[0] == "**" {
		return matchInstruction(pattern[1:], name) || matchInstruction(pattern, name[1:])
	}
	if ending, ok := strings.CutPrefix(pattern[0], "*"); ok {
		if len(name[0]) <= len(ending) || !strings.EqualFold(name[0][len(name[0])-len(ending):], ending) {
			return false
		}
	} else if !strings.EqualFold(pattern[0], name[0]) {
		return false
	}
	return matchInstruction(pattern[1:], name[1:])
}

// GuidanceGlobs lists the files that tell agents what to do.
func GuidanceGlobs() []string { return slices.Concat(InstructionGlobs(), []string{".agents/**/*.md"}) }
