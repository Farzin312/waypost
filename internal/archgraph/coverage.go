package archgraph

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
)

// unparsedLanguages are common source languages whose imports the graph cannot
// read. Silence about them is a gap in coverage, never proof of a clean boundary.
var unparsedLanguages = map[string]string{
	".java": "java", ".kt": "kotlin", ".kts": "kotlin", ".cs": "csharp", ".swift": "swift", ".c": "c",
	".cc": "cpp", ".cpp": "cpp", ".cxx": "cpp", ".h": "cpp", ".hh": "cpp", ".hpp": "cpp",
	".rb": "ruby", ".php": "php", ".scala": "scala", ".dart": "dart", ".ex": "elixir", ".exs": "elixir", ".zig": "zig", ".lua": "lua",
}

// UnparsedLanguage names the language of a source file whose imports the graph
// cannot read, or returns nothing. Build manifests written in a source language
// describe a package, so they are not source.
func UnparsedLanguage(rel string) string {
	base := path.Base(rel)
	if base == "Package.swift" || base == "mix.exs" || base == "build.zig" || strings.HasSuffix(base, ".gradle.kts") {
		return ""
	}
	return unparsedLanguages[strings.ToLower(path.Ext(rel))]
}

// UnownedSource names the language of a source file that a component should own,
// parsed or not. Generated native projects that the scan skips stay out.
func UnownedSource(cm *compmap.Map, rel string) string {
	if language := SourceLanguage(rel); language != "" {
		return language
	}
	if !declaredScanPath(cm, rel) {
		for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
			if skipScanDir(cm, dir) {
				return ""
			}
		}
	}
	return UnparsedLanguage(rel)
}

func (o AnalyzeOptions) regular(repo, rel string) bool {
	if o.View != nil {
		return o.View.Files[rel].Regular()
	}
	info, err := os.Lstat(filepath.Join(repo, rel))
	return err == nil && info.Mode().IsRegular()
}

// recordCoverage counts the source files whose imports nobody read. Call it once
// the nodes hold their parsed file counts.
func (r *Report) recordCoverage(cm *compmap.Map, unparsed map[string]string) {
	r.UnparsedFiles = len(unparsed)
	owned := make(map[string]int)
	for rel, language := range unparsed {
		if !slices.Contains(r.UnparsedLanguages, language) {
			r.UnparsedLanguages = append(r.UnparsedLanguages, language)
		}
		if owner := primaryOwnerOf(cm, rel); owner != "" {
			owned[owner]++
		}
	}
	slices.Sort(r.UnparsedLanguages)
	for i := range r.Nodes {
		n := &r.Nodes[i]
		if n.UnparsedFiles = owned[n.ID]; n.UnparsedFiles > 0 {
			r.UnparsedComponents = append(r.UnparsedComponents, n.ID)
		}
	}
	slices.Sort(r.UnparsedComponents)
}

// readsAllOf reports whether the graph read every source file of a component, so
// that a missing import means the dependency is unused.
func (r *Report) readsAllOf(id string) bool {
	return slices.ContainsFunc(r.Nodes, func(n NodeMetrics) bool { return n.ID == id && n.FileCount > 0 && n.UnparsedFiles == 0 })
}

// Unjudged lists the components that the boundary policy covers but whose
// imports the graph could not read in full.
func (r *Report) Unjudged(cm *compmap.Map, b *config.BoundariesConfig) []string {
	if !b.IsEnabled() {
		return nil
	}
	general := len(cm.Components) > 1 && (config.BoolVal(b.NoCycles, true) || config.BoolVal(b.EnforceDeclaredDeps, false))
	var out []string
	for _, id := range r.UnparsedComponents {
		if general || slices.ContainsFunc(b.Rules, func(rule config.BoundaryRule) bool { return ruleCovers(rule, id) }) {
			out = append(out, id)
		}
	}
	return out
}

func ruleCovers(rule config.BoundaryRule, id string) bool {
	matches := func(pattern string) bool { return pattern != "" && MatchesComponentPattern(pattern, id) }
	limitsUse := rule.AllowDependsOn != nil || len(rule.DenyDependsOn) > 0
	return limitsUse && matches(rule.From) || slices.ContainsFunc(rule.DenyDependsOn, matches) ||
		len(rule.PublicEntrypoints) > 0 && (matches(rule.Target) || matches(rule.From))
}

// CoverageNote states how many source files the graph could not read, or nothing.
func (r *Report) CoverageNote() string {
	if r.UnparsedFiles == 0 {
		return ""
	}
	return fmt.Sprintf("%d %s file(s) not parsed", r.UnparsedFiles, strings.Join(r.UnparsedLanguages, ", "))
}
