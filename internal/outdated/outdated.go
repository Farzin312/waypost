// Package outdated inspects policy and asks native package tools about available updates.
package outdated

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/advice"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/lockfile"
	"github.com/Farzin312/waypost/internal/pins"
	"github.com/Farzin312/waypost/internal/presets"
	"github.com/Farzin312/waypost/internal/repopath"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/staleness"
)

type Report struct {
	SchemaVersion   string        `json:"schema_version"`
	Offline         bool          `json:"offline"`
	StalePresets    []StalePreset `json:"stale_presets"`
	ExpiredCrutches []Crutch      `json:"expired_crutches"`
	// Crutches due within the review window, including today.
	ExpiringCrutches      []Crutch               `json:"expiring_crutches,omitempty"`
	SupersededDefinitions []SupersededDefinition `json:"superseded_definitions,omitempty"`
	StaleReferences       []StaleReference       `json:"stale_references,omitempty"`
	// Crutches marked inside a page with <!-- waypost:crutch ... -->.
	ExpiredInlineCrutches []InlineCrutch `json:"expired_inline_crutches,omitempty"`
	ExpiredOutcomeReviews []OutcomeNote  `json:"expired_outcome_reviews,omitempty"`
	PortableOutcomes      []OutcomeNote  `json:"portable_outcomes,omitempty"`
	// Outcomes whose remedy is gone, whose failure came back or whose scope matches nothing.
	BrokenOutcomes   []StaleReference `json:"broken_outcomes,omitempty"`
	LegacyReviews    []LegacyReview   `json:"legacy_reviews_due,omitempty"`
	PinNotes         []PinNote        `json:"pin_notes,omitempty"`
	OutdatedPackages []Package        `json:"outdated_packages"`
	ToolNotes        []ToolNote       `json:"tool_notes"`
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

// SupersededDefinition is a skill or agent whose replacement is already active.
type SupersededDefinition struct {
	Kind         string   `json:"kind"`
	ID           string   `json:"id"`
	SupersededBy []string `json:"superseded_by"`
}

// StaleReference is text that relies on something retired or superseded, or a
// conflict between decision records.
type StaleReference struct {
	Code    string `json:"code"`
	Subject string `json:"subject"`
	Path    string `json:"path"`
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

type InlineCrutch struct {
	ID          string `json:"id"`
	Path        string `json:"path"`
	Line        int    `json:"line"`
	ReviewAfter string `json:"review_after"`
	DropWhen    string `json:"drop_when"`
}

// OutcomeNote is a recorded outcome that needs somebody's attention.
type OutcomeNote struct {
	ID          string `json:"id"`
	Pattern     string `json:"pattern"`
	Summary     string `json:"summary"`
	ReviewAfter string `json:"review_after,omitempty"`
}

// LegacyReview is a component past the review date of its lifecycle.
type LegacyReview struct {
	Component   string `json:"component"`
	Stage       string `json:"stage"`
	ReviewAfter string `json:"review_after"`
}

const reviewWindowDays = 14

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
	var policy *config.Config
	if configured {
		lockRaw, locked, err := view.Lookup(lockfile.LockFileName, repopath.MaxPolicyBytes)
		if err != nil {
			return nil, err
		}
		var lock *lockfile.Lockfile
		if locked {
			// Without its anchors a floating preset resolves to the newest one and looks current.
			if lock, _, err = lockfile.ParseBytes(lockRaw); err == nil {
				err = lock.CheckAnchors()
			}
			if err != nil {
				return nil, fmt.Errorf("read %s: %w", lockfile.LockFileName, err)
			}
		}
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
		if ref := strings.TrimSpace(resolved.Effective.Extends); locked && presets.IsBuiltin(ref) && presets.Floating(ref) && presets.Anchor(ref, lockfile.PinnedBuiltins(lock)) == ref {
			return nil, fmt.Errorf("%s does not pin %s; run waypost upgrade --apply", lockfile.LockFileName, ref)
		}
		policy = &resolved.Effective
		report.inspectPolicy(view, policy, lockfile.PinnedBuiltins(lock), now)
	}
	report.inspectAdvice(view, policy, now)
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
		return cmp.Or(cmp.Compare(a.Ecosystem, b.Ecosystem), cmp.Compare(a.Name, b.Name),
			cmp.Compare(a.Current, b.Current), cmp.Compare(a.Latest, b.Latest))
	})
	// Multiple workspaces can report the same package and version pair.
	report.OutdatedPackages = slices.Compact(report.OutdatedPackages)
	return report, errors.Join(failures...)
}

func (r *Report) inspectAdvice(view *repoview.View, cfg *config.Config, now time.Time) {
	notes := advice.Gather(view, cfg, now)
	for _, c := range notes.Crutches {
		r.ExpiredInlineCrutches = append(r.ExpiredInlineCrutches, InlineCrutch{c.ID, c.Path, c.Line, c.ReviewAfter, c.DropWhen})
	}
	for _, o := range notes.Due {
		r.ExpiredOutcomeReviews = append(r.ExpiredOutcomeReviews, OutcomeNote{o.ID, o.Pattern, o.Summary, o.ReviewAfter})
	}
	for _, o := range notes.Portable {
		r.PortableOutcomes = append(r.PortableOutcomes, OutcomeNote{o.ID, o.Pattern, o.Summary, o.ReviewAfter})
	}
	for _, f := range notes.Broken {
		r.BrokenOutcomes = append(r.BrokenOutcomes, StaleReference{Code: f.Code, Subject: f.Subject, Path: f.Path, Message: f.Message + "; " + f.Hint})
	}
	for _, c := range notes.Legacy {
		r.LegacyReviews = append(r.LegacyReviews, LegacyReview{c.ID, c.Lifecycle.EffectiveStage(), c.Lifecycle.ReviewAfter})
	}
}

func (r *Report) inspectPolicy(view *repoview.View, cfg *config.Config, pinned map[string]string, now time.Time) {
	// A floating reference stays on the version its lock recorded until the next upgrade.
	current := presets.Anchor(strings.TrimSpace(cfg.Extends), pinned)
	if latest, stale := presets.StaleUpgrade(current); stale {
		r.StalePresets = append(r.StalePresets, StalePreset{Current: current, Latest: latest})
	}
	today := now.UTC().Format(time.DateOnly)
	soon := now.UTC().AddDate(0, 0, reviewWindowDays).Format(time.DateOnly)
	addCrutch := func(kind, id, class, date string) {
		if class != "crutch" || date == "" {
			return
		}
		crutch := Crutch{Kind: kind, ID: id, ReviewAfter: date}
		if date < today {
			r.ExpiredCrutches = append(r.ExpiredCrutches, crutch)
		} else if date <= soon {
			r.ExpiringCrutches = append(r.ExpiringCrutches, crutch)
		}
	}
	proofs := cfg.ActiveProofs()
	addSuperseded := func(kind, id string, replacements []string) {
		var active []string
		for _, replacement := range replacements {
			if proofs[replacement] {
				active = append(active, replacement)
			}
		}
		if len(active) > 0 {
			r.SupersededDefinitions = append(r.SupersededDefinitions, SupersededDefinition{Kind: kind, ID: id, SupersededBy: active})
		}
	}
	for _, rule := range cfg.Rules {
		addCrutch("rule", rule.ID, rule.Kind, rule.ReviewAfter)
	}
	for _, skill := range cfg.Skills {
		addCrutch("skill", skill.ID, skill.Kind, skill.ReviewAfter)
		addSuperseded("skill", skill.ID, skill.SupersededBy)
	}
	for _, agent := range cfg.Agents {
		addCrutch("agent", agent.ID, agent.Kind, agent.ReviewAfter)
		addSuperseded("agent", agent.ID, agent.SupersededBy)
	}
	for _, r := range cfg.Retirements {
		addCrutch("retirement", r.ID, "crutch", r.ReviewAfter)
	}
	for _, f := range staleness.Inspect(staleness.Input{View: view, Retirements: cfg.Retirements, Config: cfg, Now: now}).Findings {
		if f.Code != "retirement_review_due" { // listed as an expired crutch
			r.StaleReferences = append(r.StaleReferences, StaleReference{Code: f.Code, Subject: f.Subject, Path: f.Path, Line: f.Line, Message: f.Message})
		}
	}
	for _, pin := range pins.Reconcile([]pins.Input{{View: view, Pins: cfg.Pins, Configured: true}}).Pins {
		r.PinNotes = append(r.PinNotes, PinNote{
			ID: pin.ID, Status: pin.Status, Declared: pin.Declared, Observed: pin.Observed, Detail: pin.Detail,
		})
	}
}
