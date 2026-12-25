package decisions

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/repoview"
)

func write(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range files {
		name := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func discover(t *testing.T, files map[string]string) Result {
	t.Helper()
	view, err := repoview.Working(write(t, files))
	if err != nil {
		t.Fatal(err)
	}
	return Discover(view)
}

func one(t *testing.T, rel, content string) Record {
	t.Helper()
	got := discover(t, map[string]string{rel: content})
	if len(got.Records) != 1 || len(got.Diagnostics) != 0 {
		t.Fatalf("want one record, got %+v", got)
	}
	return got.Records[0]
}

func titles(records []Record) []string {
	var out []string
	for _, r := range records {
		out = append(out, r.Title)
	}
	return out
}

func TestSkipsReadmeAndTemplates(t *testing.T) {
	got := discover(t, map[string]string{
		"docs/decisions/README.md":    "# Decisions\n",
		"docs/decisions/template.md":  "# Decision template\n",
		"adr/_template.md":            "# ADR template\n",
		"docs/decisions/0001-real.md": "---\nid: 0001\ntitle: Real decision\nstatus: accepted\n---\n",
	})
	if len(got.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics: %v", got.Diagnostics)
	}
	if !reflect.DeepEqual(titles(got.Records), []string{"Real decision"}) {
		t.Fatalf("got titles %v", titles(got.Records))
	}
}

func TestFrontmatter(t *testing.T) {
	const full = `---
id: 0007
title: Keep sessions on the server
status: accepted
date: 2026-12-01
lens: security
scope: [internal/auth/**, api]
reopen_when: "sign-in moves to a provider"
learned: |
  tokens in storage leaked
  through logs
supersedes: 0003
owner: {team: platform}
---
# Ignored heading
`
	want := Record{
		ID: "0007", Title: "Keep sessions on the server", Status: "accepted", Date: "2026-12-01", Lens: "security",
		Scope: []string{"internal/auth/**", "api"}, ReopenWhen: "sign-in moves to a provider",
		Learned: "tokens in storage leaked through logs", Supersedes: "0003", Path: "docs/decisions/0007.md",
		replaces: []string{"0003"},
	}
	for name, content := range map[string]string{"LF": full, "CRLF and BOM": "\uFEFF" + strings.ReplaceAll(full, "\n", "\r\n")} {
		if got := one(t, "docs/decisions/0007.md", content); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v", name, got)
		}
	}
	for raw, want := range map[string][]string{
		"api":                 {"api"},
		"api, web/**":         {"api", "web/**"},
		"\n  - api\n  - web":  {"api", "web"},
		"":                    nil,
		"[]":                  nil,
		"'app/[id]/page.tsx'": {"app/[id]/page.tsx"},
		"[\"*.go\", \"a b\"]": {"*.go", "a b"},
	} {
		if got := one(t, "adr/1.md", "---\nscope: "+raw+"\n---\n").Scope; !reflect.DeepEqual(got, want) {
			t.Errorf("scope %q: %q", raw, got)
		}
	}
	if got := one(t, "adr/1.md", "---\nStatus: Proposed\nReopen when: later\n---\n"); got.Status != "Proposed" || got.ReopenWhen != "later" {
		t.Errorf("key spelling: %+v", got)
	}
}

func TestMissingMetadataIsOnlyAPointer(t *testing.T) {
	for name, tc := range map[string]struct{ content, title string }{
		"heading":           {"intro\n\n# Use SQLite #\n\n## Status\n\nAccepted\n", "Use SQLite"},
		"file name":         {"We accepted this.\n", "0001-use-sqlite"},
		"empty":             {"", "0001-use-sqlite"},
		"empty frontmatter": {"---\n---\n# Use SQLite\n", "Use SQLite"},
		"comment only":      {"---\n# later\n---\n# Use SQLite\n", "Use SQLite"},
		"hidden heading":    {"```\n# code\n```\n<!--\n# draft\n-->\n# Use C#\n", "Use C#"},
		"prose status line": {"# Use SQLite\nstatus: accepted\n", "Use SQLite"},
	} {
		want := Record{Title: tc.title, Path: "docs/decisions/0001-use-sqlite.md"}
		if got := one(t, want.Path, tc.content); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v", name, got)
		}
	}
}

func TestSharedFile(t *testing.T) {
	got := discover(t, map[string]string{SharedFile: `# Design decisions

## One accent color
id: D-2
status: settled
scope: [ui/**, web]
learned: ratio: 4.5 is the floor

The reason follows. status: proposed

### Consequences

Not a record.

## Motion

### Short transitions
- **Status:** proposed
- **Reopen when**: a longer story needs it
- **Scope:**
  - ui/motion/**
  - ` + "`ui/hero.tsx`" + `

### Old easing

**Status:** Superseded by D-9

## Type scale

` + "```\n## Example\nstatus: accepted\n```\n" + `
<!--
## Template
status: accepted
-->
`})
	want := []Record{
		{ID: "D-2", Title: "One accent color", Status: "settled", Scope: []string{"ui/**", "web"}, Learned: "ratio: 4.5 is the floor", Path: SharedFile},
		{Title: "Old easing", Status: "Superseded by D-9", Path: SharedFile},
		{Title: "Short transitions", Status: "proposed", ReopenWhen: "a longer story needs it", Scope: []string{"ui/motion/**", "ui/hero.tsx"}, Path: SharedFile},
		{Title: "Type scale", Path: SharedFile},
	}
	if !reflect.DeepEqual(got.Records, want) || len(got.Diagnostics) != 0 {
		t.Fatalf("got %+v", got)
	}

	single := one(t, SharedFile, "---\nstatus: accepted\n---\n# Quiet interface\n\n## Context\n\n## Choice\n")
	if single.Title != "Quiet interface" || single.Status != "accepted" {
		t.Errorf("single record: %+v", single)
	}
	described := discover(t, map[string]string{SharedFile: "---\ntitle: All decisions\n---\n## A\nstatus: accepted\n### B\nstatus: proposed\n"})
	if got := titles(described.Records); !slices.Equal(got, []string{"A", "B"}) {
		t.Errorf("file title hid the sections: %q", got)
	}
	if got := one(t, SharedFile, "# Empty so far\n"); got.Title != "Empty so far" {
		t.Errorf("pointer: %+v", got)
	}
	if got := discover(t, map[string]string{SharedFile: "### A\n### B\n"}); !slices.Equal(titles(got.Records), []string{"A", "B"}) {
		t.Errorf("third level only: %+v", got)
	}
	// Only the shared file holds several records.
	if got := one(t, "docs/decisions/1.md", "# A\n## B\nstatus: accepted\n"); got.Title != "A" || got.Status != "" {
		t.Errorf("separate file: %+v", got)
	}
}

func TestMalformedInputIsDiagnosed(t *testing.T) {
	for name, tc := range map[string]struct{ rel, content, want string }{
		"syntax":          {"adr/1.md", "---\nid: 1\ntitle: a: b\n---\n", "invalid frontmatter: yaml: line 3"},
		"unclosed":        {"adr/1.md", "---\nstatus: accepted\n# Title\n", "no closing ---"},
		"not a mapping":   {"adr/1.md", "---\n- a\n---\n", "must be a YAML mapping"},
		"two documents":   {"adr/1.md", "---\nid: a\n--- # next\nid: b\n---\n", "one YAML mapping"},
		"status list":     {"adr/1.md", "---\nstatus: [accepted]\n---\n", "status must be a single value"},
		"scope mapping":   {"adr/1.md", "---\nscope: {a: b}\n---\n", "scope must be a string or a list of strings"},
		"nested scope":    {"adr/1.md", "---\nscope: [[a]]\n---\n", "scope must be a string or a list of strings"},
		"alias":           {"adr/1.md", "---\nx: &x a\nstatus: *x\n---\n", "status must be a single value"},
		"repeated":        {"adr/1.md", "---\nreopen_when: a\nreopen-when: b\n---\n", "reopen_when is repeated"},
		"not text":        {"adr/1.md", "# \xff\n", "UTF-8"},
		"too large":       {"adr/1.md", strings.Repeat("a", MaxFileBytes+1), "exceeds 65536 bytes"},
		"section scope":   {SharedFile, "## Bad\nscope: [a\n", `section "Bad": scope is not a valid list`},
		"section repeats": {SharedFile, "## Bad\nstatus: a\nstatus: b\n", `section "Bad": status is repeated`},
	} {
		got := discover(t, map[string]string{tc.rel: tc.content, "adr/2.md": "# Good\n"})
		if !slices.Equal(titles(got.Records), []string{"Good"}) || len(got.Diagnostics) != 1 ||
			!strings.Contains(got.Diagnostics[0], tc.want) || !strings.Contains(got.Diagnostics[0], tc.rel) || strings.Contains(got.Diagnostics[0], "\n") {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// One bad section leaves the others readable.
	got := discover(t, map[string]string{SharedFile: "## Bad\nscope: [a\n## Good\nstatus: accepted\n"})
	if !slices.Equal(titles(got.Records), []string{"Good"}) || len(got.Diagnostics) != 1 {
		t.Errorf("partial file: %+v", got)
	}
	if got := one(t, "adr/1.md", strings.Repeat("a", MaxFileBytes)); got.Title != "1" {
		t.Errorf("size limit excludes its own boundary: %+v", got)
	}
}

func TestDiscoveryScopeAndOrder(t *testing.T) {
	files := map[string]string{
		"docs/decisions/README.md": "# Index", "docs/decisions/ReadMe.md": "# Index", "adr/readme.md": "# Index",
		"docs/decisions/nested/1.md": "# Nested", "docs/decisions/1.txt": "# Text", "docs/adr/1.md": "# Other",
		"design/shape.md": "# Shape", "pkg/design/decisions.md": "# Package", "pkg/adr/1.md": "# Package",
		"docs/decisions/z.md": "---\nid: A-1\n---\n# z", "docs/decisions/a.md": "---\nid: A-2\n---\n# a",
		"adr/b.md": "---\nid: A-1\n---\n# b", "adr/y.md": "# y", "docs/decisions/c.md": "# c",
		SharedFile: "## d2\n## d1\n",
	}
	want := []string{"b", "z", "a", "y", "d1", "d2", "c"}
	dir := write(t, files)
	outside := filepath.Join(t.TempDir(), "secret.md")
	if err := os.WriteFile(outside, []byte("# Secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "adr/link.md")); err != nil {
		t.Skip(err)
	}
	for range 5 {
		view, err := repoview.Working(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := Discover(view); !slices.Equal(titles(got.Records), want) || len(got.Diagnostics) != 0 {
			t.Fatalf("got %q, %q", titles(got.Records), got.Diagnostics)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "x"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	store := repoview.NewStore(dir)
	defer store.Close()
	view, err := store.Commit("HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if got := Discover(view); !slices.Equal(titles(got.Records), want) || len(got.Diagnostics) != 0 {
		t.Fatalf("committed view: %q, %q", titles(got.Records), got.Diagnostics)
	}
	if got := discover(t, map[string]string{"main.go": "package main"}); got.Records != nil || got.Diagnostics != nil {
		t.Fatalf("empty repository: %+v", got)
	}
}

func TestActive(t *testing.T) {
	var records []Record
	for _, status := range []string{"", "accepted", "superseded", "SUPERSEDED", "Superseded by [ADR-2](2.md)", "superseded_by: 2", "not superseded", "reopened"} {
		records = append(records, Record{Title: status, Status: status})
	}
	if got := titles(Active(records)); !slices.Equal(got, []string{"", "accepted", "not superseded", "reopened"}) {
		t.Fatalf("%q", got)
	}
}

func TestSelectForChanges(t *testing.T) {
	paths := []string{"internal/auth/token.go", "app/[id]/page.tsx", "README.md"}
	for scope, want := range map[string]bool{
		"internal/auth/**": true, "internal/auth": true, "internal/auth/": true, "./internal/auth": true, "internal": true, "internal\\auth": true,
		"**/*.tsx": true, "app/[id]": true, "app/[id]/page.tsx": true, "app/*": true, "*.md": true, ".": true, "**": true, "api": true,
		"internal/au": false, "auth": false, "ap": false, "API": false, "internal/auth/token": false, "docs/**": false, "[": false, "../x": false,
	} {
		got, omitted := SelectForChanges([]Record{{Scope: []string{"nowhere", scope}}}, paths, []string{"api"}, 8)
		if (len(got) == 1) != want || omitted != 0 {
			t.Errorf("scope %q: selected %t, omitted %d", scope, len(got) == 1, omitted)
		}
	}

	records := []Record{{Title: "global"}, {Title: "elsewhere", Scope: []string{"docs"}}, {Title: "old", Status: "superseded", Scope: []string{"api"}}}
	for i := range 3 {
		records = append(records, Record{Title: fmt.Sprint("scoped ", i), Scope: []string{"api"}})
	}
	before := slices.Clone(records)
	for limit, want := range map[int]int{8: 4, 4: 4, 2: 2, 0: 0, -1: 0} {
		got, omitted := SelectForChanges(records, paths, []string{"api"}, limit)
		if all := []string{"scoped 0", "scoped 1", "scoped 2", "global"}; !slices.Equal(titles(got), all[:want]) || omitted != len(all)-want {
			t.Errorf("limit %d: %q, omitted %d", limit, titles(got), omitted)
		}
	}
	if !reflect.DeepEqual(before, records) {
		t.Error("selection changed its input")
	}
	if got, _ := SelectForChanges(records, nil, nil, 8); !slices.Equal(titles(got), []string{"global"}) {
		t.Errorf("no changes: %q", titles(got))
	}
}
