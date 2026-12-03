package verify

import (
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/guard"
	"github.com/Farzin312/waypost/internal/project"
)

func guardPolicy(p *project.Snapshot) *config.GuardPolicyConfig {
	if cfg := p.Config(); cfg != nil {
		return cfg.GuardPolicy
	}
	return nil
}

func checkGuard(target, head, prior *project.Snapshot, changes []gitdiff.Change) (CheckResult, []string) {
	start := time.Now()
	c := CheckResult{ID: config.GuardCheckID, Command: "waypost guard --check (built-in)", Status: StatusPass,
		Lane: "full", DefinitionSource: "head", SelectionReason: "repository guard policy"}
	base, current := guardPolicy(target), guardPolicy(head)
	if head == nil || head.View == nil {
		c.Status, c.Required, c.ExitCode = StatusFail, true, 1
		return c, []string{"guard policy cannot evaluate a missing head snapshot"}
	}

	var failures []string
	var reports []guard.Report
	var candidate *guard.Baseline
	if current != nil {
		r, b := guard.Inspect(head.View, current, changes)
		reports, candidate = append(reports, r), b
	}
	if base != nil {
		c.FromBaseFloor, c.DefinitionSource = true, "base"
		if current != nil {
			c.DefinitionSource = "both"
		}
		old, next := base.Defaults(), current.Defaults()
		rank := map[string]int{"warn": 1, "ratchet": 2, "enforce": 3}
		if previous := guardPolicy(prior); previous != nil && (current == nil ||
			rank[next.Mode] < rank[old.Mode] && rank[next.Mode] < rank[previous.Defaults().Mode]) {
			failures = append(failures, "PR removes or downgrades guard_policy")
		}
		var trusted *guard.Baseline
		if old.Mode == "ratchet" {
			var err error
			trusted, err = guard.ReadBaseline(target.View, old.Baseline)
			if err != nil {
				failures = append(failures, fmt.Sprintf("trusted target guard baseline: %v", err))
			} else if old.Baseline != next.Baseline {
				// Check the old path as well when a candidate relocates or drops its baseline.
				recorded, err := guard.ReadBaseline(head.View, old.Baseline)
				switch {
				case err != nil && !errors.Is(err, fs.ErrNotExist):
					failures = append(failures, fmt.Sprintf("candidate guard baseline %q: %v", old.Baseline, err))
				case trusted.Expansion(recorded) > 0:
					failures = append(failures, fmt.Sprintf("candidate guard baseline %q expands the trusted target baseline", old.Baseline))
				}
			}
		}
		if old.Mode != "warn" && trusted.Expansion(candidate) > 0 {
			failures = append(failures, "candidate guard baseline expands the trusted target baseline")
		}
		if current == nil || !reflect.DeepEqual(base, current) || !reflect.DeepEqual(trusted, candidate) {
			r := guard.Analyze(head.View, base, changes)
			r.ApplyBaseline(trusted)
			reports = append(reports, r)
		}
	}

	type findingKey struct {
		fingerprint string
		line        int
	}
	seen := make(map[findingKey]bool)
	var findings []string
	files, grandfathered := 0, 0
	for _, r := range reports {
		files, grandfathered = max(files, r.FilesScanned), max(grandfathered, r.Grandfathered)
		c.Required = c.Required || r.Mode != "warn"
		if r.Blocking > 0 {
			c.Status = StatusFail
		}
		failures = append(failures, r.Diagnostics...)
		for _, f := range r.Findings {
			key := findingKey{f.Fingerprint, f.Line}
			if f.Grandfathered || seen[key] {
				continue
			}
			seen[key] = true
			if len(findings) < 12 {
				findings = append(findings, fmt.Sprintf("[%s] %s:%d %s", f.Code, f.Path, f.Line, f.Message))
			}
		}
	}
	slices.Sort(failures)
	failures = slices.Compact(failures)
	if len(failures) > 0 {
		c.Required, c.Status = true, StatusFail
	} else if c.Status == StatusPass && len(seen) > 0 {
		c.Status = StatusWarn
	}
	if c.Status == StatusFail {
		c.ExitCode = 1
	}
	c.Reason = fmt.Sprintf("%d files scanned, %d finding(s), %d grandfathered", files, len(seen), grandfathered)
	c.OutputExcerpt = RedactAndTrim(strings.Join(append(slices.Clone(failures), findings...), "\n"), maxExcerptBytes)
	c.DurationMS = time.Since(start).Milliseconds()
	return c, failures
}
