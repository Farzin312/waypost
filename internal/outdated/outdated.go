// Package outdated inspects policy and asks native package tools about available updates.
package outdated

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/lockfile"
	"github.com/Farzin312/waypost/internal/pins"
	"github.com/Farzin312/waypost/internal/presets"
	"github.com/Farzin312/waypost/internal/repopath"
	"github.com/Farzin312/waypost/internal/repoview"
)

type Report struct {
	SchemaVersion    string        `json:"schema_version"`
	Offline          bool          `json:"offline"`
	StalePresets     []StalePreset `json:"stale_presets"`
	ExpiredCrutches  []Crutch      `json:"expired_crutches"`
	PinNotes         []PinNote     `json:"pin_notes,omitempty"`
	OutdatedPackages []Package     `json:"outdated_packages"`
	ToolNotes        []ToolNote    `json:"tool_notes"`
}

type StalePreset struct {
	Current string `json:"current"`
	Latest  string `json:"latest"`
}

type Crutch struct {
	Kind        string `json:"kind"`
	ID          string `json:"id"`
	ReviewAfter string `json:"review_after"`
}

type PinNote struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Declared string `json:"declared_version,omitempty"`
	Observed string `json:"observed_version,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

type Package struct {
	Ecosystem string `json:"ecosystem"`
	Name      string `json:"name"`
	Current   string `json:"current"`
	Latest    string `json:"latest"`
	Kind      string `json:"kind"`
}

type ToolNote struct {
	Tool   string `json:"tool"`
	Detail string `json:"detail"`
}

// Run returns the inspection report, including any successful results if a
// native tool fails. The policy pass always uses local, read-only resolution.
func Run(repo string, offline bool) (*Report, error) {
	return inspect(repo, offline, time.Now(), runTool)
}

func inspect(repo string, offline bool, now time.Time, runner toolRunner) (*Report, error) {
	abs, err := filepath.Abs(repo)
	if err != nil {
		return nil, err
	}
	view, err := repoview.Working(abs)
	if err != nil {
		return nil, err
	}
	report := &Report{
		SchemaVersion: "1", Offline: offline, StalePresets: []StalePreset{},
		ExpiredCrutches: []Crutch{}, OutdatedPackages: []Package{}, ToolNotes: []ToolNote{},
	}
	raw, configured, err := view.Lookup(config.ConfigFileName, repopath.MaxPolicyBytes)
	if err != nil {
		return nil, err
	}
	if configured {
		lockRaw, _, err := view.Lookup(lockfile.LockFileName, repopath.MaxPolicyBytes)
		if err != nil {
			return nil, err
		}
		lock, _, _ := lockfile.ParseBytes(lockRaw)
		resolved, err := config.Load(abs, config.LoadOptions{
			Mode: "ci", HasRootBytes: true, OverrideRootRaw: raw, Offline: true, ReadOnly: true,
			PinnedBuiltins: lockfile.PinnedBuiltins(lock), PinnedRemoteSHAs: lockfile.PinnedRemoteSHAs(lock),
			RequirePinnedRemote: true,
			RepoFileReader: func(rel string) ([]byte, bool, error) {
				return view.Lookup(rel, repopath.MaxPolicyBytes)
			},
		})
		if err != nil {
			return nil, err
		}
		report.inspectPolicy(view, &resolved.Effective, now)
	}
	report.ToolNotes = append(report.ToolNotes, shadowedWaypost(abs, runner)...)
	if offline {
		return report, nil
	}
	var failures []error
	for _, check := range nativeChecks(view) {
		packages, note, err := check.run(abs, runner)
		report.OutdatedPackages = append(report.OutdatedPackages, packages...)
		if note != "" {
			report.ToolNotes = append(report.ToolNotes, ToolNote{Tool: check.tool, Detail: note})
		}
		if err != nil {
			failures = append(failures, err)
		}
	}
	slices.SortFunc(report.OutdatedPackages, func(a, b Package) int {
		return strings.Compare(a.Ecosystem+" "+a.Name, b.Ecosystem+" "+b.Name)
	})
	return report, errors.Join(failures...)
}

func (r *Report) inspectPolicy(view *repoview.View, cfg *config.Config, now time.Time) {
	if latest, stale := presets.StaleUpgrade(cfg.Extends); stale {
		r.StalePresets = append(r.StalePresets, StalePreset{Current: strings.TrimSpace(cfg.Extends), Latest: latest})
	}
	today := now.UTC().Format(time.DateOnly)
	addExpired := func(kind, id, class, date string) {
		if class == "crutch" && date != "" && date < today {
			r.ExpiredCrutches = append(r.ExpiredCrutches, Crutch{Kind: kind, ID: id, ReviewAfter: date})
		}
	}
	for _, rule := range cfg.Rules {
		addExpired("rule", rule.ID, rule.Kind, rule.ReviewAfter)
	}
	for _, skill := range cfg.Skills {
		addExpired("skill", skill.ID, skill.Kind, skill.ReviewAfter)
	}
	for _, agent := range cfg.Agents {
		addExpired("agent", agent.ID, agent.Kind, agent.ReviewAfter)
	}
	for _, pin := range pins.Reconcile([]pins.Input{{View: view, Pins: cfg.Pins, Configured: true}}).Pins {
		r.PinNotes = append(r.PinNotes, PinNote{
			ID: pin.ID, Status: pin.Status, Declared: pin.Declared, Observed: pin.Observed, Detail: pin.Detail,
		})
	}
}
