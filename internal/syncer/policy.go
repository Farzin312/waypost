package syncer

import (
	"slices"
	"time"

	"github.com/Farzin312/waypost/internal/advice"
	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/guard"
	"github.com/Farzin312/waypost/internal/lockfile"
)

func (s *inspection) blockAuthorizationChanges(raw []byte, resolved *config.ResolvedConfig) bool {
	const hint = "review and publish through waypost upgrade --apply"
	add := func(detail string) { s.add("authorization_changed", lockfile.LockFileName, detail, hint) }
	if raw == nil {
		if slices.ContainsFunc(resolved.Effective.Providers, func(p config.ProviderConfig) bool { return p.Authorized }) ||
			slices.ContainsFunc(resolved.Effective.Skills, func(s config.SkillRef) bool { return s.Authorized }) {
			add("missing lock for authorized providers or skills")
			return true
		}
		return false
	}
	locked, digest, err := lockfile.ParseBytes(raw)
	if err != nil {
		s.add("lock_stale", lockfile.LockFileName, err.Error(), "restore the previous lockfile")
		return true
	}
	validation := lockfile.VerifyParsed(locked, digest, resolved)
	if len(validation.AuthorizationEscalation) > 0 {
		for _, finding := range validation.AuthorizationEscalation {
			add(finding)
		}
		return true
	}
	candidate := lockfile.Generate(resolved)
	providersChanged := !slices.Equal(locked.Providers, candidate.Providers)
	skillsChanged := !slices.Equal(locked.Skills, candidate.Skills)
	if providersChanged {
		add("provider definitions changed")
	}
	if skillsChanged {
		add("skill definitions changed")
	}
	return providersChanged || skillsChanged
}

// inspectAdvice appends its items directly, because add blocks on any kind it
// does not know.
func (s *inspection) inspectAdvice(inventory *agentgov.Inventory, cfg *config.Config, now time.Time) {
	for _, f := range advice.Inspect(s.view, cfg, inventory, now).Findings {
		s.Items = append(s.Items, Item{Kind: f.Code, Subject: f.Subject, Detail: f.Message, Hint: f.Hint, Severity: "advisory"})
	}
}

func (s *inspection) inspectGovernance(inventory *agentgov.Inventory, cfg *config.Config, cm *compmap.Map, now time.Time) {
	if cfg.AgentsPolicy == nil {
		return
	}
	report, baseline := inventory.Inspect(cfg, cm, now)
	for _, f := range report.Findings {
		// inspectAdvice lists the markers, with or without a governance policy.
		if f.Grandfathered || f.Code == "expired_inline_crutch" || f.Code == "invalid_inline_crutch" {
			continue
		}
		severity, hint := "advisory", "run waypost skills for details"
		if !f.Advisory && report.Mode != "warn" {
			severity = "blocking"
		}
		if f.Code == "superseded_definition" {
			hint = "prune the definition after validating the replacement"
		}
		if command := agentgov.RetireCommand(f.Subject); command != "" {
			switch f.Code {
			case "superseded_definition":
				hint = "after validating the replacement, run " + command
			case "expired_crutch":
				hint = "extend review_after if still needed, or run " + command
			}
		}
		s.Items = append(s.Items, Item{Kind: f.Code, Subject: f.Subject, Detail: f.Message, Hint: hint, Severity: severity})
	}
	if report.Mode != "ratchet" || baseline == nil || report.Blocking > 0 || report.Incomplete {
		return
	}
	current := report.CurrentBaseline()
	kind, detail, hint := "", "", ""
	switch {
	case len(current.Entries) == 0:
		kind, detail, hint = "agents_baseline_graduate", "no governed debt remains", "promote agents_policy.mode to enforce and remove the baseline"
	case current.Expansion(baseline) > 0:
		kind, detail, hint = "agents_baseline_shrink", "governance debt has decreased", "run waypost skills baseline --write"
	}
	if kind != "" {
		s.Items = append(s.Items, Item{Kind: kind, Subject: cfg.AgentsPolicy.Baseline, Detail: detail, Hint: hint, Severity: "advisory"})
	}
}

func (s *inspection) inspectUIChecks(cfg *config.Config) {
	if slices.Contains(cfg.DisableChecks, agentgov.UIStaticCheckID) {
		return
	}
	if slices.ContainsFunc(cfg.Checks, func(c config.Check) bool {
		return (c.Workdir == "" || c.Workdir == ".") && agentgov.IsUICheck(c)
	}) {
		return
	}
	checks, needsSetup := agentgov.UIChecks(s.view, agentgov.UIPackages(s.view), false)
	if needsSetup && len(checks) == 0 && !slices.ContainsFunc(cfg.Checks, agentgov.IsUICheck) {
		s.add("ui_unwired", agentgov.UIStaticCheckID, "UI detected without a contract or check", "run: waypost prepare --apply")
	}
	s.uiChecks = make(map[string]config.Check)
	for _, check := range checks {
		if slices.Contains(cfg.DisableChecks, check.ID) || slices.ContainsFunc(cfg.Checks, func(c config.Check) bool {
			return c.ID == check.ID || c.Workdir == check.Workdir && agentgov.IsUICheck(c)
		}) {
			continue
		}
		s.uiChecks[check.ID] = check
		s.add("ui_check_missing", check.ID, "the detected UI contract or waypost:ui script has no static check", applyHint)
	}
}

func (s *inspection) inspectGuard(cfg *config.Config) {
	if cfg.GuardPolicy == nil || cfg.GuardPolicy.Defaults().Mode != "ratchet" {
		return
	}
	report, baseline := guard.Inspect(s.view, cfg.GuardPolicy, nil)
	for _, message := range report.Diagnostics {
		s.Items = append(s.Items, Item{Kind: "guard_baseline_error", Subject: cfg.GuardPolicy.Defaults().Baseline,
			Detail: message, Hint: "run waypost guard for details", Severity: "blocking"})
	}
	if baseline == nil || report.Blocking > 0 || len(report.Diagnostics) > 0 {
		return
	}
	current := report.CurrentBaseline()
	kind, detail, hint := "", "", ""
	switch {
	case len(current.Entries) == 0:
		kind, detail, hint = "guard_baseline_graduate", "no guard debt remains", "promote guard_policy.mode to enforce and remove the baseline"
	case current.Expansion(baseline) > 0:
		kind, detail, hint = "guard_baseline_shrink", "guard debt has decreased", "run waypost guard baseline --write"
	}
	if kind != "" {
		s.Items = append(s.Items, Item{Kind: kind, Subject: cfg.GuardPolicy.Defaults().Baseline, Detail: detail, Hint: hint, Severity: "advisory"})
	}
}
