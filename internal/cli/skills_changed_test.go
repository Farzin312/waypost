package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A change that only adds prose is named by both commands. One that replaces
// a line of the same length is not.
func TestGuidanceGrowthIsNamed(t *testing.T) {
	dir := reviewFixture(t)
	rel := filepath.Join(dir, ".agents/skills/api-guide/SKILL.md")
	before, err := os.ReadFile(rel)
	if err != nil {
		t.Fatal(err)
	}
	if out := string(command(t, 0, "skills", "--changed", "--dir", dir)); !strings.Contains(out, "Guidance is as long as before") || !strings.Contains(out, "Words to read:") {
		t.Fatalf("unchanged guidance: %s", out)
	}
	mustWriteFile(t, rel, string(before)+"Also remember these six extra words.\n")
	out := string(command(t, 0, "skills", "--changed", "--dir", dir))
	if !strings.Contains(out, "Guidance changed by +6 words (.agents/skills/api-guide/SKILL.md +6). "+growthAdvice) {
		t.Fatalf("growth is not named: %s", out)
	}
	var report struct {
		Growth *struct{ Words int } `json:"growth"`
	}
	if err := json.Unmarshal(command(t, 0, "skills", "--changed", "--format", "json", "--dir", dir), &report); err != nil || report.Growth == nil || report.Growth.Words != 6 {
		t.Fatalf("json growth = %+v, %v", report.Growth, err)
	}
	if got := reviewJSON(t, dir).Guidance; !strings.Contains(got, "+6 words") {
		t.Fatalf("review guidance = %q", got)
	}
	mustWriteFile(t, rel, strings.Replace(string(before), "Body of", "Text of", 1))
	if got := reviewJSON(t, dir).Guidance; got != "" {
		t.Fatalf("a replaced line is not growth: %q", got)
	}
	for _, args := range [][]string{{"--base", "HEAD"}, {"--changed", "--ref", "HEAD"}} {
		command(t, 2, append([]string{"skills", "--dir", dir}, args...)...)
	}
}

func TestSkillsPointerIsRefreshedOnlyWhenGenerated(t *testing.T) {
	for name, line := range map[string]string{"generated": previousSkillsPointers[0], "generated earlier": previousSkillsPointers[1], "custom": "- Ask Ada before changing a skill."} {
		dir := t.TempDir()
		mustWriteFile(t, filepath.Join(dir, "AGENTS.md"), agentsBeginMarker+"\n"+preparationPointer+"\n"+line+"\n"+agentsEndMarker+"\n")
		_, changes, err := planAgentsPointer(dir, true)
		if err != nil || len(changes) != 1 {
			t.Fatalf("%s: %v %v", name, changes, err)
		}
		text := string(changes[0].New)
		if strings.Contains(text, line) != (name == "custom") || strings.Contains(text, skillsPointer) != (name != "custom") {
			t.Fatalf("%s: %s", name, text)
		}
	}
}

// An unread page must not look like removed or added words.
func TestGuidanceGrowthIsUnknownWhenAPageIsUnread(t *testing.T) {
	dir := reviewFixture(t)
	rel := filepath.Join(dir, "AGENTS.md")
	mustWriteFile(t, rel, "# Rules\n\nThree more words\n")
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-qm", "rules")
	check := func(when string) {
		t.Helper()
		const want = "Guidance growth is unknown, because AGENTS.md could not be read whole"
		if out := string(command(t, 0, "skills", "--changed", "--base", "HEAD", "--dir", dir)); !strings.Contains(out, want) || strings.Contains(out, "Guidance changed by") {
			t.Fatalf("%s: %s", when, out)
		}
		var report struct {
			Growth struct {
				Words      int
				Incomplete bool
				Unread     string
			} `json:"growth"`
		}
		if err := json.Unmarshal(command(t, 0, "skills", "--changed", "--base", "HEAD", "--format", "json", "--dir", dir), &report); err != nil ||
			!report.Growth.Incomplete || report.Growth.Unread != "AGENTS.md" || report.Growth.Words != 0 {
			t.Fatalf("%s: %+v, %v", when, report.Growth, err)
		}
		if got := reviewJSON(t, dir, "--base", "HEAD").Guidance; !strings.Contains(got, want) {
			t.Fatalf("%s: review guidance = %q", when, got)
		}
	}
	mustWriteFile(t, rel, strings.Repeat("word ", 110_000))
	check("unread here")
	mustGit(t, dir, "commit", "-qam", "huge")
	mustWriteFile(t, rel, "# Rules\n")
	check("unread in the base")
}
