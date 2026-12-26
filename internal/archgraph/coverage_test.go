package archgraph

import (
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
)

func TestUnparsedLanguagesAreCountedAndNamed(t *testing.T) {
	components := []config.ComponentConfig{{ID: "web", Root: "web", DependsOn: []string{"old"}}, {ID: "api", Root: "api", DependsOn: []string{"old"}}, {ID: "mixed", Root: "mixed", DependsOn: []string{"old"}},
		{ID: "old", Root: "old", Lifecycle: &config.ComponentLifecycle{Stage: "archive"}}}
	r := legacyReport(t, map[string]string{
		"web/a.ts": "export {}\n", "old/o.ts": "export {}\n", "api/Main.java": "import old.Thing;\n", "api/Util.kt": "", "mixed/a.go": "package mixed\n", "mixed/b.c": "",
		"loose/x.rb": "", "api/build.gradle.kts": "", "node_modules/x/y.java": "",
	}, components)
	if r.FilesScanned != 3 || r.UnparsedFiles != 4 || !slices.Equal(r.UnparsedLanguages, []string{"c", "java", "kotlin", "ruby"}) || !slices.Equal(r.UnparsedComponents, []string{"api", "mixed"}) {
		t.Fatalf("coverage: %d parsed, %d unparsed %q in %q", r.FilesScanned, r.UnparsedFiles, r.UnparsedLanguages, r.UnparsedComponents)
	}
	if text := RenderText(r); !strings.Contains(text, "4 c, java, kotlin, ruby file(s) not parsed") || !strings.Contains(text, "imports_unknown: api") {
		t.Fatalf("text hides the gap:\n%s", text)
	}
	advice := make(map[string]string)
	for _, a := range r.Advisories {
		advice[a.From] = a.Message
	}
	if !strings.HasSuffix(advice["web"], "remove it") {
		t.Errorf("web: %q", advice["web"])
	}
	for _, id := range []string{"api", "mixed"} {
		if strings.Contains(advice[id], "remove it") || !strings.Contains(advice[id], "verify it by hand") {
			t.Errorf("%s: %q", id, advice[id])
		}
	}
}

func TestUnjudgedNamesOnlyGovernedComponents(t *testing.T) {
	cm := &compmap.Map{Components: []compmap.Component{{ID: "web"}, {ID: "api"}, {ID: "tools"}}}
	r := &Report{UnparsedComponents: []string{"api", "tools"}}
	off, on := config.BoolPtr(false), config.BoolPtr(true)
	rules := func(rule config.BoundaryRule) *config.BoundariesConfig {
		return &config.BoundariesConfig{Enabled: on, NoCycles: off, Rules: []config.BoundaryRule{rule}}
	}
	none := []string{}
	for name, tc := range map[string]struct {
		bounds *config.BoundariesConfig
		want   []string
	}{
		"no policy":    {nil, nil},
		"disabled":     {&config.BoundariesConfig{Enabled: off, NoCycles: on}, nil},
		"nothing asks": {&config.BoundariesConfig{Enabled: on, NoCycles: off}, nil},
		"cycles":       {&config.BoundariesConfig{Enabled: on, NoCycles: on}, []string{"api", "tools"}},
		"declared":     {&config.BoundariesConfig{Enabled: on, NoCycles: off, EnforceDeclaredDeps: on}, []string{"api", "tools"}},
		"allow":        {rules(config.BoundaryRule{From: "api", AllowDependsOn: &none}), []string{"api"}},
		"deny from":    {rules(config.BoundaryRule{From: "tools", DenyDependsOn: []string{"web"}}), []string{"tools"}},
		"deny target":  {rules(config.BoundaryRule{From: "web", DenyDependsOn: []string{"api"}}), []string{"api"}},
		"entrypoints":  {rules(config.BoundaryRule{Target: "api", PublicEntrypoints: []string{"api/Main.java"}}), []string{"api"}},
		"other":        {rules(config.BoundaryRule{From: "web", AllowDependsOn: &none}), nil},
	} {
		if got := r.Unjudged(cm, tc.bounds); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	if got := r.Unjudged(&compmap.Map{Components: cm.Components[1:2]}, &config.BoundariesConfig{Enabled: on, NoCycles: on}); len(got) != 0 {
		t.Errorf("one component cannot form a cycle: %q", got)
	}
}
