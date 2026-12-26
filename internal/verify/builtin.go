package verify

import (
	"context"
	"errors"

	"github.com/Farzin312/waypost/internal/changeplan"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/project"
)

// runBuiltinChecks runs the checks that only read the repository.
func (v *verification) runBuiltinChecks() {
	// Static boundary diagnostics remain available when policy-floor preflight
	// blocks execution. Git and lock failures still prevent every evaluation.
	if v.boundaryPreflightOK && v.head != nil && (v.head.Boundaries().IsEnabled() || v.enforce && v.target.Boundaries().IsEnabled()) {
		check, scanned := checkArchitecture(v.target, v.head, v.enforce, v.baseBaseline, v.blockingFloor)
		v.rec.addCheck(check)
		if v.mode == "ci" && !scanned {
			v.fail(errors.New("CI boundary inventory could not be scanned completely"))
		}
	}

	if v.head != nil && v.head.Config() != nil && (v.head.Config().AgentsPolicy != nil || v.governanceFloor) {
		var floor *project.Snapshot
		if v.governanceFloor {
			floor = v.target
		}
		check, governanceFailures := checkGovernance(floor, v.head, v.prior, v.mode == "ci", v.started)
		v.rec.addCheck(check)
		v.rec.Policy.PreflightFailures = append(v.rec.Policy.PreflightFailures, governanceFailures...)
		v.rec.Policy.TamperingFindings = append(v.rec.Policy.TamperingFindings, governanceFailures...)
	}

	if guardPolicy(v.head) != nil || v.guardFloor {
		var floor *project.Snapshot
		if v.guardFloor {
			floor = v.target
		}
		check, failures := checkGuard(floor, v.head, v.prior, v.snap.Changes)
		v.rec.addCheck(check)
		v.rec.Policy.PreflightFailures = append(v.rec.Policy.PreflightFailures, failures...)
		v.rec.Policy.TamperingFindings = append(v.rec.Policy.TamperingFindings, failures...)
	}

	if check, failures, err := checkStaleness(v.retirementTarget, v.head, v.prior, v.snap.Changes, v.started); err != nil {
		v.fail(err)
	} else if check != nil {
		v.rec.addCheck(*check)
		v.rec.Policy.PreflightFailures = append(v.rec.Policy.PreflightFailures, failures...)
		v.rec.Policy.TamperingFindings = append(v.rec.Policy.TamperingFindings, failures...)
	}
}

// runProviders returns the plan to run, which a discovery may have changed.
func (v *verification) runProviders(ctx context.Context, plan changeplan.Plan) changeplan.Plan {
	// A provider is opt-in. CI also requires the same tool and command on the target.
	if v.opts.Providers && ctx.Err() == nil && len(v.rec.Policy.PreflightFailures) == 0 && v.head != nil &&
		v.rec.Policy.LockValid && !v.rec.Policy.LocalOverrideApplied && len(v.head.Config().Providers) > 0 {
		options := compmap.BuildOptions{View: v.headView, Context: ctx, AllowProviders: v.mode != "ci" || v.enforce}
		if v.mode == "ci" && v.enforce {
			options.AllowedProviderCommands = make(map[string]string)
			for _, old := range v.target.Config().Providers {
				for _, current := range v.head.Config().Providers {
					if old.Authorized && old.ID == current.ID && old.Tool == current.Tool {
						options.AllowedProviderCommands[old.ID] = old.Command
					}
				}
			}
		}
		discovery, err := compmap.BuildWithOptions(v.repoDir, v.head.Config(), nil, options)
		if err != nil {
			v.fail(err)
		} else {
			v.rec.Policy.Providers = discovery.ProviderStatuses
			discovery.PinInputs = v.head.Map.PinInputs
			v.head.Map = discovery
			return v.plan()
		}
	}
	return plan
}
