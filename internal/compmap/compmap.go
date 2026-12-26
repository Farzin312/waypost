package compmap

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/repoview"
)

// Provenance labels how a component or dependency edge was discovered.
const (
	ProvenanceDeclared     = "declared"
	ProvenanceInferred     = "inferred"
	ProvenanceToolObserved = "tool-observed"
)

// BuildOptions controls optional external provider execution during component map construction.
type BuildOptions struct {
	Context                 context.Context
	SkipInventoryOwnership  bool
	AllowProviders          bool
	AllowedProviderCommands map[string]string
	View                    *repoview.View
	AllowedFiles            map[string]bool // nil permits all static discovery inputs
}

// Component is one node in the repository's "what builds on what" map.
type Component struct {
	ID           string   `json:"id"`
	Root         string   `json:"root"`
	Kind         string   `json:"kind,omitempty"`
	Language     string   `json:"language,omitempty"`
	Description  string   `json:"description,omitempty"`
	DependsOn    []string `json:"depends_on,omitempty"`
	DependedBy   []string `json:"depended_by,omitempty"`
	Entrypoints  []string `json:"entrypoints,omitempty"`
	TrustPaths   []string `json:"trust_paths,omitempty"`
	Checks       []string `json:"checks,omitempty"`
	Paths        []string `json:"paths,omitempty"`
	ManifestFile string   `json:"manifest_file,omitempty"`
	Provenance   string   `json:"provenance"` // declared | inferred | tool-observed

	Lifecycle *config.ComponentLifecycle `json:"lifecycle,omitempty"`
}

// ProviderStatus records whether an external graph provider ran or why it did not.
type ProviderStatus struct {
	ID         string `json:"id"`
	Tool       string `json:"tool"`
	Authorized bool   `json:"authorized"`
	Executed   bool   `json:"executed"`
	Note       string `json:"note"`
}

// Map is the complete component map and ecosystem inventory for a repository.
// DiscoveryError describes a present manifest that could not be read or parsed.
type DiscoveryError struct {
	Path string
	Err  error
}

func (e DiscoveryError) Error() string { return fmt.Sprintf("manifest %s: %v", e.Path, e.Err) }

type Map struct {
	DiscoveryErrors  []DiscoveryError      `json:"-"`
	PinInputs        map[string][]string   `json:"-"`
	Components       []Component           `json:"components"`
	Pins             []config.CrossRepoPin `json:"pins,omitempty"`
	Ecosystem        EcosystemInfo         `json:"ecosystem"`
	UnmappedPaths    []string              `json:"unmapped_paths,omitempty"`
	CoverageGaps     []string              `json:"coverage_gaps,omitempty"`
	ownerCache       *sync.Map
	ownerPaths       [][]Glob
	ProviderStatuses []ProviderStatus `json:"provider_statuses,omitempty"`
}

var skipDirs = map[string]bool{
	".git":             true,
	"node_modules":     true,
	"vendor":           true,
	".next":            true,
	".expo":            true,
	"dist":             true,
	"build":            true,
	"Binaries":         true,
	"Intermediate":     true,
	"Saved":            true,
	"DerivedDataCache": true,
	".venv":            true,
	"__pycache__":      true,
	"target":           true,
}

// Build constructs a Component Map with safe defaults (providers disabled).
func Build(repoDir string, cfg *config.Config, trackedFiles []string) (*Map, error) {
	return BuildWithOptions(repoDir, cfg, trackedFiles, BuildOptions{})
}

// BuildWithOptions constructs a Component Map by combining:
// 1. Safe static manifest inference (zero code execution),
// 2. Native read-only `.bounds/manifests/*.yaml` subsystem graphs when present (tool-observed),
// 3. Declared components & pins from effective .waypost.yaml (authoritative overlay),
// 4. Optional authorized external providers ONLY when opts.AllowProviders is true,
// 5. Reverse-dependency graph ("what builds on what"), cycle detection, ecosystem scan, and coverage audit.
func BuildWithOptions(repoDir string, cfg *config.Config, trackedFiles []string, opts BuildOptions) (*Map, error) {
	absRepo, err := filepath.Abs(repoDir)
	if err != nil {
		return nil, err
	}

	byID := make(map[string]Component)
	byRoot := make(map[string]string)
	read := func(rel string, max int) ([]byte, error) {
		return ReadBoundedRegularFile(absRepo, filepath.Join(absRepo, rel), max)
	}
	if opts.View != nil {
		opts.AllowedFiles = opts.View.Inventory()
		read = opts.View.Read
	}
	var discoveryErrors []DiscoveryError
	inferred, gaps, err := inferManifests(absRepo, opts.AllowedFiles, opts.View, read, &discoveryErrors)
	if err != nil {
		return nil, err
	}
	var eco EcosystemInfo
	if opts.View != nil {
		eco = inspectViewEcosystem(opts.View)
	} else {
		eco = inspectEcosystem(absRepo)
	}
	for _, c := range inferred {
		byID[c.ID] = c
		byRoot[normalizeRoot(c.Root)] = c.ID
	}

	// Merge static legacy subsystem declarations.
	if project, err := loadBoundsProject(absRepo, opts.AllowedFiles, func(_, full string, limit int) ([]byte, error) {
		rel, err := filepath.Rel(absRepo, full)
		if err != nil {
			return nil, err
		}
		return read(filepath.ToSlash(rel), limit)
	}); err == nil {
		gaps = append(gaps, project.Warnings...)
		discoveryErrors = append(discoveryErrors, project.Errors...)
		for _, subsystem := range project.Subsystems {
			c := subsystem.Component
			byID[c.ID] = c
			byRoot[normalizeRoot(c.Root)] = c.ID
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		var diagnostic DiscoveryError
		if !errors.As(err, &diagnostic) {
			diagnostic = DiscoveryError{".bounds/root.yaml", err}
		}
		discoveryErrors = append(discoveryErrors, diagnostic)
	}
	for _, diagnostic := range discoveryErrors {
		gaps = append(gaps, diagnostic.Error())
	}

	// Overlay declared components (declared metadata wins over inferred/tool-observed).
	if cfg != nil {
		gaps = append(gaps, cfg.CoverageGaps...)
		for _, dc := range cfg.Components {
			normRoot := normalizeRoot(dc.Root)
			comp := Component{
				ID:          dc.ID,
				Root:        normRoot,
				Kind:        dc.Kind,
				Language:    dc.Language,
				Description: dc.Description,
				DependsOn:   uniqueSorted(dc.DependsOn),
				Entrypoints: uniqueSorted(dc.Entrypoints),
				TrustPaths:  uniqueSorted(dc.TrustPaths),
				Checks:      uniqueSorted(dc.Checks),
				Paths:       dc.Paths,
				Provenance:  ProvenanceDeclared,
				Lifecycle:   dc.Lifecycle,
			}
			if prevID, ok := byRoot[normRoot]; ok && prevID != dc.ID {
				prev := byID[prevID]
				if comp.ManifestFile == "" {
					comp.ManifestFile = prev.ManifestFile
				}
				if comp.Language == "" {
					comp.Language = prev.Language
				}
				if len(comp.Entrypoints) == 0 {
					comp.Entrypoints = prev.Entrypoints
				}
				delete(byID, prevID)
				delete(byRoot, normRoot)
			} else if prev, ok := byID[dc.ID]; ok {
				if comp.ManifestFile == "" {
					comp.ManifestFile = prev.ManifestFile
				}
				if comp.Language == "" {
					comp.Language = prev.Language
				}
				if len(comp.Entrypoints) == 0 {
					comp.Entrypoints = prev.Entrypoints
				}
				if dc.DependsOn == nil {
					comp.DependsOn = prev.DependsOn
				}
			}
			if len(comp.Paths) == 0 {
				comp.Paths = defaultPathsForRoot(normRoot)
			}
			byID[comp.ID] = comp
		}
	}

	// Optional external providers (ONLY when authorized AND explicitly allowed).
	var provStatuses []ProviderStatus
	if cfg != nil {
		for _, p := range cfg.Providers {
			ps := runProviderIfAuthorized(absRepo, p, opts, byID)
			provStatuses = append(provStatuses, ps)
		}
	}

	// Compute reverse dependencies ("what builds on this").
	rev := make(map[string][]string)
	for _, c := range byID {
		for _, dep := range c.DependsOn {
			rev[dep] = append(rev[dep], c.ID)
		}
	}
	comps := make([]Component, 0, len(byID))
	for _, c := range byID {
		c.DependsOn = uniqueSorted(c.DependsOn)
		c.DependedBy = uniqueSorted(rev[c.ID])
		comps = append(comps, c)
	}
	sort.Slice(comps, func(i, j int) bool { return comps[i].ID < comps[j].ID })

	// Detect cycles in component dependency graph and report transparently.
	gaps = append(gaps, detectComponentCycles(comps)...)
	if len(eco.DuplicateSkillPaths) > 0 {
		gaps = append(gaps, fmt.Sprintf("duplicate non-symlink skill directories found in .claude/skills/ (%d paths) alongside .agents/skills/; consolidate to a single source of truth", len(eco.DuplicateSkillPaths)))
	}

	m := &Map{
		Components:       comps,
		DiscoveryErrors:  discoveryErrors,
		ownerCache:       new(sync.Map),
		ownerPaths:       make([][]Glob, len(comps)),
		Ecosystem:        eco,
		CoverageGaps:     uniqueSorted(gaps),
		ProviderStatuses: provStatuses,
	}
	for i, c := range comps {
		m.ownerPaths[i] = CompileGlobs(c.Paths)
	}
	if cfg != nil {
		m.Pins = append([]config.CrossRepoPin(nil), cfg.Pins...)
	}

	if len(trackedFiles) > 0 {
		for _, f := range trackedFiles {
			if len(m.OwnersOf(f)) == 0 {
				m.UnmappedPaths = append(m.UnmappedPaths, f)
			}
		}
		sort.Strings(m.UnmappedPaths)
	}
	if len(comps) == 0 {
		m.CoverageGaps = uniqueSorted(append(m.CoverageGaps,
			"no components inferred or declared; declare components in .waypost.yaml for path-scoped context and verification"))
	}

	return m, nil
}

func uniqueSorted(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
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
