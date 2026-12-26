package config

import "testing"

func TestInstructionTableCoversKnownHarnesses(t *testing.T) {
	for rel, want := range map[string]InstructionScope{
		"AGENTS.md": RootInstructions, "CLAUDE.md": RootInstructions, "GEMINI.md": RootInstructions, ".github/copilot-instructions.md": RootInstructions,
		"a/b/AGENTS.md": NestedInstructions, "a/GEMINI.md": NestedInstructions, ".github/instructions/x.instructions.md": ScopedInstructions,
		".cursor/rules/x.md": ScopedInstructions, ".cursor/rules/x.mdc": ScopedInstructions,
		"docs/agents-guide.md": NotInstructions, ".github/instructions/readme.md": NotInstructions, "gemini.txt": NotInstructions,
	} {
		if got := Instructions(rel); got != want {
			t.Errorf("%s: scope %v, want %v", rel, got, want)
		}
	}
}

func TestGuidanceIsInstructionsAndDefinitions(t *testing.T) {
	for rel, want := range map[string]bool{
		"apps/web/AGENTS.md": true, ".cursor/rules/x.mdc": true, ".agents/skills/a/SKILL.md": true, ".agents/agents/a.md": true, "docs/plan.md": false, "src/agents.go": false,
	} {
		if got := IsGuidance(rel); got != want {
			t.Errorf("%s: %t, want %t", rel, got, want)
		}
	}
}
