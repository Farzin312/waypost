package agentgov

import (
	"crypto/sha256"
	"fmt"
	"path"
	"strings"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/repoview"
)

const (
	UIStaticCheckID = "ui-static"
	UIContractPath  = "ui/contract.v1.yaml"
	UIBaselinePath  = ".waypost-ui.baseline.json"
)

var uiStaticPaths = []string{
	"**/*.css", "**/*.scss", "**/*.ts", "**/*.tsx", "**/*.js", "**/*.jsx",
	"**/*.vue", "**/*.svelte", "**/*.html", "package.json", "ui/**", "tokens/**", "DESIGN.md", UIBaselinePath,
}

func UIChecks(view *repoview.View, packages []Package, force bool) (checks []config.Check, needsSetup bool) {
	rootPM := compmap.ViewPackageManager(view, ".", "")
	for _, pkg := range packages {
		dir := pkg.Dir
		check := config.Check{ID: UIStaticCheckID, Required: config.BoolPtr(true), Report: config.UIStaticReportPath,
			TimeoutSeconds: 120, Description: "Static UI contract verification"}
		prefix := ""
		if dir != "." {
			check.Workdir = dir
			prefix = dir + "/"
			hash := sha256.Sum256([]byte(dir))
			check.ID += fmt.Sprintf("-%x", hash[:5])
		}
		switch {
		case strings.TrimSpace(pkg.Scripts["waypost:ui"]) != "":
			check.RequiresBin = compmap.ViewPackageManager(view, dir, rootPM)
			check.Command = check.RequiresBin + " run waypost:ui"
		case view.Files[path.Join(dir, UIContractPath)].Regular():
			check.RequiresBin = "waypost-ui"
			check.Command = "waypost-ui static --dir . --contract " + UIContractPath
		case force:
			check.RequiresBin = "waypost-ui"
			check.Command = "waypost-ui static"
		default:
			needsSetup = true
			continue
		}
		for _, glob := range uiStaticPaths {
			check.Paths = append(check.Paths, prefix+glob)
		}
		checks = append(checks, check)
	}
	return checks, needsSetup
}

var uiChangeGlobs = compmap.CompileGlobs([]string{
	"**/*.tsx", "**/*.jsx", "**/*.css", "**/*.scss", "**/*.vue", "**/*.svelte", "**/*.html",
	"ui/**", "**/" + UIContractPath, "tokens/**", "DESIGN.md", UIBaselinePath, "**/" + UIBaselinePath,
})

func IsUICheck(c config.Check) bool {
	return c.ID == UIStaticCheckID || c.RequiresBin == "waypost-ui" || c.Report == config.UIStaticReportPath ||
		strings.HasPrefix(strings.TrimSpace(c.Command), "waypost-ui static")
}

func UIChanged(rel string) bool {
	return compmap.MatchCompiled(uiChangeGlobs, rel)
}

func RootUIStaticCheck() config.Check {
	return config.Check{
		ID: UIStaticCheckID, Required: config.BoolPtr(true), RequiresBin: "waypost-ui",
		Command: "waypost-ui static --dir . --contract " + UIContractPath,
		Report:  config.UIStaticReportPath, TimeoutSeconds: 120, Description: "Static UI contract verification",
		Paths: append([]string(nil), uiStaticPaths...),
	}
}
