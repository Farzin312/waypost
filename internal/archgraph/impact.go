package archgraph

import (
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/compmap"
)

// ComputeBlastRadius walks file-level AND component-level reverse import edges from changedFiles.
func (r *Report) ComputeBlastRadius(changedFiles []string) BlastRadius {
	revFiles := make(map[string][]string)
	revPackages := make(map[string][]string)
	for _, imp := range r.rawImports {
		if imp.TargetPackageDir != "" {
			dir := imp.TargetPackageDir
			revPackages[dir] = append(revPackages[dir], imp.File)
		} else {
			revFiles[imp.TargetFile] = append(revFiles[imp.TargetFile], imp.File)
		}
	}
	importersOf := func(file string) []string {
		if strings.EqualFold(path.Ext(file), ".go") {
			return slices.Concat(revPackages[path.Dir(file)], revFiles[file])
		}
		return revFiles[file]
	}

	changedSet := make(map[string]bool, len(changedFiles))
	directImporters := make(map[string]bool)
	directComps := make(map[string]bool)
	var queue []string

	for _, f := range changedFiles {
		norm := strings.TrimPrefix(filepath.ToSlash(f), "./")
		changedSet[norm] = true
	}
	for f := range changedSet {
		queue = append(queue, f)
		if owner := r.fileOwner[f]; owner != "" {
			directComps[owner] = true
		}
		for _, impFile := range importersOf(f) {
			if !changedSet[impFile] {
				directImporters[impFile] = true
			}
		}
	}

	visitedFiles := make(map[string]bool, len(changedSet))
	for f := range changedSet {
		visitedFiles[f] = true
	}
	transitiveFiles := make(map[string]bool)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, nxt := range importersOf(cur) {
			if !visitedFiles[nxt] {
				visitedFiles[nxt] = true
				transitiveFiles[nxt] = true
				queue = append(queue, nxt)
			}
		}
	}

	// Component-level transitive reverse dependents.
	visitedComps := make(map[string]bool, len(directComps))
	compQueue := make([]string, 0, len(directComps))
	for c := range directComps {
		visitedComps[c] = true
		compQueue = append(compQueue, c)
	}
	transComps := make(map[string]bool)
	for len(compQueue) > 0 {
		cur := compQueue[0]
		compQueue = compQueue[1:]
		for _, depBy := range r.revCompAdj[cur] {
			if !visitedComps[depBy] {
				visitedComps[depBy] = true
				transComps[depBy] = true
				compQueue = append(compQueue, depBy)
			}
		}
	}

	return BlastRadius{
		ChangedFiles:         mapKeysSorted(changedSet),
		DirectImporters:      mapKeysSorted(directImporters),
		TransitiveFiles:      mapKeysSorted(transitiveFiles),
		DirectComponents:     mapKeysSorted(directComps),
		TransitiveDependents: mapKeysSorted(transComps),
	}
}

// primaryOwnerOf picks the single most-specific owning component for a source file
// (preferring specific subsystem roots over root "." catch-all "**").
func primaryOwnerOf(cm *compmap.Map, relFile string) string {
	return cm.PrimaryOwner(relFile)
}

func classifyCriticality(fanIn, fanOut int) string {
	switch {
	case fanIn >= 4:
		return "hub"
	case fanIn == 0 && fanOut > 0:
		return "entrypoint"
	case fanIn > 0 && fanOut == 0:
		return "leaf"
	case fanIn == 0 && fanOut == 0:
		return "isolated"
	default:
		return "standard"
	}
}
