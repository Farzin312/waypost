package archgraph

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
)

func legacyReport(t *testing.T, files map[string]string, components []config.ComponentConfig) *Report {
	t.Helper()
	dir := t.TempDir()
	writeFiles(t, dir, files)
	var tracked []string
	for rel := range files {
		tracked = append(tracked, rel)
	}
	slices.Sort(tracked)
	cm, err := compmap.Build(dir, &config.Config{Components: components}, tracked)
	if err != nil {
		t.Fatal(err)
	}
	r, err := Analyze(dir, cm, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestLegacyInboundCreep(t *testing.T) {
	stage := func(s string) *config.ComponentLifecycle { return &config.ComponentLifecycle{Stage: s} }
	r := legacyReport(t, map[string]string{
		"app/a.ts": "import '../old/x'\n", "app/b.ts": "import '../proof/x'\n", "older/a.ts": "import '../old/x'\n",
		"old/x.ts": "import '../app/b'\n", "proof/x.ts": "export {}\n", "web/a.ts": "export {}\n",
	}, []config.ComponentConfig{
		{ID: "app", Root: "app"}, {ID: "web", Root: "web", DependsOn: []string{"old"}},
		{ID: "old", Root: "old", Lifecycle: stage("archive")}, {ID: "older", Root: "older", Lifecycle: stage("deprecated")}, {ID: "proof", Root: "proof", Lifecycle: stage("migration_evidence")},
	})
	var got []string
	for _, a := range r.Advisories {
		got = append(got, fmt.Sprintf("%s %s>%s %s", a.Code, a.From, a.To, a.File))
	}
	if !slices.Equal(got, []string{"legacy_inbound_creep app>old app/a.ts", "legacy_inbound_creep web>old "}) {
		t.Fatalf("%q", got)
	}
	if len(r.Violations) != 0 || !strings.Contains(RenderText(r), "app imports old (archive)") {
		t.Fatalf("advice must show and not violate: %+v\n%s", r.Violations, RenderText(r))
	}
}

func TestImportersOfCountsEveryUser(t *testing.T) {
	r := legacyReport(t, map[string]string{
		"go.mod": "module demo\n", "old/a.go": "package old\n", "old/b.go": "package old\n\nimport _ \"demo/util\"\n", "util/u.go": "package util\n",
		"app/main.go": "package main\n\nimport _ \"demo/old\"\n", "app/main_test.go": "package main\n\nimport _ \"demo/old\"\n", "loose/x.go": "package loose\n\nimport _ \"demo/old\"\n",
	}, []config.ComponentConfig{{ID: "app", Root: "app"}, {ID: "old", Root: "old"}})
	var got []string
	for _, i := range r.ImportersOf(func(rel string) bool { return strings.HasPrefix(rel, "old/") }) {
		got = append(got, fmt.Sprintf("%s:%d %s", i.File, i.Line, i.Component))
	}
	if !slices.Equal(got, []string{"app/main.go:3 app", "app/main_test.go:3 app", "loose/x.go:3 demo"}) {
		t.Fatalf("%q", got)
	}
	// Go modules are a component of their own, which owns what no other does.
	if !r.Scanned("app/main.go") || r.Scanned("go.mod") {
		t.Fatal("Scanned does not match the files that were read")
	}
}
