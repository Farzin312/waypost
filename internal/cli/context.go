package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/archgraph"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/decisions"
	"github.com/Farzin312/waypost/internal/lockfile"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/syncer"
	"github.com/Farzin312/waypost/internal/version"
)

// ContextOutput is the versioned JSON payload emitted by `waypost context`.
type ContextOutput struct {
	Snapshot           repoview.Identity        `json:"snapshot"`
	SchemaVersion      string                   `json:"schema_version"`
	ResolverVersion    string                   `json:"resolver_version"`
	CLIVersion         string                   `json:"cli_version"`
	Configured         bool                     `json:"configured"`
	RepoName           string                   `json:"repo_name"`
	Extends            string                   `json:"extends,omitempty"`
	Chain              []config.InheritanceStep `json:"chain,omitempty"`
	PolicyDigest       string                   `json:"policy_digest,omitempty"`
	Lock               *lockfile.VerifyResult   `json:"lock,omitempty"`
	Rules              []config.Rule            `json:"rules,omitempty"`
	Decisions          []decisions.Record       `json:"decisions,omitempty"`
	DecisionsOmitted   int                      `json:"decisions_omitted,omitempty"`
	Retirements        []retirementNote         `json:"retirements,omitempty"`
	RetirementsOmitted int                      `json:"retirements_omitted,omitempty"`
	Components         []compmap.Component      `json:"components"`
	Pins               []config.CrossRepoPin    `json:"pins,omitempty"`
	Checks             []config.Check           `json:"checks,omitempty"`
	Skills             []config.SkillRef        `json:"skills,omitempty"`
	Ecosystem          compmap.EcosystemInfo    `json:"ecosystem"`
	Governance         *governanceContext       `json:"agent_governance,omitempty"`
	Architecture       *ContextArchitecture     `json:"architecture,omitempty"`
	ProviderStatuses   []compmap.ProviderStatus `json:"provider_statuses,omitempty"`
	UnmappedPaths      []string                 `json:"unmapped_paths,omitempty"`
	UnmappedTruncated  int                      `json:"unmapped_truncated,omitempty"`
	CoverageGaps       []string                 `json:"coverage_gaps,omitempty"`
	SyncDrift          []syncer.Item            `json:"sync_drift,omitempty"`
}

type ContextArchitecture struct {
	FilesScanned          int                    `json:"files_scanned"`
	ImportsScanned        int                    `json:"imports_scanned"`
	ObservedEdges         int                    `json:"observed_edges"`
	BoundariesMode        string                 `json:"boundaries_mode"`
	Hubs                  []string               `json:"hubs,omitempty"`
	CycleCount            int                    `json:"cycle_count"`
	ViolationCount        int                    `json:"violation_count"`
	GrandfatheredCount    int                    `json:"grandfathered_count,omitempty"`
	ResolvedBaselineCount int                    `json:"resolved_baseline_count,omitempty"`
	BlastRadius           *archgraph.BlastRadius `json:"blast_radius,omitempty"`
}

func runContext(args []string, stdout io.Writer) error {
	f := flag.NewFlagSet("context", flag.ContinueOnError)
	dir := f.String("dir", ".", "repository root directory")
	changed := f.Bool("changed", false, "show bounded change impact")
	base := f.String("base", "", "base ref for change attribution")
	recent := f.Int("recent", 2, "show N unique recent commit subjects")
	offline := f.Bool("offline", false, "restrict remote preset resolution to the verified cache")
	providers := f.Bool("providers", false, "explicitly enable authorized canonical legacy providers")
	format := f.String("format", "text", "text or json")
	if err := parseCommandFlags(f, args, stdout); err != nil {
		return err
	}
	if *recent < 0 || (*format != "text" && *format != "json") || f.NArg() != 0 {
		return errors.New("invalid context arguments")
	}
	abs, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	view, err := repoview.Working(abs)
	if err != nil {
		return err
	}
	p, err := project.Load(view, config.LoadOptions{Mode: "local", Offline: *offline, RequirePinnedRemote: *offline, ReadOnly: true}, compmap.BuildOptions{})
	if err != nil {
		return err
	}
	var lock *lockfile.VerifyResult
	canonical := p.Policy
	if p.Policy != nil {
		if p.Policy.LocalOverrideApplied {
			canonical, err = config.Load(abs, config.LoadOptions{
				Mode: "ci", Offline: *offline, RequirePinnedRemote: *offline, ReadOnly: true,
				PinnedBuiltins: lockfile.PinnedBuiltins(p.Lock), PinnedRemoteSHAs: lockfile.PinnedRemoteSHAs(p.Lock),
			})
			if err != nil {
				return err
			}
		}
		status := lockfile.VerifyResult{}
		if p.Lock != nil {
			status = lockfile.VerifyParsed(p.Lock, p.LockDigest, canonical)
		} else {
			status.Mismatches = []string{"lockfile missing"}
		}
		lock = &status
	}
	if *changed {
		return changedContext(stdout, p, lock, *base, *recent, *format)
	}
	if *providers && lock != nil && lock.Valid && !p.Policy.LocalOverrideApplied {
		p.Map, err = compmap.BuildWithOptions(abs, p.Config(), view.Paths(), compmap.BuildOptions{View: view, AllowProviders: true})
		if err != nil {
			return err
		}
	}
	v := version.Current()
	out := ContextOutput{
		Snapshot: view.Identity, SchemaVersion: v.SchemaVersion, ResolverVersion: v.ResolverVersion,
		CLIVersion: v.CLIVersion, RepoName: filepath.Base(abs), Configured: p.Policy != nil, Lock: lock,
		Components: p.Map.Components, Pins: p.Map.Pins, Ecosystem: p.Map.Ecosystem, ProviderStatuses: p.Map.ProviderStatuses,
		CoverageGaps: p.Map.CoverageGaps, UnmappedPaths: p.Map.UnmappedPaths,
	}
	maxItems := 50
	if p.Policy != nil {
		cfg := p.Config()
		out.RepoName = nonEmpty(cfg.Name, out.RepoName)
		out.Extends, out.Chain, out.PolicyDigest = cfg.Extends, p.Policy.Chain, p.Policy.PolicyDigest
		out.Rules, out.Checks, out.Skills = cfg.Rules, cfg.Checks, cfg.Skills
		maxItems = cfg.Policy.MaxContextItems
		if cfg.AgentsPolicy != nil {
			report, _ := agentgov.Inspect(view, cfg, p.Map, time.Now().UTC())
			out.Governance = summarizeGovernance(report)
		}
	} else {
		out.CoverageGaps = append(out.CoverageGaps, ".waypost.yaml not found; showing static manifest inference")
	}
	if len(out.UnmappedPaths) > maxItems {
		out.UnmappedTruncated = len(out.UnmappedPaths) - maxItems
		out.UnmappedPaths = out.UnmappedPaths[:maxItems]
	}
	rep, err := p.Graph()
	if err != nil {
		out.CoverageGaps = append(out.CoverageGaps, "architecture scan: "+err.Error())
	} else {
		out.Architecture = &ContextArchitecture{
			FilesScanned: rep.FilesScanned, ImportsScanned: rep.ImportsScanned, ObservedEdges: len(rep.Edges),
			BoundariesMode: rep.BoundariesMode, Hubs: rep.Hubs, CycleCount: len(rep.Cycles), ViolationCount: len(rep.Violations),
			GrandfatheredCount: rep.GrandfatheredCount, ResolvedBaselineCount: rep.ResolvedBaselineCount,
		}
		out.CoverageGaps = append(out.CoverageGaps, rep.ScanErrors...)
	}
	out.addDecisions(view, maxItems)
	out.Retirements, out.RetirementsOmitted = retirementNotes(p.Config(), nil)
	if canonical != nil {
		cm := p.Map
		if canonical != p.Policy || *providers {
			rep, cm = nil, nil
		}
		items, err := syncer.Check(view, canonical, cm, rep)
		if err != nil {
			out.CoverageGaps = append(out.CoverageGaps, "sync drift inspection: "+err.Error())
		}
		for _, item := range items {
			if item.Actionable() && len(out.SyncDrift) < maxItems {
				out.SyncDrift = append(out.SyncDrift, item)
			}
		}
	}
	if *format == "json" {
		return writeJSON(stdout, &out)
	}
	renderContextText(stdout, &out)
	return nil
}

func renderContextText(w io.Writer, o *ContextOutput) {
	safe := func(s string) string { return safeText(clip(s, 512), true) }
	fmt.Fprintf(w, "Waypost Context: %s (configured=%v, schema=%s)\n", safe(o.RepoName), o.Configured, safe(o.SchemaVersion))
	if o.Extends != "" {
		fmt.Fprintf(w, "  extends: %s | policy_digest: %s\n", safe(o.Extends), safe(shortHash(o.PolicyDigest)))
	}
	if o.Lock != nil {
		fmt.Fprintf(w, "  lock:    valid=%v (sha256=%s)\n", o.Lock.Valid, safe(shortHash(o.Lock.LockDigest)))
	}

	if o.Governance != nil {
		renderGovernanceContext(w, o.Governance)
	}
	var ecoTags []string
	if o.Ecosystem.HasAgentsMD {
		ecoTags = append(ecoTags, "AGENTS.md")
	}
	if o.Ecosystem.HasClaudeMD {
		ecoTags = append(ecoTags, "CLAUDE.md")
	}
	if o.Ecosystem.HasBounds {
		ecoTags = append(ecoTags, ".bounds")
	}
	if o.Ecosystem.HasGitleaks {
		ecoTags = append(ecoTags, "gitleaks")
	}
	if o.Ecosystem.HasGitHubWorkflows {
		ecoTags = append(ecoTags, "github-actions")
	}
	if o.Ecosystem.PackageManager != "" {
		ecoTags = append(ecoTags, "pm="+safe(o.Ecosystem.PackageManager))
	}
	if len(ecoTags) > 0 {
		fmt.Fprintf(w, "  ecosystem: %s\n", strings.Join(ecoTags, ", "))
	}
	if o.Architecture != nil {
		fmt.Fprintf(w, "  arch_graph: files=%d imports=%d edges=%d cycles=%d violations=%d (boundaries=%s)\n",
			o.Architecture.FilesScanned, o.Architecture.ImportsScanned, o.Architecture.ObservedEdges,
			o.Architecture.CycleCount, o.Architecture.ViolationCount, safe(o.Architecture.BoundariesMode))
		if o.Architecture.BoundariesMode == "ratchet" {
			fmt.Fprintf(w, "  baseline: %d grandfathered, %d resolved\n", o.Architecture.GrandfatheredCount, o.Architecture.ResolvedBaselineCount)
		}
		if len(o.Architecture.Hubs) > 0 {
			fmt.Fprintf(w, "  arch_hubs:  %s\n", safe(strings.Join(o.Architecture.Hubs, ", ")))
		}
	}

	fmt.Fprintf(w, "\nComponents (%d):\n", len(o.Components))
	if len(o.Components) == 0 {
		fmt.Fprintln(w, "  (none inferred or declared)")
	}
	for _, c := range o.Components {
		tag := ""
		if c.Lifecycle.Legacy() {
			tag = " [LEGACY: " + c.Lifecycle.EffectiveStage() + "]"
		}
		fmt.Fprintf(w, "  - %s%s [%s, %s, provenance=%s] root=%s\n", safe(c.ID), tag, safe(nonEmpty(c.Kind, "component")), safe(nonEmpty(c.Language, "unknown")), safe(c.Provenance), safe(c.Root))
		if len(c.DependsOn) > 0 {
			fmt.Fprintf(w, "      depends_on:  %s\n", safe(strings.Join(c.DependsOn, ", ")))
		}
		if len(c.DependedBy) > 0 {
			fmt.Fprintf(w, "      depended_by: %s\n", safe(strings.Join(c.DependedBy, ", ")))
		}
		if len(c.Entrypoints) > 0 {
			fmt.Fprintf(w, "      entrypoints: %s\n", safe(strings.Join(c.Entrypoints, ", ")))
		}
		if len(c.Checks) > 0 {
			fmt.Fprintf(w, "      checks:      %s\n", safe(strings.Join(c.Checks, ", ")))
		}
	}

	if len(o.Pins) > 0 {
		fmt.Fprintf(w, "\nCross-Repo Pins (%d):\n", len(o.Pins))
		for _, p := range o.Pins {
			fmt.Fprintf(w, "  - %s: producer=%s artifact=%s -> consumer=%s", safe(p.ID), safe(p.Producer), safe(p.Artifact), safe(p.Consumer))
			if p.CompatibilityCheck != "" {
				fmt.Fprintf(w, " (check=%s)", safe(p.CompatibilityCheck))
			}
			fmt.Fprintln(w)
		}
	}

	if len(o.Rules) > 0 {
		fmt.Fprintf(w, "\nRules (%d):\n", len(o.Rules))
		for _, r := range o.Rules {
			fmt.Fprintf(w, "  - [%s] %s: %s\n", safe(r.Kind), safe(r.ID), safe(r.Summary))
		}
	}

	renderContextDecisions(w, o)
	renderContextRetirements(w, o)
	if len(o.Checks) > 0 {
		fmt.Fprintf(w, "\nChecks (%d):\n", len(o.Checks))
		for _, c := range o.Checks {
			fmt.Fprintf(w, "  - %s (required=%v): %s\n", safe(c.ID), c.IsRequired(), safe(c.Command))
		}
	}

	if len(o.Ecosystem.DiscoveredSkills) > 0 {
		fmt.Fprintf(w, "\nDiscovered Local Skills (.agents/skills, %d):\n", len(o.Ecosystem.DiscoveredSkills))
		for _, sk := range o.Ecosystem.DiscoveredSkills {
			if sk.Description != "" {
				fmt.Fprintf(w, "  - %s (%s): %s\n", safe(sk.Name), safe(sk.Path), safe(sk.Description))
			} else {
				fmt.Fprintf(w, "  - %s (%s)\n", safe(sk.Name), safe(sk.Path))
			}
		}
	}

	if len(o.ProviderStatuses) > 0 {
		fmt.Fprintf(w, "\nProviders (%d):\n", len(o.ProviderStatuses))
		for _, ps := range o.ProviderStatuses {
			fmt.Fprintf(w, "  - %s (%s): authorized=%v executed=%v — %s\n", safe(ps.ID), safe(ps.Tool), ps.Authorized, ps.Executed, safe(ps.Note))
		}
	}

	if len(o.UnmappedPaths) > 0 {
		fmt.Fprintf(w, "\nUnmapped Tracked Paths (%d shown", len(o.UnmappedPaths))
		if o.UnmappedTruncated > 0 {
			fmt.Fprintf(w, ", +%d more", o.UnmappedTruncated)
		}
		fmt.Fprintln(w, "):")
		for _, p := range o.UnmappedPaths {
			fmt.Fprintf(w, "  - %s\n", safe(p))
		}
	}

	if len(o.CoverageGaps) > 0 {
		fmt.Fprintf(w, "\nCoverage Gaps (%d):\n", len(o.CoverageGaps))
		for _, g := range o.CoverageGaps {
			fmt.Fprintf(w, "  - %s\n", safe(g))
		}
	}

	if len(o.SyncDrift) > 0 {
		fmt.Fprintln(w, "\nSync drift:")
		for _, item := range o.SyncDrift {
			fmt.Fprintf(w, "  - %s (%s)\n", safe(item.Detail), safe(item.Hint))
		}
	}

}
