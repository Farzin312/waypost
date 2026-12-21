package archgraph

import (
	"slices"
	"testing"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
)

func targets(t *testing.T, files map[string]string, from string) []string {
	t.Helper()
	dir := t.TempDir()
	writeFiles(t, dir, files)
	g, err := Analyze(dir, &compmap.Map{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range g.rawImports {
		if e.File == from {
			out = append(out, e.TargetFile)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func TestWorkspacePackageImportsReachSource(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]string
		want  []string
	}{
		"npm exports, conditions, patterns and build output": {map[string]string{
			"package.json":                  `{"workspaces":["apps/*","packages/*","!packages/skip"]}`,
			"apps/web/package.json":         `{"name":"web"}`,
			"packages/core/package.json":    `{"name":"@acme/core","exports":{".":{"types":"./dist/index.d.ts","import":"./dist/index.js"},"./ui/*":"./src/ui/*.tsx","./blocked":null}}`,
			"packages/core/src/index.ts":    "export const a = 1;\n",
			"packages/core/src/ui/card.tsx": "export const Card = 1;\n",
			"packages/plain/package.json":   `{"name":"plain","main":"lib/main.js"}`,
			"packages/plain/src/main.ts":    "export {};\n",
			"packages/skip/package.json":    `{"name":"skipped"}`,
			"packages/skip/index.ts":        "export {};\n",
			"apps/web/page.tsx": "import { a } from '@acme/core';\nimport { Card } from '@acme/core/ui/card';\nimport 'plain';\n" +
				"import 'skipped';\nimport 'react';\nimport '@acme/unknown';\n",
		}, []string{"packages/core/src/index.ts", "packages/core/src/ui/card.tsx", "packages/plain/src/main.ts"}},
		"pnpm": {map[string]string{
			"package.json":             `{"name":"root"}`,
			"pnpm-workspace.yaml":      "packages: ['libs/**', apps/web]\n",
			"apps/web/package.json":    `{"name":"web"}`,
			"libs/a/deep/package.json": `{"name":"deep","source":"./main.ts"}`,
			"libs/a/deep/main.ts":      "export {};\n",
			"apps/web/page.tsx":        "import 'deep';\n",
		}, []string{"libs/a/deep/main.ts"}},
		"blocked, specific and runtime exports": {map[string]string{
			"package.json":          `{"workspaces":["{apps,packages}/*"]}`,
			"apps/web/package.json": `{"name":"web"}`,
			"packages/core/package.json": `{"name":"core","exports":{".":{"types":"./src/index.d.ts","default":"./src/main.ts"},` +
				`"./*":"./src/*.ts","./ui/*":"./src/widgets/*.ts","./internal":null,"./private/*":null}}`,
			"packages/core/src/index.d.ts":      "export {};\n",
			"packages/core/src/main.ts":         "export {};\n",
			"packages/core/src/ui/card.ts":      "export {};\n",
			"packages/core/src/widgets/card.ts": "export {};\n",
			"packages/core/src/internal.ts":     "export {};\n",
			"packages/core/src/private/key.ts":  "export {};\n",
			"packages/entry/package.json":       `{"name":"entry","types":"./src/api.d.ts","main":"./src/api.ts"}`,
			"packages/entry/src/api.d.ts":       "export {};\n",
			"packages/entry/src/api.ts":         "export {};\n",
			"apps/web/page.tsx":                 "import 'core';\nimport 'core/ui/card';\nimport 'core/internal';\nimport 'core/private/key';\nimport 'entry';\n",
		}, []string{"packages/core/src/main.ts", "packages/core/src/widgets/card.ts", "packages/entry/src/api.ts"}},
		"nested workspace": {map[string]string{
			"package.json": `{"workspaces":["libs/*"]}`, "libs/a/package.json": `{"name":"a"}`, "libs/a/index.ts": "export {};\n",
			"apps/web/package.json": `{"name":"web","workspaces":["parts/*"]}`, "apps/web/parts/b/package.json": `{"name":"b"}`, "apps/web/parts/b/index.ts": "export {};\n",
			"apps/web/page.tsx": "import 'a';\nimport 'b';\n",
		}, []string{"apps/web/parts/b/index.ts"}},
		"paths that exports leaves out": {map[string]string{
			"package.json":                  `{"workspaces":["apps/*","packages/*"]}`,
			"packages/worker/package.json":  `{"name":"worker","exports":{"./worker":"./src/worker.ts"}}`,
			"packages/worker/src/index.ts":  "export {};\n",
			"packages/worker/src/worker.ts": "export {};\n",
			"packages/core/package.json":    `{"name":"core","exports":{".":{"import":{"types":"./src/api.d.ts","default":"./gen/api.js"},"require":"./src/api.ts"}}}`,
			"packages/core/src/api.ts":      "export {};\n",
			"packages/core/src/api.d.ts":    "export {};\n",
			"packages/core/src/private.ts":  "export {};\n",
			"packages/multi/package.json":   `{"name":"multi","source":["src/one.ts","src/two.ts"],"main":false,"exports":null}`,
			"packages/multi/src/one.ts":     "export {};\n",
			"apps/web/package.json":         `{"name":"web"}`,
			"apps/web/local.ts":             "export {};\n",
			"apps/web/page.tsx":             "import 'worker';\nimport 'worker/worker?worker';\nimport 'core';\nimport 'core/private';\nimport 'multi';\nimport './local?raw';\n",
		}, []string{"apps/web/local.ts", "packages/core/src/api.ts", "packages/multi/src/one.ts", "packages/worker/src/worker.ts"}},
		"declared sources": {map[string]string{
			"package.json":          `{"workspaces":["apps/*","libs/*"],"devDependencies":{"c":"npm:other@1"}}`,
			"libs/a/package.json":   `{"name":"a"}`,
			"libs/a/index.ts":       "export {};\n",
			"libs/b/package.json":   `{"name":"b"}`,
			"libs/b/index.ts":       "export {};\n",
			"libs/c/package.json":   `{"name":"c"}`,
			"libs/c/index.ts":       "export {};\n",
			"libs/d/package.json":   `{"name":"d"}`,
			"libs/d/index.ts":       "export {};\n",
			"apps/web/package.json": `{"name":"web","dependencies":{"a":"npm:lodash@4.17.21","renamed":"workspace:b@*","d":"workspace:^"}}`,
			"apps/web/page.tsx":     "import 'a';\nimport 'renamed';\nimport 'c';\nimport 'd';\n",
		}, []string{"libs/b/index.ts", "libs/d/index.ts"}},
		"no workspace": {map[string]string{
			"apps/web/package.json": `{"name":"web"}`, "libs/a/package.json": `{"name":"a"}`, "libs/a/index.ts": "export {};\n",
			"apps/web/page.tsx": "import 'a';\n",
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			if got := targets(t, tc.files, "apps/web/page.tsx"); !slices.Equal(got, tc.want) {
				t.Fatalf("imports = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTSPathsFallBackToTheDeclaringConfig(t *testing.T) {
	got := targets(t, map[string]string{
		"tsconfig.base.json":     `{"compilerOptions":{"baseUrl":"."}}`,
		"apps/web/tsconfig.json": `{"extends":"../../tsconfig.base.json","compilerOptions":{"paths":{"@/*":["./src/*"],"shared/*":["packages/shared/*"]}}}`,
		"apps/web/src/lib.ts":    "export {};\n",
		"packages/shared/x.ts":   "export {};\n",
		"apps/web/page.tsx":      "import '@/lib';\nimport 'shared/x';\n",
	}, "apps/web/page.tsx")
	if want := []string{"apps/web/src/lib.ts", "packages/shared/x.ts"}; !slices.Equal(got, want) {
		t.Fatalf("imports = %q, want %q", got, want)
	}
}

func TestWorkspaceImportsObeyBoundaries(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"package.json":        `{"workspaces":["web","server"]}`,
		"web/package.json":    `{"name":"web"}`,
		"server/package.json": `{"name":"@acme/server"}`,
		"server/src/index.ts": "export {};\n",
		"web/page.ts":         "import '@acme/server';\n",
	})
	cfg := &config.Config{
		Components: []config.ComponentConfig{{ID: "web", Root: "web", Paths: []string{"web/**"}}, {ID: "server", Root: "server", Paths: []string{"server/**"}}},
		Boundaries: &config.BoundariesConfig{Enabled: config.BoolPtr(true), Mode: "enforce", Rules: []config.BoundaryRule{{ID: "no-server", From: "web", DenyDependsOn: []string{"server"}}}},
	}
	cm, err := compmap.Build(dir, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	g, err := Analyze(dir, cm, cfg.Boundaries)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Violations) != 1 || g.Violations[0].RuleID != "no-server" || g.Violations[0].File != "web/page.ts" {
		t.Fatalf("violations: %+v", g.Violations)
	}
}
