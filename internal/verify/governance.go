package verify

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/project"
)

const governanceCheckID = "agent-governance"

func checkGovernance(target, head, prior *project.Snapshot, ci bool, now time.Time) (CheckResult, []string) {
	start := time.Now()
	cfg := head.Config()
	inventory := agentgov.Scan(head.View)
	hasHead := cfg.AgentsPolicy != nil
	hasBase := target.Config() != nil && target.Config().AgentsPolicy != nil
	check := CheckResult{ID: governanceCheckID, Command: "waypost skills --check (built-in)",
		Lane: "full", DefinitionSource: "head", SelectionReason: "repository agent governance", FromBaseFloor: hasBase}
	var reports []agentgov.Report
	var preflight []string
	if hasHead {
		report, _ := inventory.Inspect(cfg, head.Map, now)
		reports = append(reports, report)
	}
	if hasBase {
		check.DefinitionSource = "base"
		if hasHead {
			check.DefinitionSource = "both"
		}
		base := target.Config()
		old, next := base.GovernanceLimits(), cfg.GovernanceLimits()
		modeRank := map[string]int{"warn": 1, "ratchet": 2, "enforce": 3}
		if previous := prior.Config(); previous != nil && previous.AgentsPolicy != nil {
			switch {
			case !hasHead:
				preflight = append(preflight, "PR removed the agent governance policy")
			case modeRank[next.Mode] < modeRank[old.Mode] && modeRank[next.Mode] < modeRank[previous.GovernanceLimits().Mode]:
				preflight = append(preflight, fmt.Sprintf("PR downgraded agents_policy.mode from %s to %s", old.Mode, next.Mode))
			}
			if hasHead {
				started := previous.GovernanceLimits()
				for _, change := range old.LoosenedLimits(&started, &next) {
					preflight = append(preflight, "PR "+change)
				}
			}
		}
		report := inventory.Evaluate(cfg, architectureFloorMap(target, head), now, base)
		if old.Mode == "ratchet" {
			allowance, err := agentgov.ReadBaseline(target.View, old.Baseline)
			if err != nil {
				preflight = append(preflight, fmt.Sprintf("trusted target agent baseline: %v", err))
			} else {
				report.ApplyBaseline(allowance)
				tree := agentgov.Scan(target.View)
				paths := []string{old.Baseline}
				if next.Mode == "ratchet" && !slices.Contains(paths, next.Baseline) {
					paths = append(paths, next.Baseline)
				}
				for _, rel := range paths {
					candidate, err := agentgov.ReadBaseline(head.View, rel)
					switch {
					case errors.Is(err, fs.ErrNotExist):
					case err != nil:
						preflight = append(preflight, fmt.Sprintf("candidate agent baseline %q: %v", rel, err))
					case allowance.NewDebt(candidate, old, next, tree) > 0:
						preflight = append(preflight, fmt.Sprintf("candidate agent baseline %q expands the trusted target baseline", rel))
					}
				}
			}
		}
		reports = append(reports, report)
	}
	// A ratchet that starts here has no trusted baseline to compare with. Its first
	// one can record only what is there, and no words that this change added.
	if limits := cfg.GovernanceLimits(); ci && hasHead && limits.Mode == "ratchet" && (prior == nil || prior.Config().GovernanceLimits().Mode != "ratchet") {
		if first, err := agentgov.ReadBaseline(head.View, limits.Baseline); err == nil {
			if n := reports[0].CurrentBaseline().Expansion(first); n > 0 {
				preflight = append(preflight, fmt.Sprintf("first agent baseline %q records %d finding(s) or sizes that are not there; write it with waypost skills baseline --write", limits.Baseline, n))
			} else if prior != nil && first.Inflated(agentgov.Scan(prior.View)) > 0 {
				preflight = append(preflight, fmt.Sprintf("first agent baseline %q records more words than the base has; adopt the limit before or after the change that adds them", limits.Baseline))
			}
		}
	}
	var live []string
	var findings, grandfathered int
	unique := make(map[string]agentgov.Finding)
	blocked, incomplete := len(preflight) > 0, false
	for _, r := range reports {
		check.Required = check.Required || r.Mode != "warn"
		blocked = blocked || r.Blocking > 0
		incomplete = incomplete || r.Incomplete
		for _, f := range r.Findings {
			prior, exists := unique[f.Fingerprint]
			if !exists || prior.Grandfathered && !f.Grandfathered || prior.Advisory && !f.Advisory || f.Measure > prior.Measure && !f.Grandfathered {
				unique[f.Fingerprint] = f
			}
		}
	}
	for _, item := range agentgov.ExpiredPolicy(cfg, now) {
		findings++
		blocked = blocked || check.Required
		live = append(live, "[expired_crutch] "+item)
	}
	ranked := slices.SortedFunc(maps.Values(unique), func(a, b agentgov.Finding) int {
		return cmp.Or(cmp.Compare(findingRank(a), findingRank(b)), strings.Compare(a.Code, b.Code),
			strings.Compare(a.Subject, b.Subject), strings.Compare(a.Fingerprint, b.Fingerprint))
	})
	for _, f := range ranked {
		if f.Grandfathered {
			grandfathered++
			continue
		}
		findings++
		if len(live) < 12 {
			live = append(live, fmt.Sprintf("[%s] %s %s", f.Code, f.Subject, f.Message))
		}
	}

	if ci && incomplete {
		preflight = append(preflight, "CI agent governance inventory could not be scanned completely")
		check.Required = true
		blocked = true
	}
	check.Status = StatusPass
	switch {
	case blocked:
		check.Status, check.ExitCode = StatusFail, 1
	case findings > 0:
		check.Status = StatusWarn
	}
	if len(preflight) > 0 {
		check.Required = true
	}
	r := reports[0]
	check.Reason = fmt.Sprintf("%d skill(s), %d agent(s), %d finding(s), %d grandfathered", r.Skills, r.Agents, findings, grandfathered)
	check.OutputExcerpt = RedactAndTrim(strings.Join(append(slices.Clone(preflight), live...), "\n"), maxExcerptBytes)
	check.DurationMS = time.Since(start).Milliseconds()
	return check, preflight
}

func findingRank(f agentgov.Finding) int {
	if f.Grandfathered {
		return 2
	}
	if f.Advisory {
		return 1
	}
	return 0
}
