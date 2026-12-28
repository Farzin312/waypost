package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareRetiredBriefs(t *testing.T) {
	const policy = `retirements:
  - id: old-narrative
    retired: Old project briefs
    replaced_by: the current manuscript
    scopes: ["writing/**"]
    match:
      literals: ["design/story.md"]
      paths: ["design/shap*.md"]
`
	for _, ui := range []string{"on", "off"} {
		dir := newFixture(t)
		frozenFixture(t, dir, policy)
		// Even if the old text is still present for history, never present
		// either brief as the authority for new work.
		mustWriteFile(t, filepath.Join(dir, storyPath), "archived")
		preview := string(command(t, 0, "prepare", "--dir", dir, "--offline", "--story", "--ui", ui))
		if strings.Contains(preview, "Use "+storyPath) || strings.Contains(preview, "in "+shapePath) || !strings.Contains(preview, "the current manuscript") {
			t.Errorf("stale plan: %s", preview)
		}
		if err := os.Remove(filepath.Join(dir, storyPath)); err != nil {
			t.Fatal(err)
		}
		if ui == "on" {
			mustWriteFile(t, filepath.Join(dir, "ui/contract.v1.yaml"), "schema_version: '1'\n")
		}
		command(t, 0, "prepare", "--dir", dir, "--offline", "--story", "--ui", ui, "--apply")
		for _, rel := range []string{storyPath, shapePath} {
			if _, err := os.Stat(filepath.Join(dir, rel)); !os.IsNotExist(err) {
				t.Errorf("restored %s: %v", rel, err)
			}
		}
	}
}

func TestPrepareRetiredShapeWithLiveStory(t *testing.T) {
	dir := newFixture(t)
	frozenFixture(t, dir, `retirements:
  - id: old-shape
    retired: Old UI
    match: {paths: ["design/shape.md"]}
`)
	mustWriteFile(t, filepath.Join(dir, "ui/contract.v1.yaml"), "schema_version: '1'\n")
	command(t, 0, "prepare", "--dir", dir, "--offline", "--story", "--ui", "on", "--apply")
	if _, err := os.Stat(filepath.Join(dir, shapePath)); !os.IsNotExist(err) {
		t.Errorf("restored shape brief: %v", err)
	}
	if body := readTestFile(t, dir, storyPath); !strings.Contains(body, "Beats") {
		t.Fatalf("expected live story, got %q", body)
	}
}

func TestPrepareHonoursAllowedAndUnrelatedNames(t *testing.T) {
	dir := newFixture(t)
	frozenFixture(t, dir, `retirements:
  - id: old-pages
    retired: Old briefs
    match: {paths: ["design/**"], literals: ["story"]}
    allow: ["design/story.md"]
`)
	mustWriteFile(t, filepath.Join(dir, storyPath), "kept")
	out := string(command(t, 0, "prepare", "--dir", dir, "--offline", "--ui", "off", "--apply"))
	if !strings.Contains(out, "Use "+storyPath) || readTestFile(t, dir, storyPath) != "kept" {
		t.Errorf("lost an allowed story: %s", out)
	}
}
