package syncer

import (
	"strings"
	"testing"
)

func TestUnregisterDefinitionKeepsCommentsAndOtherSettings(t *testing.T) {
	const raw = `# file header

schema_version: "1" # version
# skill inventory
skills:
  # first reason
  - id: first
    source: repo
  # second reason
  - id: second # inline
    source: repo
  # follows the entry

# agent inventory
agents:
  - {id: second, kind: invariant, purpose: context-isolation}

# file footer
`
	next, changed, err := UnregisterDefinition([]byte(raw), "skill", "second")
	if err != nil || !changed {
		t.Fatal(changed, err)
	}
	for _, want := range []string{"# file header", "# version", "# skill inventory", "# first reason", "id: first", "# follows the entry", "# agent inventory", "{id: second, kind", "# file footer"} {
		if !strings.Contains(string(next), want) {
			t.Errorf("lost %q:\n%s", want, next)
		}
	}
	if strings.Contains(string(next), "# second reason") || strings.Contains(string(next), "id: second #") {
		t.Errorf("kept the entry:\n%s", next)
	}
	next, changed, err = UnregisterDefinition(next, "agent", "second")
	if err != nil || !changed || !strings.Contains(string(next), "agents: []") {
		t.Fatalf("%s %t %v", next, changed, err)
	}
}

func TestUnregisterDefinitionRefusesSharedEntries(t *testing.T) {
	for _, raw := range []string{
		"skills: &list\n  - {id: old, source: repo}\n",
		"skills:\n  - &entry {id: old, source: repo}\n",
		"skills:\n  - {id: old, source: repo, paths: &scope [a]}\n  - {id: new, source: repo, paths: *scope}\n",
		"x: &entry {id: old, source: repo}\nskills:\n  - *entry\n",
		"x: &list [{id: old, source: repo}]\nskills: *list\n",
	} {
		if next, changed, err := UnregisterDefinition([]byte(raw), "skill", "old"); err == nil || changed || !strings.Contains(err.Error(), "anchor") {
			t.Errorf("accepted %s: %s %v", raw, next, err)
		}
		// Anchors elsewhere don't matter when the id isn't registered.
		if next, changed, err := UnregisterDefinition([]byte(raw), "skill", "absent"); err != nil || changed || string(next) != raw {
			t.Errorf("changed an unrelated policy: %s %v", next, err)
		}
	}
	for _, raw := range []string{"name: x\n", "skills:\n", "skills: []\n"} {
		if _, changed, err := UnregisterDefinition([]byte(raw), "skill", "old"); err != nil || changed {
			t.Errorf("%q: %t %v", raw, changed, err)
		}
	}
	if _, _, err := UnregisterDefinition([]byte("name: x\n"), "rule", "old"); err == nil {
		t.Error("accepted an unknown category")
	}
}
