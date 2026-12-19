package verify

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/changeplan"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repoview"
)

// Only report the introduction of UI. Any UI in the trusted base makes the
// project an existing one, so additions and renames never require wiring.
// CI must retain checks supplied by the base floor.
func checkUnwiredUI(head, prior, target *project.Snapshot, plan changeplan.Plan, store *repoview.Store, baseSHA string) *CheckResult {
	if slices.Contains(head.Config().DisableChecks, agentgov.UIStaticCheckID) ||
		slices.ContainsFunc(plan.Checks, func(c changeplan.Check) bool { return agentgov.IsUICheck(c.Check) }) {
		return nil
	}
	rel := newUIInput(head.View, plan.Changes)
	if rel == "" {
		return nil
	}
	for _, trusted := range []*project.Snapshot{prior, target} {
		if trusted != nil && containsUI(trusted.View) {
			return nil
		}
	}
	if prior == nil && baseSHA != "" {
		// The base policy may be absent or unreadable while its tree is intact.
		if base, err := store.Tree(baseSHA); err == nil && containsUI(base) {
			return nil
		}
	}
	prepare := "waypost prepare --apply"
	if isUIComponent(rel) {
		// Source-only projects may not yet have a discoverable package.
		prepare += " --ui on"
	}
	return &CheckResult{
		ID: "ui-unwired", Command: "waypost verify (built-in)", Lane: "full", DefinitionSource: "head",
		SelectionReason: "new UI without a configured static check",
		Required:        true, Status: StatusFail, ExitCode: 1,
		Reason: fmt.Sprintf("New UI in %q has no waypost-ui check. Run %s or opt out with disable_checks: [ui-static] in .waypost.yaml.", rel, prepare),
	}
}

func newUIInput(head *repoview.View, changes []changeplan.Ownership) string {
	var manifests []string
	composition, filmPage := agentgov.CompositionScope(head), agentgov.HTMLCompositionScope(head)
	for _, change := range changes {
		rel := change.Path
		if !head.Files[rel].Regular() || !uiProjectPath(rel) {
			continue
		}
		if path.Base(rel) == "package.json" {
			manifests = append(manifests, rel)
		} else if change.Status != "M" && (rel == "index.html" && !filmPage(rel) || isUIContract(rel) || isUIComponent(rel) && !composition(rel)) {
			return rel
		}
	}
	if len(manifests) == 0 {
		return ""
	}
	current := uiManifests(head, manifests)
	for _, rel := range manifests {
		if current[rel] {
			return rel
		}
	}
	return ""
}

// Evidence is broader than the signals for new UI. Templates, stylesheets and
// nested pages show that a project had an interface before Waypost could wire it.
// Components and styles of a video composition do not, nor do HyperFrames pages.
func containsUI(view *repoview.View) bool {
	var manifests []string
	composition, filmPage := agentgov.CompositionScope(view), agentgov.HTMLCompositionScope(view)
	for rel, file := range view.Files {
		if !file.Regular() || !uiProjectPath(rel) {
			continue
		}
		if path.Base(rel) == "package.json" {
			manifests = append(manifests, rel)
			continue
		}
		switch path.Ext(rel) {
		case ".astro":
			return true
		case ".html":
			if !filmPage(rel) {
				return true
			}
		case ".css", ".scss", ".sass", ".less":
			if !composition(rel) {
				return true
			}
		}
		if isUIContract(rel) || isUIComponent(rel) && !composition(rel) {
			return true
		}
	}
	return len(uiManifests(view, manifests)) > 0
}

// Restrict discovery to the given manifests so the result names the file that
// introduced UI and excludes documentation and fixtures.
func uiManifests(view *repoview.View, paths []string) map[string]bool {
	found := make(map[string]bool)
	for _, pkg := range agentgov.UIPackagesIn(view, slices.Sorted(slices.Values(paths))) {
		found[path.Join(pkg.Dir, "package.json")] = true
	}
	return found
}

func isUIContract(rel string) bool {
	return rel == agentgov.UIContractPath || strings.HasSuffix(rel, "/"+agentgov.UIContractPath)
}

func isUIComponent(rel string) bool {
	switch path.Ext(rel) {
	case ".tsx", ".jsx", ".svelte", ".vue":
		return project.ProductionFile(rel) && !strings.Contains(path.Base(rel), ".stories.")
	}
	return false
}

func uiProjectPath(rel string) bool {
	for _, dir := range strings.Split(path.Dir(rel), "/") {
		if dir != "." && strings.HasPrefix(dir, ".") {
			return false
		}
		switch dir {
		case "node_modules", "dist", "build", "vendor", "coverage", "target":
			return false
		case "doc", "docs", "test", "tests", "__tests__", "testdata", "fixtures", "__fixtures__", "examples":
			return false
		}
	}
	return true
}
