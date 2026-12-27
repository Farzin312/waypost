package verify

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"slices"
	"syscall"
	"time"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/archgraph"
	"github.com/Farzin312/waypost/internal/changeplan"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/uiprovision"
	"github.com/Farzin312/waypost/internal/version"
	"github.com/Farzin312/waypost/internal/workstate"
)

// Options configures a verification run.
type Options struct {
	Mode           string // "local" | "ci"
	Base           string
	Frozen         bool
	All            bool
	Offline        bool
	Jobs           int
	AllowBootstrap bool
	Providers      bool
}

// Run builds and validates the full verification plan before starting external work.
func Run(repoDir string, opts Options) (*Receipt, error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return run(ctx, repoDir, opts)
}

func run(ctx context.Context, repoDir string, opts Options) (*Receipt, error) {
	v, err := newVerification(repoDir, opts)
	if err != nil {
		return nil, err
	}
	defer v.close()
	defer v.saveWorkState()
	plan, err := v.prepare()
	if err != nil {
		return nil, err
	}
	if len(v.rec.Policy.PreflightFailures) == 0 {
		var cleanup func()
		v.input, cleanup, err = handoffFile(v.snap)
		defer cleanup()
		if v.mode == "ci" {
			v.fail(err)
		}
	}
	plan = v.runProviders(ctx, plan)
	v.recordPlan(plan)
	if len(v.rec.Policy.PreflightFailures) > 0 {
		v.skipChecks(plan)
		return v.rec, nil
	}
	v.execute(ctx, plan)
	return v.rec, nil
}

// prepare gathers the facts, selects the checks and runs the built-in ones. It
// only reads files and Git, so RunPreflight shares it with every real run and
// the two cannot disagree about what CI would plan or refuse.
func (v *verification) prepare() (changeplan.Plan, error) {
	if err := v.inspectGit(); err != nil {
		return changeplan.Plan{}, err
	}
	v.store = repoview.NewStore(v.repoDir)
	v.readHead()
	v.readComparison()
	v.validatePolicy()
	v.applyFloor()
	v.complete = v.attributionComplete()
	plan := v.plan()
	v.validateProviderWorkdirs()
	v.validateSelectedWorkdirs(plan)
	v.runBuiltinChecks()
	return plan, nil
}

func (v *verification) close() {
	if v.store != nil {
		v.store.Close()
	}
}

// verification carries the facts one run gathers from phase to phase. Each phase
// adds to the receipt, and a preflight failure stops execution, not the report.
type verification struct {
	repoDir string
	opts    Options
	mode    string
	jobs    int
	started time.Time
	rec     *Receipt
	// readOnly keeps policy loads from writing downloads to the preset cache.
	readOnly bool

	snap      *gitdiff.Snapshot
	bootstrap bool
	selfBase  bool // the comparison target is the checkout itself
	complete  bool // every change could be attributed

	store               *repoview.Store
	headView            *repoview.View
	load                config.LoadOptions
	head, target, prior *project.Snapshot

	// What the trusted target still requires, whatever the checkout says.
	enforce, governanceFloor, guardFloor bool
	retirementTarget                     *project.Snapshot
	baseBaseline                         *archgraph.BaselineFile
	blockingFloor                        []string
	boundaryPreflightOK                  bool

	input                   handoff
	fingerprint, stateError string
	selection               workstate.Selection
}

func newVerification(repoDir string, opts Options) (*verification, error) {
	mode := opts.Mode
	if mode == "" {
		mode = "local"
	}
	if mode != "local" && mode != "ci" {
		return nil, fmt.Errorf("unknown verification mode %q", mode)
	}
	jobs := opts.Jobs
	if jobs == 0 {
		jobs = min(2, runtime.NumCPU())
	}
	if jobs < 1 {
		return nil, fmt.Errorf("jobs must be positive")
	}

	verifier, started := version.Verifier(), time.Now().UTC()
	rec := &Receipt{
		ReceiptVersion: "1", SchemaVersion: verifier.SchemaVersion, ResolverVersion: verifier.ResolverVersion,
		CLIVersion: verifier.CLIVersion, Platform: verifier.Platform, GeneratedAt: started.Format(time.RFC3339),
		Authority: mode, Verifier: verifier, Checks: []CheckResult{},
	}
	if mode == "ci" && opts.Base == "" {
		opts.Base = os.Getenv("WAYPOST_CI_BASE")
	}
	bootstrap := false
	if mode == "ci" && (opts.Base == "" || allZero(opts.Base)) && opts.AllowBootstrap {
		bootstrap = true
		opts.Base = ""
	}
	return &verification{repoDir: repoDir, opts: opts, mode: mode, jobs: jobs, started: started, rec: rec, bootstrap: bootstrap}, nil
}

func (v *verification) fail(err error) {
	if err != nil {
		v.rec.Policy.PreflightFailures = append(v.rec.Policy.PreflightFailures, err.Error())
	}
}

// checkWiring reports a project whose policy leaves its code or new UI without a
// check. Like the built-in checks it only reads, but it needs a clean preflight.
func (v *verification) checkWiring(plan changeplan.Plan) {
	baseSHA := v.snap.BaseSHA
	if baseSHA == "" && v.mode == "local" {
		// Without a default branch, gitdiff compares the worktree with HEAD.
		baseSHA = v.snap.HeadSHA
	}
	if missing := agentgov.PlanStarterChecks(v.head.View, v.head.Config(), v.head.Map); missing.Message != "" {
		v.rec.addCheck(CheckResult{ID: "waypost-project-checks", Command: "waypost verify (built-in)", Lane: "full", DefinitionSource: "head",
			SelectionReason: "project check discovery", Status: StatusWarn, Reason: missing.Message})
	}
	if check := checkUnwiredUI(v.head, v.prior, v.target, plan, v.store, baseSHA); check != nil {
		v.rec.addCheck(*check)
	}
}

// execute runs the selected checks once nothing in preflight objects.
func (v *verification) execute(ctx context.Context, plan changeplan.Plan) {
	v.checkWiring(plan)
	if ctx.Err() == nil && slices.ContainsFunc(plan.Checks, func(check changeplan.Check) bool {
		return check.Selected && check.Check.RequiresBin == uiprovision.Binary
	}) {
		cleanup := v.input.resolveUI(ctx, v.mode == "local", v.opts.Offline, usesSharpness(v.head, v.prior))
		defer cleanup()
	}
	safe := v.mode == "local" && !plan.Full && v.input.file != "" && safeChanges(plan, v.headView, v.head.Map)
	production := slices.ContainsFunc(plan.Changes, func(ch changeplan.Ownership) bool {
		return project.ProductionFile(ch.Path)
	})
	reportBudget := 32 << 10
	for _, result := range schedule(plan.Checks, v.jobs, func(check changeplan.Check) CheckResult {
		if safe && check.Selected && check.Check.LocalCommand != "" &&
			(!production || explicitTestCommand(check.Check.LocalCommand, check.Check.Workdir, v.headView)) {
			local := check
			local.Check.Command = check.Check.LocalCommand
			result := executeCheckContext(ctx, v.repoDir, local, "local_changed", v.input)
			if result.ExitCode != noTestsExitCode || ctx.Err() != nil {
				return result
			}
			full := executeCheckContext(ctx, v.repoDir, check, "full", v.input)
			full.DurationMS += result.DurationMS
			full.Reason = "local selector found no tests; ran full command: " + full.Reason
			return full
		}
		return executeCheckContext(ctx, v.repoDir, check, "full", v.input)
	}) {
		fitReport(&result, &reportBudget)
		v.rec.addCheck(result)
	}
	if v.rec.Summary.Passed+v.rec.Summary.Failed+v.rec.Summary.Warned == 0 {
		v.rec.NoWorkReason = "no checks matched the changes"
	}
	switch {
	case ctx.Err() != nil:
		v.rec.PlanComplete = false
		v.fail(ctx.Err())
		v.rec.Summary.Outcome = StatusFail
	case v.rec.Summary.Failed > 0:
		v.rec.Summary.Outcome = StatusFail
	case v.rec.Summary.Warned > 0:
		v.rec.Summary.Outcome = StatusWarn
	default:
		v.rec.Summary.Outcome = StatusPass
	}
}
