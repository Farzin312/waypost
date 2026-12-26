package archgraph

import (
	"path/filepath"
	"sort"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
)

const maxSampleSitesPerEdge = 5

type edgeKey struct{ from, to string }

type edgeAcc struct {
	files   map[string]bool
	count   int
	samples []ImportSite
}

// ownedImport is an import that crosses from one component into another.
type ownedImport struct {
	RawImport
	from, to string
}

// Analyze scans source imports statically across TS/JS, Go, Python, and Rust, maps them
// onto Waypost components, detects cycles with file:line witnesses, and evaluates all
// declarative BoundariesConfig rules.
func Analyze(repoDir string, cm *compmap.Map, boundaries *config.BoundariesConfig) (*Report, error) {
	return AnalyzeWithOptions(repoDir, cm, boundaries, AnalyzeOptions{})
}

func AnalyzeWithOptions(repoDir string, cm *compmap.Map, boundaries *config.BoundariesConfig, opts AnalyzeOptions) (*Report, error) {
	report, err := AnalyzeLive(repoDir, cm, boundaries, opts)
	if err != nil || report.BoundariesMode != "ratchet" {
		return report, err
	}
	read := opts.BaselineReader
	if read == nil {
		read = func(relPath string) (*BaselineFile, error) { return LoadBaseline(repoDir, relPath) }
	}
	baseline, err := read(boundaries.BaselinePath())
	if err != nil {
		report.addBaselineError(boundaries.BaselinePath(), err)
	} else {
		EvaluateBoundariesWithBaseline(report, baseline)
	}
	return report, nil
}

// AnalyzeLive scans raw violations before comparing them to any baseline.
// Explicit baseline updates and trusted Git verification supply their own baseline.
func AnalyzeLive(repoDir string, cm *compmap.Map, boundaries *config.BoundariesConfig, opts AnalyzeOptions) (*Report, error) {
	absRepo, err := filepath.Abs(repoDir)
	if err != nil {
		return nil, err
	}

	var ignore []string
	if boundaries != nil {
		ignore = boundaries.IgnorePaths
	}
	scan, err := scanRepoImports(absRepo, cm, ignore, opts)
	if err != nil {
		return nil, err
	}

	files, rawImports := scan.files, scan.imports
	declaredDeps := make(map[string]map[string]bool, len(cm.Components))
	for _, c := range cm.Components {
		depSet := make(map[string]bool, len(c.DependsOn))
		for _, d := range c.DependsOn {
			depSet[d] = true
		}
		declaredDeps[c.ID] = depSet
	}

	fileOwner := make(map[string]string, len(files))
	fileCount := make(map[string]int, len(cm.Components))
	for f := range files {
		owner := primaryOwnerOf(cm, f)
		if owner != "" {
			fileOwner[f] = owner
			fileCount[owner]++
		}
	}

	edgeMap := make(map[edgeKey]*edgeAcc)
	obsDeps := make(map[string]map[string]bool)
	obsRev := make(map[string]map[string]bool)

	ownedImports := scan.ownedImports(fileOwner)
	for _, imp := range ownedImports {
		fromComp, toComp := imp.from, imp.to
		k := edgeKey{from: fromComp, to: toComp}
		acc := edgeMap[k]
		if acc == nil {
			acc = &edgeAcc{files: make(map[string]bool)}
			edgeMap[k] = acc
		}
		acc.files[imp.File] = true
		acc.count++
		if len(acc.samples) < maxSampleSitesPerEdge {
			acc.samples = append(acc.samples, ImportSite{
				File:             imp.File,
				Line:             imp.Line,
				Specifier:        imp.Specifier,
				TargetFile:       imp.TargetFile,
				TargetPackageDir: imp.TargetPackageDir,
			})
		}
		if obsDeps[fromComp] == nil {
			obsDeps[fromComp] = make(map[string]bool)
		}
		obsDeps[fromComp][toComp] = true
		if obsRev[toComp] == nil {
			obsRev[toComp] = make(map[string]bool)
		}
		obsRev[toComp][fromComp] = true
	}

	edges := make([]ComponentEdge, 0, len(edgeMap))
	edgeWitness := make(map[edgeKey]ImportSite, len(edgeMap))
	for k, acc := range edgeMap {
		decl := declaredDeps[k.from][k.to]
		edges = append(edges, ComponentEdge{
			From:        k.from,
			To:          k.to,
			FileCount:   len(acc.files),
			ImportCount: acc.count,
			Declared:    decl,
			SampleSites: acc.samples,
		})
		if len(acc.samples) > 0 {
			edgeWitness[k] = acc.samples[0]
		}
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		return edges[i].To < edges[j].To
	})

	// Build nodes and compute criticality/hubs.
	nodes := make([]NodeMetrics, 0, len(cm.Components))
	revCompAdj := make(map[string][]string, len(cm.Components))
	var hubs []string
	for _, c := range cm.Components {
		od := mapKeysSorted(obsDeps[c.ID])
		or := mapKeysSorted(obsRev[c.ID])
		revCompAdj[c.ID] = or
		var undecl []string
		for _, dep := range od {
			if !declaredDeps[c.ID][dep] {
				undecl = append(undecl, dep)
			}
		}
		fanIn := len(or)
		fanOut := len(od)
		crit := classifyCriticality(fanIn, fanOut)
		if crit == "hub" {
			hubs = append(hubs, c.ID)
		}
		nodes = append(nodes, NodeMetrics{
			ID:                 c.ID,
			Root:               c.Root,
			Kind:               c.Kind,
			Language:           c.Language,
			FileCount:          fileCount[c.ID],
			FanIn:              fanIn,
			FanOut:             fanOut,
			Criticality:        crit,
			ObservedDependsOn:  od,
			ObservedDependedBy: or,
			DeclaredDependsOn:  c.DependsOn,
			UndeclaredImports:  undecl,
		})
	}
	sort.Strings(hubs)

	// Detect live code import cycles with concrete file:line witnesses.
	cycles := detectObservedCycles(nodes, func(u, v string) (ImportSite, bool) {
		s, ok := edgeWitness[edgeKey{from: u, to: v}]
		return s, ok
	})

	mode := "off"
	severity := "warn"
	if boundaries.IsEnabled() {
		mode = boundaries.EffectiveMode()
		if mode != "warn" {
			severity = "error"
		}
	}

	var violations []Violation
	if boundaries.IsEnabled() {
		violations = boundaryCheck{
			boundaries: boundaries, severity: severity, scan: scan, cycles: cycles,
			imports: ownedImports, declaredDeps: declaredDeps, fileOwner: fileOwner,
		}.violations()
	}

	report := &Report{
		FilesScanned:   len(files),
		ImportsScanned: len(rawImports),
		BoundariesMode: mode,
		Nodes:          nodes,
		Edges:          edges,
		Cycles:         cycles,
		Violations:     violations,
		ScanErrors:     scan.errors,
		Hubs:           hubs,
		rawImports:     rawImports,
		fileOwner:      fileOwner,
		revCompAdj:     revCompAdj,
		packages:       scan.goPackages,
	}
	report.recordCoverage(cm, scan.unparsed)
	report.legacyInbound(cm)
	return report, nil
}

// ownedImports keeps the imports between two different components.
func (s scanResult) ownedImports(fileOwner map[string]string) []ownedImport {
	// A Go import targets every file in the package. Keep one edge per
	// owning component, with a concrete Go file as the witness.
	goOwners := make(map[string]map[string]string, len(s.goPackages))
	for dir, members := range s.goPackages {
		goOwners[dir] = make(map[string]string)
		for _, f := range members {
			owner := fileOwner[f]
			if owner != "" && goOwners[dir][owner] == "" {
				goOwners[dir][owner] = f
			}
		}
	}
	var ownedImports []ownedImport
	for _, imp := range s.imports {
		from := fileOwner[imp.File]
		if from == "" {
			continue
		}
		if imp.TargetPackageDir == "" {
			if to := fileOwner[imp.TargetFile]; to != "" && to != from {
				ownedImports = append(ownedImports, ownedImport{imp, from, to})
			}
		} else {
			for to, file := range goOwners[imp.TargetPackageDir] {
				if to != from {
					witness := imp
					witness.TargetFile = file
					ownedImports = append(ownedImports, ownedImport{witness, from, to})
				}
			}
		}
	}
	return ownedImports
}

func mapKeysSorted(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
