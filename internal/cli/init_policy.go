package cli

import (
	"fmt"
	"slices"
	"time"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/archgraph"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/guard"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/repowrite"
)

func (p *initPlan) seedPolicy() {
	p.cfg.Policy.TrustPaths = []string{".agents", ".agents/**", ".claude", ".claude/**"}
	p.hasUI = p.uiMode != "off" && (p.uiMode == "on" || len(p.uiPackages) > 0 || p.chosen == "app-ui")
	if p.hasUI {
		p.cfg.Policy.TrustPaths = append(p.cfg.Policy.TrustPaths, agentgov.UIContractPath, "**/"+agentgov.UIContractPath,
			agentgov.UIBaselinePath, "**/"+agentgov.UIBaselinePath)
	}
	migrationPaths := guard.DetectedMigrationPaths(p.view)
	p.cfg.Policy.TrustPaths = append(p.cfg.Policy.TrustPaths, migrationPaths...)
	p.cfg.Policy.TrustPaths = append(p.cfg.Policy.TrustPaths, deployTrustPaths(p.view)...)
	p.cfg.GuardPolicy, p.guardReport = initGuardPolicy(p.view, p.guardMode, migrationPaths)
	if p.agentsMode == "auto" || p.agentsMode == "ratchet" {
		p.inventory = agentgov.Scan(p.view)
	}
	if p.agentsMode == "auto" {
		p.agentsMode = "enforce"
		if p.inventory.HasInventory() {
			p.agentsMode = "warn"
		}
	}
	if p.agentsMode != "off" {
		p.cfg.AgentsPolicy = &config.AgentsPolicyConfig{Mode: p.agentsMode}
	}
}

// seedComponents takes the inferred components, or translates legacy `.bounds/`
// when --from-bounds is set.
func (p *initPlan) seedComponents() error {
	if p.fromBounds {
		bm, err := archgraph.MigrateFromBounds(p.absDir)
		if err != nil {
			return err
		}
		p.cfg.Components = append(p.cfg.Components, bm.Components...)
		p.cfg.Boundaries = bm.Boundaries
		p.boundsCount = bm.Subsystems
		p.warnings = bm.Warnings
	} else {
		for _, c := range p.inferred.Components {
			if c.Provenance == compmap.ProvenanceToolObserved {
				p.boundsCount++
				continue
			}
			p.cfg.Components = append(p.cfg.Components, config.ComponentConfig{
				ID:          c.ID,
				Root:        c.Root,
				Kind:        c.Kind,
				Language:    c.Language,
				Description: c.Description,
				DependsOn:   c.DependsOn,
				Entrypoints: c.Entrypoints,
				Paths:       c.Paths,
			})
		}
	}
	return nil
}

func (p *initPlan) seedChecks() error {
	var err error
	p.cfg.Checks, err = agentgov.StarterChecks(p.view, p.inferred)
	if err != nil {
		return err
	}
	if p.uiMode == "off" {
		p.cfg.DisableChecks = append(p.cfg.DisableChecks, agentgov.UIStaticCheckID)
	} else if p.hasUI {
		p.cfg.Checks = append(p.cfg.Checks, agentgov.RootUIStaticCheck())
	}
	if p.chosen == "app-ts" || p.chosen == "app-ui" {
		for _, id := range []string{"ts-typecheck", "ts-test"} {
			if !slices.ContainsFunc(p.cfg.Checks, func(c config.Check) bool { return c.ID == id }) {
				p.cfg.DisableChecks = append(p.cfg.DisableChecks, id)
			}
		}
	}
	return nil
}

func (p *initPlan) seedBoundaries() error {
	if err := completeStarterOwnership(p.view, &p.cfg); err != nil {
		return err
	}
	baseline, warning, err := starterBoundaries(p.view, &p.cfg)
	if err != nil {
		return err
	}
	p.baseline = baseline
	if warning != "" {
		p.warnings = append(p.warnings, warning)
	}
	return nil
}

// baselines records existing findings for every policy that starts as a ratchet.
func (p *initPlan) baselines(resolved *config.ResolvedConfig) ([]repowrite.Mutation, error) {
	var mutations []repowrite.Mutation
	if p.baseline != nil {
		rel := config.DefaultBaselinePath
		old, err := repowrite.Read(p.absDir, rel)
		if err != nil {
			return nil, err
		}
		if old != nil && !p.force {
			return nil, fmt.Errorf("%s already exists (use --force to overwrite)", rel)
		}
		mutations = append(mutations, repowrite.Mutation{Path: rel, Old: old, New: p.baseline})
	}
	if p.agentsMode == "ratchet" {
		rel := resolved.Effective.AgentsPolicy.Baseline
		old, err := repowrite.Read(p.absDir, rel)
		if err != nil {
			return nil, err
		}
		if old != nil && !p.force {
			return nil, fmt.Errorf("%s already exists (use --force to reinitialize policy)", rel)
		}
		cm, err := compmap.BuildWithOptions(p.absDir, &resolved.Effective, nil, compmap.BuildOptions{View: p.view})
		if err != nil {
			return nil, err
		}
		data, err := writeAgentsBaseline(p.view, &resolved.Effective, p.inventory.Evaluate(&resolved.Effective, cm, time.Now().UTC(), nil), old, rel)
		if err != nil {
			return nil, err
		}
		mutations = append(mutations, repowrite.Mutation{Path: rel, Old: old, New: data})
	}
	if guardPolicy := p.cfg.GuardPolicy.Defaults(); guardPolicy.Mode == "ratchet" {
		if p.view.Files[guardPolicy.Baseline].Path != "" && !p.force {
			return nil, fmt.Errorf("%s already exists (use --force to reinitialize policy)", guardPolicy.Baseline)
		}
		mutation, err := guardBaselineMutation(p.view, guardPolicy.Baseline, p.guardReport)
		if err != nil {
			return nil, err
		}
		mutations = append(mutations, mutation)
	}
	return mutations, nil
}

func completeStarterOwnership(view *repoview.View, cfg *config.Config) error {
	cm, err := compmap.BuildWithOptions(view.Repo, cfg, nil, compmap.BuildOptions{View: view})
	if err != nil {
		return err
	}
	for rel, file := range view.Files {
		if !file.Regular() || archgraph.UnownedSource(cm, rel) == "" || len(cm.OwnersOf(rel)) != 0 {
			continue
		}
		id := "source"
		for n := 2; slices.ContainsFunc(cfg.Components, func(c config.ComponentConfig) bool { return c.ID == id }); n++ {
			id = fmt.Sprintf("source-%d", n)
		}
		cfg.Components = append(cfg.Components, config.ComponentConfig{ID: id, Root: ".", Paths: []string{"**"}})
		break
	}
	return nil
}

func starterBoundaries(view *repoview.View, cfg *config.Config) ([]byte, string, error) {
	if len(cfg.Components) == 0 {
		return nil, "", nil
	}
	cm, err := compmap.BuildWithOptions(view.Repo, cfg, nil, compmap.BuildOptions{View: view})
	if err != nil {
		return nil, "", err
	}
	bounds := &config.BoundariesConfig{Enabled: config.BoolPtr(true), Mode: "enforce", NoCycles: config.BoolPtr(true), EnforceDeclaredDeps: config.BoolPtr(true)}
	report, err := archgraph.AnalyzeWithOptions(view.Repo, cm, bounds, archgraph.AnalyzeOptions{View: view})
	if err != nil {
		return nil, "", err
	}
	if len(report.ScanErrors) > 0 {
		return nil, "boundary scan incomplete: " + report.ScanErrors[0], nil
	}
	if report.FilesScanned == 0 {
		return nil, "", nil
	}
	cfg.Boundaries = bounds
	if len(report.Violations) == 0 {
		return nil, "", nil
	}
	bounds.Mode = "ratchet"
	cfg.Policy.TrustPaths = append(cfg.Policy.TrustPaths, config.DefaultBaselinePath)
	raw, err := archgraph.EncodeBaseline(report.Violations)
	return raw, "", err
}
