package verify

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/staleness"
)

func retirements(p *project.Snapshot) map[string]config.Retirement {
	out := make(map[string]config.Retirement)
	if p != nil && p.Config() != nil {
		for _, r := range p.Config().Retirements {
			out[r.ID] = r
		}
	}
	return out
}

func hasBlockingRetirement(p *project.Snapshot) bool {
	for _, r := range retirements(p) {
		if r.Blocks() {
			return true
		}
	}
	return false
}

// checkStaleness reports text that still relies on something retired or
// superseded. It returns nil when the project has nothing of the kind. target is
// the trusted base policy and is nil outside CI.
func checkStaleness(target, head, prior *project.Snapshot, changes []gitdiff.Change, now time.Time) (*CheckResult, []string, error) {
	start := time.Now()
	if head == nil || head.View == nil || head.Config() == nil {
		return nil, nil, nil
	}
	floor, failures := retirementFloor(target, head, prior)
	in := staleness.Input{View: head.View, Retirements: append(slices.Clone(head.Config().Retirements), floor...), Config: head.Config(), Now: now}
	if prior != nil {
		in.Base = prior.View
	}
	if slices.ContainsFunc(changes, func(ch gitdiff.Change) bool { return ch.OldPath != "" }) && len(in.Retirements) > 0 {
		prefix, err := repoview.GitPrefix(head.View.Repo)
		if err != nil {
			return nil, nil, fmt.Errorf("cannot place renamed files: %w", err)
		}
		in.Renames = staleness.Renames(changes, prefix)
	}
	report := staleness.Inspect(in)
	if !report.Relevant && len(failures) == 0 {
		return nil, nil, nil
	}
	c := &CheckResult{ID: config.StalenessCheckID, Command: "waypost verify (built-in)", Status: StatusPass, Lane: "full",
		DefinitionSource: "head", SelectionReason: "retired names and superseded decisions",
		Required: slices.ContainsFunc(in.Retirements, config.Retirement.Blocks)}
	if len(floor) > 0 {
		c.FromBaseFloor, c.DefinitionSource = true, "both"
	}
	// Both versions of a retirement can find the same text. The stricter one,
	// which comes first, stands.
	seen := make(map[[3]string]bool)
	var lines []string
	blocking := 0
	for _, f := range report.Findings {
		key := [3]string{f.Code, f.Path, f.Subject}
		if seen[key] {
			continue
		}
		seen[key] = true
		if f.Blocking {
			blocking++
		}
		if len(lines) < 12 {
			lines = append(lines, f.String())
		}
	}
	switch {
	case blocking > 0 || len(failures) > 0:
		c.Required, c.Status, c.ExitCode = true, StatusFail, 1
	case len(seen) > 0:
		c.Status = StatusWarn
	}
	c.Reason = fmt.Sprintf("%d files searched, %d finding(s), %d blocking", report.Files, len(seen), blocking+len(failures))
	c.OutputExcerpt = RedactAndTrim(strings.Join(append(slices.Clone(failures), lines...), "\n"), maxExcerptBytes)
	c.DurationMS = time.Since(start).Milliseconds()
	return c, failures, nil
}

// retirementFloor returns the blocking retirements of the target that head
// changed or dropped, so that they still apply, and a failure for each one that
// this change removes or weakens. Fully superseding the decision behind a
// retirement in the same change is the way to end it.
func retirementFloor(target, head, prior *project.Snapshot) (floor []config.Retirement, failures []string) {
	if target == nil || target.Config() == nil {
		return nil, nil
	}
	current, previous := retirements(head), retirements(prior)
	for _, old := range target.Config().Retirements {
		if !old.Blocks() {
			continue
		}
		next, kept := current[old.ID]
		if kept && old.SameMatch(next) {
			continue
		}
		if staleness.DecisionEnded(target.View, head.View, old.Decision) {
			continue
		}
		floor = append(floor, old)
		// A branch that started before the target gained this retirement does not
		// weaken it.
		before, had := previous[old.ID]
		if !had || !before.Blocks() {
			continue
		}
		how := ""
		if !kept {
			how = "is removed"
		} else if old.Weakened(next) != "" {
			how = before.Weakened(next)
		}
		if how != "" {
			failures = append(failures, fmt.Sprintf("PR weakens retirement %s: it %s; fully supersede its decision in the same change, or mark a deliberate mention with waypost:retired %s", old.ID, how, old.ID))
		}
	}
	return floor, failures
}
