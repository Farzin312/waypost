package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/guard"
	"github.com/Farzin312/waypost/internal/lockfile"
	"github.com/Farzin312/waypost/internal/presets"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/repowrite"
	"github.com/Farzin312/waypost/internal/syncer"
	"github.com/Farzin312/waypost/internal/version"
)

const (
	agentsBeginMarker = "<!-- waypost:begin -->"
	agentsEndMarker   = "<!-- waypost:end -->"
)

// initOptions are the init flags as given.
type initOptions struct {
	dir, preset, agentsMode, guardMode, uiMode                    string
	offline, story, fromBounds, claudeMD, ci, noDependabot, force bool
}

// initPlan is everything init decides before it writes a file.
type initPlan struct {
	initOptions
	absDir     string
	view       *repoview.View
	inferred   *compmap.Map
	uiPackages []agentgov.Package
	chosen     string // preset name
	cfg        config.Config
	hasUI      bool

	inventory   *agentgov.Inventory
	guardReport guard.Report
	boundsCount int
	baseline    []byte
	ciFiles     []repowrite.Mutation
	dependabot  bool
	warnings    []string
}

func parseInitOptions(args []string, stdout io.Writer) (initOptions, error) {
	var o initOptions
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.StringVar(&o.dir, "dir", ".", "repository root directory")
	fs.StringVar(&o.preset, "preset", "auto", "preset: auto, base, app-ts, app-ui, or polyglot-native")
	fs.StringVar(&o.agentsMode, "agents-policy", "auto", "agent governance: auto, off, warn, ratchet, or enforce")
	fs.StringVar(&o.guardMode, "guard-policy", "auto", "repository guards: auto, off, warn, ratchet, or enforce")
	fs.BoolVar(&o.offline, "offline", false, "disable automatic tool installation")
	fs.BoolVar(&o.story, "story", false, "include a story brief")
	fs.StringVar(&o.uiMode, "ui", "auto", "UI check wiring: auto, off, or on")
	fs.BoolVar(&o.fromBounds, "from-bounds", false, "migrate legacy .bounds/ manifests and rules natively into .waypost.yaml")
	fs.BoolVar(&o.claudeMD, "claude-md", false, "also create a minimal CLAUDE.md pointer to AGENTS.md if absent")
	fs.BoolVar(&o.ci, "ci", false, "generate a GitHub Actions workflow and Dependabot configuration")
	fs.BoolVar(&o.noDependabot, "no-dependabot", false, "skip generating Dependabot configuration with --ci")
	fs.BoolVar(&o.force, "force", false, "overwrite existing Waypost configuration and generated CI files")
	if err := parseCommandFlags(fs, args, stdout); err != nil {
		return o, err
	}

	if fs.NArg() != 0 || !slices.Contains([]string{"auto", "off", "warn", "ratchet", "enforce"}, o.agentsMode) ||
		!slices.Contains([]string{"auto", "off", "warn", "ratchet", "enforce"}, o.guardMode) ||
		!slices.Contains([]string{"auto", "off", "on"}, o.uiMode) {
		return o, errors.New("invalid init arguments")
	}
	return o, nil
}

func runInit(args []string, stdout io.Writer) error {
	options, err := parseInitOptions(args, stdout)
	if err != nil {
		return err
	}
	p := &initPlan{initOptions: options}
	if err := checkPreparationRoot(p.dir); err != nil {
		return err
	}
	if p.ci {
		if err := checkCIRoot(p.dir); err != nil {
			return err
		}
	}
	p.absDir, err = filepath.Abs(p.dir)
	if err != nil {
		return err
	}
	tx, close, err := repowrite.Acquire(p.absDir)
	if err != nil {
		return err
	}
	defer close()
	oldConfig, err := repowrite.Read(p.absDir, config.ConfigFileName)
	if err != nil {
		return err
	}
	if !p.force && oldConfig != nil {
		return fmt.Errorf("%s already exists (use --force to overwrite)", filepath.Join(p.absDir, config.ConfigFileName))
	}
	oldLock, err := repowrite.Read(p.absDir, lockfile.LockFileName)
	if err != nil {
		return err
	}

	if err := p.inspect(); err != nil {
		return err
	}
	p.seedPolicy()
	if err := p.seedComponents(); err != nil {
		return err
	}
	if err := p.seedChecks(); err != nil {
		return err
	}
	if !p.fromBounds {
		if err := p.seedBoundaries(); err != nil {
			return err
		}
	}
	if p.ci {
		if err := p.planCI(); err != nil {
			return err
		}
	}

	raw, err := syncer.StarterPolicy(&p.cfg)
	if err != nil {
		return err
	}
	resolved, err := config.Load(p.absDir, config.LoadOptions{Mode: "ci", HasRootBytes: true, OverrideRootRaw: raw})
	if err != nil {
		return err
	}
	lockBytes, err := lockfile.Marshal(lockfile.Generate(resolved))
	if err != nil {
		return err
	}
	_, lockDigest, err := lockfile.ParseBytes(lockBytes)
	if err != nil {
		return err
	}
	mutations := []repowrite.Mutation{
		{Path: config.ConfigFileName, Old: oldConfig, New: raw},
		{Path: lockfile.LockFileName, Old: oldLock, New: lockBytes},
	}
	baselines, err := p.baselines(resolved)
	if err != nil {
		return err
	}
	mutations = append(mutations, baselines...)
	if p.story && !p.hasUI {
		if err := addBrief(p.absDir, &mutations, storyPath, storyBrief); err != nil {
			return err
		}
	}
	agentsUpdated, pointers, err := planAgentsPointer(p.absDir, !p.force)
	if err != nil {
		return err
	}
	mutations = append(mutations, p.ciFiles...)
	mutations = append(mutations, pointers...)
	if err := tx.Commit(mutations...); err != nil {
		return err
	}
	claudeNote := ""
	if p.claudeMD {
		if claudeNote, err = writeClaudePointer(p.absDir); err != nil {
			return err
		}
	}
	p.finish(stdout, lockDigest, agentsUpdated, claudeNote)
	return nil
}

// inspect infers manifests and the ecosystem without running any repo code, and
// chooses the preset.
func (p *initPlan) inspect() error {
	var err error
	p.view, err = repoview.Working(p.absDir)
	if err != nil {
		return err
	}
	p.inferred, err = compmap.BuildWithOptions(p.absDir, nil, nil, compmap.BuildOptions{View: p.view})
	if err != nil {
		return err
	}

	p.uiPackages = agentgov.UIPackages(p.view)
	p.chosen = p.preset
	if p.chosen == "" || p.chosen == "auto" {
		p.chosen = choosePreset(p.view, p.inferred)
		if p.chosen != "polyglot-native" && p.uiMode != "off" && (p.uiMode == "on" || len(p.uiPackages) != 0) {
			p.chosen = "app-ui"
		}
	}
	pRef, err := presets.Resolve("builtin:" + p.chosen)
	if err != nil {
		return err
	}

	repoName := filepath.Base(p.absDir)
	p.cfg = config.Config{
		SchemaVersion: version.SchemaVersion,
		Name:          repoName,
		Extends:       pRef.Ref,
	}
	return nil
}

func (p *initPlan) planCI() error {
	workflow, err := repowrite.Read(p.absDir, starterWorkflowPath)
	if err != nil {
		return err
	}
	if workflow == nil || p.force {
		p.ciFiles = append(p.ciFiles, repowrite.Mutation{Path: starterWorkflowPath, Old: workflow, New: starterWorkflow(p.view, p.cfg.Checks)})
	}
	if !p.noDependabot {
		p.dependabot, err = shouldWriteDependabot(p.absDir, p.force)
		if err != nil {
			return err
		}
		if p.dependabot {
			var old []byte
			if p.force {
				old, err = repowrite.Read(p.absDir, starterDependabotPath)
				if err != nil {
					return err
				}
			}
			data, err := starterDependabot(p.view)
			if err != nil {
				return err
			}
			p.ciFiles = append(p.ciFiles, repowrite.Mutation{Path: starterDependabotPath, Old: old, New: data})
		}
	}
	return nil
}

// writeClaudePointer never replaces a CLAUDE.md that is already there.
func writeClaudePointer(absDir string) (string, error) {
	claudePath := filepath.Join(absDir, "CLAUDE.md")
	if _, err := os.Lstat(claudePath); !errors.Is(err, os.ErrNotExist) {
		return "preserved existing CLAUDE.md", nil
	}
	f, err := os.OpenFile(claudePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", err
	}
	_, wErr := f.WriteString("@AGENTS.md\n")
	cErr := f.Close()
	if wErr != nil {
		return "", wErr
	}
	if cErr != nil {
		return "", cErr
	}
	return "created (@AGENTS.md)", nil
}

// finish sets up the UI contract and prints what init did.
func (p *initPlan) finish(stdout io.Writer, lockDigest, agentsUpdated, claudeNote string) {
	fmt.Fprintf(stdout, "Initialized waypost in %s\n", p.absDir)
	fmt.Fprintln(stdout, "  Before building, run waypost prepare to review the project plan and test the riskiest assumption.")
	for _, finding := range p.guardReport.Findings {
		if finding.Code == guard.ScanSkipped {
			fmt.Fprintf(stdout, "WARN [%s] %s: %s\n", finding.Code, safeText(finding.Path, true), safeText(finding.Message, true))
		}
	}
	fmt.Fprintf(stdout, "  preset:     %s\n", p.cfg.Extends)
	fmt.Fprintf(stdout, "  components: %d declared", len(p.cfg.Components))
	if p.fromBounds {
		fmt.Fprintf(stdout, " (migrated %d subsystems + native boundaries from legacy .bounds/)", p.boundsCount)
	} else if p.boundsCount > 0 {
		fmt.Fprintf(stdout, " (+ %d legacy .bounds subsystems detected; run with --from-bounds to migrate natively)", p.boundsCount)
	}
	fmt.Fprintln(stdout)
	fmt.Fprintf(stdout, "  config:     %s\n", config.ConfigFileName)
	fmt.Fprintf(stdout, "  lockfile:   %s (sha256: %s)\n", lockfile.LockFileName, shortHash(lockDigest))
	fmt.Fprintf(stdout, "  AGENTS.md:  %s\n", agentsUpdated)
	if p.cfg.Boundaries.IsEnabled() {
		fmt.Fprintf(stdout, "  boundaries: %s\n", p.cfg.Boundaries.EffectiveMode())
	}
	if p.cfg.AgentsPolicy != nil {
		fmt.Fprintf(stdout, "  agent governance: %s\n", p.cfg.AgentsPolicy.Mode)
	}
	if p.cfg.GuardPolicy != nil {
		fmt.Fprintf(stdout, "  guard policy: %s\n", p.cfg.GuardPolicy.Mode)
	}
	if p.hasUI {
		if warning := scaffoldUI(p.absDir, p.offline, p.story); warning != "" {
			p.warnings = append(p.warnings, warning)
		}
	}
	if p.ci {
		fmt.Fprintf(stdout, "  workflow:   %s\n", starterWorkflowPath)
	}
	if p.dependabot {
		fmt.Fprintf(stdout, "  dependabot: %s\n", starterDependabotPath)
	}
	for _, warning := range p.warnings {
		fmt.Fprintf(stdout, "  Warning: %s\n", warning)
	}
	if claudeNote != "" {
		fmt.Fprintf(stdout, "  CLAUDE.md:  %s\n", claudeNote)
	}
}
