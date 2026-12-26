package archgraph

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
)

// boundaryCheck judges one scan against the declared boundary policy.
type boundaryCheck struct {
	boundaries   *config.BoundariesConfig
	severity     string
	scan         scanResult
	cycles       []CycleWitness
	imports      []ownedImport
	declaredDeps map[string]map[string]bool
	fileOwner    map[string]string
}

func (b boundaryCheck) violations() []Violation {
	var violations []Violation
	for _, scanError := range b.scan.errors {
		violations = append(violations, Violation{
			RuleID: "incomplete-scan", Kind: "scan-error", Severity: b.severity, Message: scanError,
		})
	}
	if config.BoolVal(b.boundaries.NoCycles, true) {
		violations = append(violations, b.cycleViolations()...)
	}
	// Strict allowlist mode, matching legacy bounds enforce: on.
	if config.BoolVal(b.boundaries.EnforceDeclaredDeps, false) {
		for _, imp := range b.imports {
			if !b.declaredDeps[imp.from][imp.to] {
				violations = append(violations, b.importViolation("enforce-declared-deps", "undeclared-dependency", imp,
					fmt.Sprintf("%s:%d (%s) imports %s (%s), which is not listed in %s.depends_on", imp.File, imp.Line, imp.from, imp.to, imp.Specifier, imp.from)))
			}
		}
	}
	for _, imp := range b.imports {
		for _, rule := range b.boundaries.Rules {
			violations = append(violations, b.ruleViolations(rule, imp)...)
		}
	}

	sort.Slice(violations, func(i, j int) bool {
		if violations[i].RuleID != violations[j].RuleID {
			return violations[i].RuleID < violations[j].RuleID
		}
		if violations[i].File != violations[j].File {
			return violations[i].File < violations[j].File
		}
		if violations[i].Line != violations[j].Line {
			return violations[i].Line < violations[j].Line
		}
		if violations[i].TargetFile != violations[j].TargetFile {
			return violations[i].TargetFile < violations[j].TargetFile
		}
		return violations[i].Message < violations[j].Message
	})
	return violations
}

func (b boundaryCheck) cycleViolations() []Violation {
	var violations []Violation
	for _, cyc := range b.cycles {
		v := Violation{
			RuleID:       "no-cycles",
			Kind:         "cycle",
			Severity:     b.severity,
			From:         cyc.Members[0],
			CyclePath:    cyc.Path,
			CycleMembers: cyc.Members,
			CycleEdges:   cyc.Edges,
			Message: fmt.Sprintf("circular component import cycle: %s (cyclic components: %s)",
				strings.Join(cyc.Path, " -> "), strings.Join(cyc.Members, ", ")),
		}
		if len(cyc.Witnesses) > 0 {
			w := cyc.Witnesses[0]
			v.File = w.File
			v.Line = w.Line
			v.Specifier = w.Specifier
			v.TargetFile = w.TargetFile
			v.TargetPackageDir = w.TargetPackageDir
		}
		violations = append(violations, v)
	}
	return violations
}

// ruleViolations applies allow_depends_on, deny_depends_on and public_entrypoints.
func (b boundaryCheck) ruleViolations(rule config.BoundaryRule, imp ownedImport) []Violation {
	var violations []Violation
	report := func(kind, reason string) {
		if rule.Reason != "" {
			reason = rule.Reason
		}
		violations = append(violations, b.importViolation(rule.ID, kind, imp,
			fmt.Sprintf("%s:%d (%s -> %s via %q): %s", imp.File, imp.Line, imp.from, imp.to, imp.Specifier, reason)))
	}
	matches := func(pattern string) bool { return MatchesComponentPattern(pattern, imp.to) }
	if rule.From != "" && MatchesComponentPattern(rule.From, imp.from) {
		if rule.AllowDependsOn != nil && !slices.ContainsFunc(*rule.AllowDependsOn, matches) {
			report("disallowed-dependency", fmt.Sprintf("component %q is only allowed to depend on %v", imp.from, *rule.AllowDependsOn))
		}
		if slices.ContainsFunc(rule.DenyDependsOn, matches) {
			report("denied-dependency", fmt.Sprintf("component %q must not depend on %q", imp.from, imp.to))
		}
	}
	if rule.Target == "" || len(rule.PublicEntrypoints) == 0 || !matches(rule.Target) ||
		rule.From != "" && !MatchesComponentPattern(rule.From, imp.from) {
		return violations
	}
	if !isPublicImport(rule.PublicEntrypoints, imp.RawImport, imp.to, b.scan.goPackages, b.fileOwner) {
		reason := rule.Reason
		if reason == "" {
			reason = fmt.Sprintf("external imports into %q must go through public entrypoints %v", imp.to, rule.PublicEntrypoints)
		}
		violations = append(violations, b.importViolation(rule.ID, "private-import", imp,
			fmt.Sprintf("%s:%d (%s deep-imports private file %s in %s): %s", imp.File, imp.Line, imp.from, imp.TargetFile, imp.to, reason)))
	}
	return violations
}

func (b boundaryCheck) importViolation(rule, kind string, imp ownedImport, message string) Violation {
	return Violation{
		RuleID:           rule,
		Kind:             kind,
		Severity:         b.severity,
		From:             imp.from,
		To:               imp.to,
		File:             imp.File,
		Line:             imp.Line,
		Specifier:        imp.Specifier,
		TargetFile:       imp.TargetFile,
		TargetPackageDir: imp.TargetPackageDir,
		Message:          message,
	}
}

func isPublicImport(globs []string, imp RawImport, owner string, packages map[string][]string, owners map[string]string) bool {
	if imp.TargetPackageDir == "" {
		return compmap.MatchAnyGlob(globs, imp.TargetFile)
	}
	if compmap.MatchAnyGlob(globs, imp.TargetPackageDir) {
		return true
	}
	for _, f := range packages[imp.TargetPackageDir] {
		if owners[f] == owner && compmap.MatchAnyGlob(globs, f) {
			return true
		}
	}
	return false
}

// MatchesComponentPattern reports whether a boundary selector matches a component ID.
func MatchesComponentPattern(pattern, compID string) bool {
	if pattern == "*" || pattern == "**" || pattern == compID {
		return true
	}
	if ok, err := filepath.Match(pattern, compID); err == nil && ok {
		return true
	}
	return false
}
