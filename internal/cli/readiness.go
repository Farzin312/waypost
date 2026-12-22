package cli

import (
	"fmt"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/shellcmd"
	"github.com/Farzin312/waypost/internal/syncer"
	"github.com/Farzin312/waypost/internal/uiprovision"
	"github.com/Farzin312/waypost/internal/version"
)

// Inspect capabilities without running tools, downloading dependencies or
// following instructions from the working tree.
func (r *preparation) inspect(p *project.Snapshot, offline bool) error {
	cfg := p.Config()
	if cfg == nil {
		checks, err := agentgov.StarterChecks(p.View, p.Map)
		if err != nil {
			r.Warnings = append(r.Warnings, err.Error())
		}
		cfg = &config.Config{Checks: checks}
	}
	if slices.ContainsFunc(p.View.Paths(), func(rel string) bool {
		return strings.HasPrefix(rel, "api/") || strings.HasPrefix(rel, "server/") || strings.Contains(rel, "/api/") || path.Base(rel) == "go.mod" || path.Base(rel) == "pyproject.toml"
	}) {
		r.Steps = append(r.Steps, "For services and data, prove the API or CLI contract with a representative request, failure and retry. Check authorization, schema compatibility, migrations, rollback and runtime limits where applicable.")
	}
	if len(cfg.Checks) == 0 && !r.Video && !r.Story {
		r.Steps = append(r.Steps, "No project checks declared. Identify the smallest build or test for this stack and wire it before relying on verification.")
	}
	g, _ := agentgov.Inspect(p.View, cfg, p.Map, time.Now().UTC())
	r.Governance = summarizeGovernance(g)
	if len(r.Governance.Warnings) > 0 || g.Incomplete {
		r.Steps = append(r.Steps, "Review waypost skills --check. Fix missing, expired or overlapping definitions. Retire workarounds covered by tests.")
	}
	add := func(s string) {
		if s != "" && !slices.Contains(r.Tools, s) {
			r.Tools = append(r.Tools, s)
		}
	}
	dirs := make(map[string]string)
	for _, c := range cfg.Checks {
		if c.IsRequired() {
			add(c.RequiresBin)
			dirs[c.RequiresBin] = c.Workdir
		}
	}
	if r.UI {
		add("node")
		add(uiprovision.Binary)
		if _, err := exec.LookPath(uiprovision.Binary); err != nil && !uiprovision.Cached(offline) {
			add("npm")
		}
	}
	slices.Sort(r.Tools)
	for _, bin := range r.Tools {
		if _, err := shellcmd.LookPath(filepath.Join(p.View.Repo, dirs[bin]), bin); err != nil && bin != uiprovision.Binary {
			r.Warnings = append(r.Warnings, fmt.Sprintf("Required tool %q missing from PATH. Check waypost doctor.", clip(bin, 100)))
		}
	}
	if r.Episode != "" && !r.Applied && !p.View.Files[r.Episode].Regular() {
		r.Steps = append(r.Steps, "Applying this plan creates a blank script page at "+r.Episode+". Fill in the beats and the first shot test.")
	}
	if r.Episode != "" && p.View.Files[r.Episode].Regular() {
		if raw, err := p.View.Read(r.Episode, 64<<10); err == nil && (strings.TrimSpace(string(raw)) == "" || strings.TrimSpace(string(raw)) == strings.TrimSpace(episodeBrief)) {
			r.Warnings = append(r.Warnings, r.Episode+" has no script yet. Repository checks cannot establish editorial readiness.")
		}
	}
	if warning := inspectVoice(p.View.Repo).warning(); warning != "" {
		// The warning already asks for the same thing as the step.
		r.Warnings = append(r.Warnings, warning)
		r.Steps = slices.DeleteFunc(r.Steps, func(step string) bool { return step == r.voiceStep })
	}
	if p.Config() != nil {
		r.Warnings = append(r.Warnings, projectInstructionWarnings(p.View)...)
		items, err := syncer.Check(p.View, p.Policy, p.Map, nil)
		if err != nil {
			return err
		}
		for _, item := range items {
			switch item.Kind {
			case "project_checks_missing":
				r.Warnings = append(r.Warnings, item.Detail)
			case "unwired_script", "unmapped_dir", "stale_component", "pin_drift", "preset_outdated", "ui_check_missing", "ui_unwired", "expired_crutch":
				if len(r.Drift) < 8 {
					r.Drift = append(r.Drift, clip(item.Kind+" "+item.Subject, 150))
				}
			}
		}
		if len(r.Drift) > 0 {
			r.Steps = append(r.Steps, "Inspect waypost sync for new checks, ownership and pin changes. Reconcile the affected scope before implementation.")
		}
	}
	r.CI = "missing"
	for _, rel := range p.View.Paths() {
		if !strings.HasPrefix(rel, ".github/workflows/") || (path.Ext(rel) != ".yml" && path.Ext(rel) != ".yaml") {
			continue
		}
		if r.CI == "missing" {
			r.CI = "custom"
		}
		data, err := p.View.Read(rel, 1<<20)
		if err != nil {
			continue
		}
		s := string(data)
		if !strings.Contains(s, "waypost/action@") && !strings.Contains(s, "waypost verify") && !strings.Contains(s, "waypost\" verify") {
			continue
		}
		r.CI = "detected"
		if strings.Contains(s, "/cmd/waypost@v") && !strings.Contains(s, "/cmd/waypost@v"+version.CLIVersion) {
			r.Warnings = append(r.Warnings, clip(rel, 160)+" uses a different Waypost version. Review its pin.")
		}
		if r.UI && !strings.Contains(s, "waypost-ui") && !strings.Contains(s, "waypost ui ensure") && !strings.Contains(s, "bundled-ui:") {
			r.Warnings = append(r.Warnings, clip(rel, 160)+" has no visible UI install. Check custom tooling before frozen verification.")
		} else if r.UI && strings.Contains(s, "github.com/Farzin312/waypost-ui.git") {
			r.Warnings = append(r.Warnings, clip(rel, 160)+" still fetches the legacy UI repo. Use waypost ui ensure --bundled.")
		}
	}
	if r.CI == "missing" && !r.Video && !r.Story {
		r.Steps = append(r.Steps, "No GitHub workflow found. Use --ci for a new GitHub project or integrate waypost verify with the existing CI provider.")
	}
	if r.CI == "custom" {
		r.Steps = append(r.Steps, "Review custom workflows for Waypost coverage. Keep repository-specific release steps and credentials intact.")
	}
	return nil
}

// The agent can see the brief before files exist. For later changes, expose
// the same preparation step in the static context, without mutating a checkout.
func preparationTrigger(p *project.Snapshot, paths, components []string) string {
	cfg := p.Config()
	if cfg == nil {
		return "No Waypost policy. For a new build run waypost prepare --apply before implementation."
	}
	if !slices.Contains(cfg.DisableChecks, agentgov.UIStaticCheckID) && !slices.ContainsFunc(cfg.Checks, agentgov.IsUICheck) && len(agentgov.UIPackages(p.View)) > 0 {
		return "UI detected without a check. Run waypost prepare --apply."
	}
	if missing := agentgov.PlanStarterChecks(p.View, cfg, p.Map); missing.Message != "" {
		return missing.Message
	}
	if len(components) >= 3 || len(paths) >= 20 {
		return "For a new phase, run waypost prepare --apply once to reassess tools, agents, skills and CI. Skip mechanical edits."
	}
	return ""
}
